package clipbridge

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"borrowmic/internal/adb"
	"borrowmic/internal/win"
)

const (
	// DefaultDeviceJarPath 刻意与主会话 scrcpy.exe 推送的 /data/local/tmp/scrcpy-server.jar 区分，
	// 避免 cleanup=false 的剪贴板实例被误删。
	DefaultDeviceJarPath = "/data/local/tmp/borrowmic-clipboard.jar"

	DefaultPollInterval   = 300 * time.Millisecond
	DefaultConnectTimeout = 10 * time.Second

	// DefaultServerVersion 仅在无法从 scrcpy.exe 解析版本时兜底使用，需与 scripts/scrcpy.lock.json 保持一致。
	DefaultServerVersion = "5.1"
)

type Options struct {
	AdbPath        string
	AdbDir         string
	ScrcpyPath     string // 用于解析 scrcpy-server 版本；为空时使用 ServerVersion 或默认值
	Serial         string
	ServerPath     string // 本地 scrcpy\scrcpy-server
	DeviceJarPath  string // 设备端路径，默认 DefaultDeviceJarPath
	ServerVersion  string // 例如 5.1；为空时自动检测
	PollInterval   time.Duration
	ConnectTimeout time.Duration
}

var reScrcpyVersion = regexp.MustCompile(`(?m)^scrcpy\s+(\d+(?:\.\d+)+)`)

// DetectServerVersion 从 scrcpy.exe --version 的第一行解析版本号；失败时回退 DefaultServerVersion。
func DetectServerVersion(scrcpyPath string) string {
	if scrcpyPath == "" {
		return DefaultServerVersion
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, scrcpyPath, "--version")
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return DefaultServerVersion
	}
	return parseScrcpyVersion(out)
}

func parseScrcpyVersion(out []byte) string {
	if m := reScrcpyVersion.FindSubmatch(out); len(m) == 2 {
		return string(m[1])
	}
	return DefaultServerVersion
}

func buildServerArgs(serial, version, scidHex, deviceJar string) []string {
	return []string{
		"-s", serial,
		"shell",
		"CLASSPATH=" + deviceJar,
		"app_process", "/",
		"com.genymobile.scrcpy.Server",
		version,
		"scid=" + scidHex,
		"log_level=info",
		"video=false",
		"audio=false",
		"control=true",
		// 使用 adb reverse：由电脑监听本地端口，设备端 scrcpy-server 主动连回来。
		"tunnel_forward=false",
		"send_device_meta=false",
		"send_dummy_byte=false",
		"clipboard_autosync=true",
		// cleanup=false 避免额外启动 CleanUp 进程；设备端 jar 由本程序退出前自行删除。
		"cleanup=false",
		// 不唤醒/点亮手机屏幕；不保持屏幕常亮。
		"power_on=false",
	}
}

func randomScid() (uint32, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(b[:]) & 0x7fffffff, nil
}

type lineRing struct {
	mu    sync.Mutex
	lines []string
	max   int
}

func (r *lineRing) add(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, line)
	if len(r.lines) > r.max {
		r.lines = append([]string(nil), r.lines[len(r.lines)-r.max:]...)
	}
}

func (r *lineRing) suffix() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) == 0 {
		return ""
	}
	return "；服务端输出：" + strings.Join(r.lines, " | ")
}

func adbServerUp(adbPath string) bool {
	return len(adb.GetAdbServerProcesses(adbPath, adb.ServerPort)) > 0
}

func waitChildExit(child *win.ChildProcess, timeout time.Duration) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-child.Done():
	case <-timer.C:
	}
}

