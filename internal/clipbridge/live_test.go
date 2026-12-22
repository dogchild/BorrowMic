package clipbridge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"borrowmic/internal/adb"
	"borrowmic/internal/win"
	"borrowmic/internal/winclip"
)

// liveHelper 是仅在真机 live 测试中使用的第二个 scrcpy-server 实例（clipboard_autosync=false），
// 用来直接读取/写入手机剪贴板，独立验证剪贴板同步桥确实把文本同步到了手机或从手机同步了回来。
type liveHelper struct {
	adbPath    string
	serial     string
	jarPath    string
	socketName string
	listener   net.Listener
	conn       net.Conn
	child      *win.ChildProcess
	ring       *lineRing
}

func startLiveHelper(t *testing.T, adbPath, adbDir, serial, serverPath, scrcpyPath string) *liveHelper {
	t.Helper()
	version := DetectServerVersion(scrcpyPath)
	h := &liveHelper{
		adbPath: adbPath,
		serial:  serial,
		jarPath: "/data/local/tmp/borrowmic-clip-live-helper.jar",
		ring:    &lineRing{max: 8},
	}
	out, code, err := adb.Run(adbPath, "-s", serial, "push", serverPath, h.jarPath)
	if err != nil || code != 0 {
		t.Fatalf("helper push failed: err=%v code=%d out=%s", err, code, out)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h.listener = listener
	scid, err := randomScid()
	if err != nil {
		h.Close()
		t.Fatal(err)
	}
	scidHex := fmt.Sprintf("%08x", scid)
	h.socketName = "scrcpy_" + scidHex
	port := listener.Addr().(*net.TCPAddr).Port
	out, code, err = adb.Run(adbPath, "-s", serial, "reverse", "localabstract:"+h.socketName, fmt.Sprintf("tcp:%d", port))
	if err != nil || code != 0 {
		h.Close()
		t.Fatalf("helper adb reverse failed: err=%v code=%d out=%s", err, code, out)
	}
	args := buildServerArgs(serial, version, scidHex, h.jarPath)
	for i := range args {
		if args[i] == "clipboard_autosync=true" {
			args[i] = "clipboard_autosync=false"
		}
	}
	child, err := win.StartChildProcess(adbPath, adbDir, args)
	if err != nil {
		h.Close()
		t.Fatal(err)
	}
	h.child = child
	go func() {
		for line := range child.Lines() {
			h.ring.add(line)
		}
	}()
	type res struct {
		conn net.Conn
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		c, e := listener.Accept()
		ch <- res{conn: c, err: e}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			h.Close()
			t.Fatalf("helper accept failed: %v", r.err)
		}
		h.conn = r.conn
	case <-child.Done():
		h.Close()
		t.Fatalf("helper exited early: code=%d%s", child.ExitCode(), h.ring.suffix())
	case <-time.After(12 * time.Second):
		h.Close()
		t.Fatalf("helper accept timeout%s", h.ring.suffix())
	}
	t.Cleanup(h.Close)
	return h
}

func (h *liveHelper) Close() {
	if h == nil {
		return
	}
	if adbServerUp(h.adbPath) {
		if h.socketName != "" {
			_, _, _ = adb.Run(h.adbPath, "-s", h.serial, "reverse", "--remove", "localabstract:"+h.socketName)
		}
		if h.jarPath != "" {
			_, _, _ = adb.Run(h.adbPath, "-s", h.serial, "shell", "rm", "-f", h.jarPath)
		}
	}
	if h.conn != nil {
		_ = h.conn.Close()
		h.conn = nil
	}
	if h.listener != nil {
		_ = h.listener.Close()
		h.listener = nil
	}
	if h.child != nil {
		waitChildExit(h.child, 300*time.Millisecond)
		h.child.Close()
		h.child = nil
	}
}

func (h *liveHelper) getClipboard(t *testing.T) string {
	t.Helper()
	_ = h.conn.SetDeadline(time.Now().Add(5 * time.Second))
	defer h.conn.SetDeadline(time.Time{})
	if err := writeAll(h.conn, EncodeGetClipboard(0)); err != nil {
		t.Fatalf("helper GET_CLIPBOARD write: %v", err)
	}
	msg, err := ReadDeviceMessage(h.conn)
	if err != nil {
		t.Fatalf("helper GET_CLIPBOARD read: %v%s", err, h.ring.suffix())
	}
	if msg.Type != DeviceTypeClipboard {
		t.Fatalf("helper got unexpected message type %d", msg.Type)
	}
	return msg.Text
}

func (h *liveHelper) setClipboard(t *testing.T, text string) {
	t.Helper()
	payload, _ := EncodeSetClipboard(text)
	_ = h.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	defer h.conn.SetWriteDeadline(time.Time{})
	if err := writeAll(h.conn, payload); err != nil {
		t.Fatalf("helper SET_CLIPBOARD write: %v", err)
	}
	// 设备端是异步处理的，给一点时间让 ClipboardManager 完成写入。
	time.Sleep(150 * time.Millisecond)
}

// TestLiveClipboardSync 需要真实手机（亮屏并解锁）、专用 ADB server（15037）与网络权限，默认跳过。
// Android 在锁屏/息屏时禁止读取手机剪贴板，此时“手机 → 电脑”无法同步，测试必须先解锁手机。
// 运行方式：
//
//	$env:BORROWMIC_LIVE_CLIPBOARD_TEST='1'
//	$env:BORROWMIC_LIVE_ROOT='D:\L\Documents\Code\手机话筒-go-clipfile'
//	$env:BORROWMIC_LIVE_SERIAL='192.168.x.x:port'
//	$env:ANDROID_ADB_SERVER_PORT='15037'; $env:ADB_MDNS_AUTO_CONNECT='0'
//	go test ./internal/clipbridge -run TestLiveClipboardSync -v -timeout 90s
func TestLiveClipboardSync(t *testing.T) {
	if os.Getenv("BORROWMIC_LIVE_CLIPBOARD_TEST") != "1" {
		t.Skip("设置 BORROWMIC_LIVE_CLIPBOARD_TEST=1、BORROWMIC_LIVE_ROOT 与 BORROWMIC_LIVE_SERIAL 后运行真机剪贴板测试")
	}
	root := os.Getenv("BORROWMIC_LIVE_ROOT")
	serial := os.Getenv("BORROWMIC_LIVE_SERIAL")
	if root == "" || serial == "" {
		t.Skip("缺少 BORROWMIC_LIVE_ROOT 或 BORROWMIC_LIVE_SERIAL")
	}
	if os.Getenv("ANDROID_ADB_SERVER_PORT") != fmt.Sprintf("%d", adb.ServerPort) {
		t.Fatalf("必须先把 ANDROID_ADB_SERVER_PORT 设为专用端口 %d，避免触碰系统默认 ADB server", adb.ServerPort)
	}
	adbPath := filepath.Join(root, "scrcpy", "adb.exe")
	adbDir := filepath.Join(root, "scrcpy")
	serverPath := filepath.Join(adbDir, "scrcpy-server")
	scrcpyPath := filepath.Join(adbDir, "scrcpy.exe")

	origPC, _ := winclip.Text()
	if origPC != "" {
		t.Cleanup(func() { _ = winclip.SetText(origPC) })
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	infoCh := make(chan string, 4)
	warnCh := make(chan string, 8)
	evCh := make(chan Event, 16)
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{
			AdbPath:    adbPath,
			AdbDir:     adbDir,
			ScrcpyPath: scrcpyPath,
			Serial:     serial,
			ServerPath: serverPath,
		}, winclip.System{}, Reporter{
			Info: func(s string) {
				select {
				case infoCh <- s:
				default:
				}
			},
			Warn: func(s string) {
				select {
				case warnCh <- s:
				default:
				}
			},
			Event: func(ev Event) { evCh <- ev },
		})
	}()
	select {
	case info := <-infoCh:
		t.Logf("bridge info: %s", info)
	case err := <-done:
		t.Fatalf("bridge exited before connect: %v", err)
	case warn := <-warnCh:
		t.Fatalf("bridge warning before connect: %s", warn)
	case <-time.After(20 * time.Second):
		t.Fatal("timeout waiting for bridge connect")
	}

	helper := startLiveHelper(t, adbPath, adbDir, serial, serverPath, scrcpyPath)

	// 先给手机剪贴板放一段占位文本，保证后续 GET_CLIPBOARD 一定有内容可读，并确认手机→电脑通路就绪。
	initText := "BorrowMic 剪贴板初始占位 " + time.Now().Format("150405.000")
	helper.setClipboard(t, initText)
	t.Logf("helper reads phone clipboard after set: %q", helper.getClipboard(t))
	deadlineInit := time.Now().Add(5 * time.Second)
	for {
		if got, err := winclip.Text(); err == nil && got == initText {
			break
		}
		select {
		case warn := <-warnCh:
			t.Logf("bridge warn: %s", warn)
		case <-time.After(200 * time.Millisecond):
			if time.Now().After(deadlineInit) {
				t.Fatalf("timeout waiting for initial phone clipboard text to arrive on PC; phone=%q PC=%q", helper.getClipboard(t), mustClip())
			}
		}
	}
	// 清掉启动阶段的事件，后续只检查本次步骤产生的事件。
	for cleared := false; !cleared; {
		select {
		case <-evCh:
		default:
			cleared = true
		}
	}

	// 1. 电脑 → 手机
	pcText := "BorrowMic 剪贴板测试 PC→手机 你好😀 " + time.Now().Format("150405.000")
	if err := winclip.SetText(pcText); err != nil {
		t.Fatalf("set PC clipboard: %v", err)
	}
	waitLiveEvent(t, evCh, ToPhone, 5*time.Second)
	waitLiveCond(t, 3*time.Second, func() bool { return helper.getClipboard(t) == pcText }, "phone clipboard to equal PC text")
	if got := helper.getClipboard(t); got != pcText {
		t.Fatalf("phone clipboard mismatch:\n got=%q\nwant=%q", got, pcText)
	}
	t.Logf("PC -> phone verified: %q", pcText)

	// 2. 手机 → 电脑
	phoneText := "BorrowMic 剪贴板测试 手机→PC 世界🌏 " + time.Now().Format("150405.000")
	helper.setClipboard(t, phoneText)
	waitLiveCond(t, 5*time.Second, func() bool {
		got, err := winclip.Text()
		return err == nil && got == phoneText
	}, "PC clipboard to equal phone text")
	waitLiveEvent(t, evCh, FromPhone, 3*time.Second)
	if got, _ := winclip.Text(); got != phoneText {
		t.Fatalf("PC clipboard mismatch:\n got=%q\nwant=%q", got, phoneText)
	}
	t.Logf("phone -> PC verified: %q", phoneText)

	helper.Close()
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("bridge stop error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for bridge to stop")
	}
}

func mustClip() string {
	s, _ := winclip.Text()
	return s
}

func waitLiveEvent(t *testing.T, ch <-chan Event, dir Direction, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-ch:
			if ev.Direction == dir {
				return
			}
		case <-deadline:
			t.Fatalf("timeout waiting for clipboard event direction %d", dir)
		}
	}
}

func waitLiveCond(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	if strings.TrimSpace(desc) == "" {
		desc = "condition"
	}
	t.Fatalf("timeout waiting for %s", desc)
}