// Run 启动一个仅控制通道的 scrcpy-server 实例，并在 ctx 有效期间双向同步手机与 Windows 剪贴板。
// 返回 nil/错误；由调用方决定是否重连。ctx 取消时返回 context.Canceled。
func Run(ctx context.Context, o Options, clip Clipboard, rep Reporter) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if o.AdbPath == "" || o.Serial == "" || o.ServerPath == "" {
		return errors.New("剪贴板同步参数不完整")
	}
	if clip == nil {
		return errors.New("剪贴板同步缺少本机剪贴板读写实现")
	}
	if _, err := os.Stat(o.ServerPath); err != nil {
		return fmt.Errorf("缺少 %s：%w", o.ServerPath, err)
	}
	if o.DeviceJarPath == "" {
		o.DeviceJarPath = DefaultDeviceJarPath
	}
	if o.ServerVersion == "" {
		o.ServerVersion = DetectServerVersion(o.ScrcpyPath)
	}
	if o.PollInterval <= 0 {
		o.PollInterval = DefaultPollInterval
	}
	if o.ConnectTimeout <= 0 {
		o.ConnectTimeout = DefaultConnectTimeout
	}

	var (
		listener       net.Listener
		conn           net.Conn
		child          *win.ChildProcess
		socketName     string
		pushed         bool
		reverseCreated bool
	)
	defer func() {
		// 清理顺序：先移除 adb reverse 与设备端 jar（此时本工具专用 ADB server 仍在运行），
		// 再关闭本地连接与服务端子进程。若 ADB server 已消失就跳过 adb 清理，避免意外拉起新的 server。
		if adbServerUp(o.AdbPath) {
			// 清理命令必须有界：热关闭剪贴板或断线重连时，旧 transport 可能暂时半开，
			// 不能让无超时的 adb 命令卡住 runner.stop 和后续断线重连。
			cleanCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if reverseCreated {
				_, _, _ = adb.RunContext(cleanCtx, o.AdbPath, "-s", o.Serial, "reverse", "--remove", "localabstract:"+socketName)
			}
			if pushed && cleanCtx.Err() == nil {
				_, _, _ = adb.RunContext(cleanCtx, o.AdbPath, "-s", o.Serial, "shell", "rm", "-f", o.DeviceJarPath)
			}
			cancel()
		}
		if conn != nil {
			_ = conn.Close()
		}
		if listener != nil {
			_ = listener.Close()
		}
		if child != nil {
			waitChildExit(child, 400*time.Millisecond)
			child.Close()
		}
	}()

	// 1. 推送随仓库提供的 scrcpy-server 到独立路径。
	// 启动阶段的 adb 命令必须有界且响应 ctx 取消，避免旧 transport 半开时卡住热切换与重连。
	out, code, err := runSetupAdb(ctx, o.AdbPath, "-s", o.Serial, "push", o.ServerPath, o.DeviceJarPath)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return markDeviceLost("推送剪贴板服务端失败：%w", err)
	}
	if code != 0 {
		return markDeviceLost("推送剪贴板服务端失败（退出码 %d）：%s", code, strings.TrimSpace(out))
	}
	pushed = true

	scid, err := randomScid()
	if err != nil {
		return fmt.Errorf("生成 scid 失败：%w", err)
	}
	scidHex := fmt.Sprintf("%08x", scid)
	socketName = "scrcpy_" + scidHex

	// 2. 本地监听 + adb reverse，由设备端 scrcpy-server 主动连回来（与 scrcpy 默认隧道方式一致）。
	listener, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("创建本地剪贴板监听端口失败：%w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	out, code, err = runSetupAdb(ctx, o.AdbPath, "-s", o.Serial, "reverse", "localabstract:"+socketName, fmt.Sprintf("tcp:%d", port))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return markDeviceLost("建立剪贴板反向端口转发失败：%w", err)
	}
	if code != 0 {
		return markDeviceLost("建立剪贴板反向端口转发失败（退出码 %d）：%s", code, strings.TrimSpace(out))
	}
	reverseCreated = true

	// 3. 以独立 Job Object 启动 adb shell app_process，强关 BorrowMic 时由内核结束该子进程。
	child, err = win.StartChildProcess(o.AdbPath, o.AdbDir, buildServerArgs(o.Serial, o.ServerVersion, scidHex, o.DeviceJarPath))
	if err != nil {
		return fmt.Errorf("启动剪贴板服务端失败：%w", err)
	}
	if jobErr := child.JobError(); jobErr != nil {
		rep.warn(fmt.Sprintf("无法把剪贴板服务端客户端纳入退出自动清理（%v）；强关窗口时可能残留 adb 子进程。", jobErr))
	}
	ring := &lineRing{max: 8}
	go func() {
		for line := range child.Lines() {
			ring.add(line)
		}
	}()

	// 4. 等待设备端 scrcpy-server 通过 adb reverse 连回来。
	type acceptResult struct {
		conn net.Conn
		err  error
	}
	acceptCh := make(chan acceptResult, 1)
	go func() {
		c, e := listener.Accept()
		acceptCh <- acceptResult{conn: c, err: e}
	}()
	timer := time.NewTimer(o.ConnectTimeout)
	select {
	case r := <-acceptCh:
		if r.err != nil {
			return markDeviceLost("接收剪贴板服务端连接失败：%w", r.err)
		}
		conn = r.conn
	case <-child.Done():
		timer.Stop()
		return markDeviceLost("剪贴板服务端启动失败（退出码 %d）%s", child.ExitCode(), ring.suffix())
	case <-timer.C:
		return markDeviceLost("等待剪贴板服务端连接超时（%s）%s", o.ConnectTimeout, ring.suffix())
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	}
	timer.Stop()
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}

	// 5. 服务端进程意外退出时关闭连接，让同步循环尽快感知。
	watchDone := make(chan struct{})
	go func() {
		select {
		case <-child.Done():
			_ = conn.Close()
		case <-watchDone:
		}
	}()

	rep.info("已连接（手机 ↔ 电脑双向同步）")
	err = syncLoop(ctx, conn, clip, o.PollInterval, rep)
	close(watchDone)
	if err != nil && ctx.Err() == nil {
		if child.HasExited() {
			return markDeviceLost("剪贴板服务端已退出（退出码 %d）%s：%w", child.ExitCode(), ring.suffix(), err)
		}
		return markDeviceLost("%w", err)
	}
	return err
}

// runSetupAdb 执行启动阶段的短时 ADB 命令：单步最多 5 秒，并响应上层 ctx 取消。
func runSetupAdb(ctx context.Context, adbPath string, args ...string) (string, int, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return adb.RunContext(cmdCtx, adbPath, args...)
}
