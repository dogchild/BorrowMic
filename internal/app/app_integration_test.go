package app

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"borrowmic/internal/audio"
	"borrowmic/internal/config"
	"borrowmic/internal/win"
)

var (
	buildOnce sync.Once
	buildErr  error
	mockExe   string
	appExe    string
	buildDir  string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

func ensureBuilt(t *testing.T) (string, string) {
	t.Helper()
	buildOnce.Do(func() {
		if _, err := exec.LookPath("go"); err != nil {
			buildErr = err
			return
		}
		dir, err := os.MkdirTemp("", "borrowmic-test-bin-")
		if err != nil {
			buildErr = err
			return
		}
		buildDir = dir
		mockExe = filepath.Join(dir, "mock.exe")
		appExe = filepath.Join(dir, "BorrowMic.exe")
		cmd := exec.Command("go", "build", "-o", mockExe, "./testdata/mock")
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = &buildError{op: "mock", out: string(out), err: err}
			return
		}
		cmd = exec.Command("go", "build", "-o", appExe, "../../cmd/borrowmic")
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = &buildError{op: "app", out: string(out), err: err}
			return
		}
	})
	if buildErr != nil {
		t.Skipf("无法构建测试用可执行文件：%v", buildErr)
	}
	return mockExe, appExe
}

type buildError struct {
	op  string
	out string
	err error
}

func (e *buildError) Error() string { return e.op + ": " + e.err.Error() + " " + e.out }

type mockRoot struct {
	root     string
	stateDir string
	env      []string
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

func setupMockRoot(t *testing.T) *mockRoot {
	t.Helper()
	if audio.FindVirtualPair("") == nil {
		t.Skip("本机没有 Steam/VB-CABLE 虚拟声卡端点，跳过主流程集成测试")
	}
	mock, appBin := ensureBuilt(t)
	root := t.TempDir()
	copyFile(t, appBin, filepath.Join(root, "BorrowMic.exe"))
	copyFile(t, mock, filepath.Join(root, "scrcpy", "adb.exe"))
	copyFile(t, mock, filepath.Join(root, "scrcpy", "scrcpy.exe"))
	state := filepath.Join(root, "mockstate")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "MOCK_STATE_DIR="+state, "BORROWMIC_NO_TRAY=1")
	m := &mockRoot{root: root, stateDir: state, env: env}
	t.Cleanup(func() {
		if pid := m.serverPID(); pid > 0 && win.IsProcessAlive(pid) {
			_ = win.TerminatePID(pid)
			time.Sleep(50 * time.Millisecond)
		}
	})
	return m
}

func (m *mockRoot) serverPID() uint32 {
	raw := strings.TrimSpace(m.read("server-pid.txt"))
	if raw == "" {
		return 0
	}
	var n uint32
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return 0
		}
		n = n*10 + uint32(ch-'0')
	}
	return n
}

func (m *mockRoot) write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(m.stateDir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (m *mockRoot) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(m.stateDir, name))
	return string(b)
}

type runResult struct {
	out  string
	err  string
	code int
}

func (m *mockRoot) run(t *testing.T, stdin string, args ...string) runResult {
	t.Helper()
	cmd := exec.Command(filepath.Join(m.root, "BorrowMic.exe"), args...)
	cmd.Dir = m.root
	cmd.Env = m.env
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("run BorrowMic: %v", err)
		}
	}
	return runResult{out: outBuf.String(), err: errBuf.String(), code: code}
}

func (m *mockRoot) waitFor(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", desc)
}

func borrowMicPIDs(root string) []uint32 {
	exe := filepath.Join(root, "BorrowMic.exe")
	var pids []uint32
	procs, err := win.ListProcesses()
	if err != nil {
		return nil
	}
	for _, p := range procs {
		if !strings.EqualFold(p.Name, "BorrowMic.exe") {
			continue
		}
		path, err := win.FullPath(p.PID)
		if err == nil && win.SamePath(path, exe) {
			pids = append(pids, p.PID)
		}
	}
	return pids
}

func (m *mockRoot) waitNoBorrowMic(t *testing.T, timeout time.Duration) {
	t.Helper()
	m.waitFor(t, timeout, func() bool { return len(borrowMicPIDs(m.root)) == 0 }, "BorrowMic processes to exit")
}

func TestMainFlowNormalExitMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "devices.txt", "192.168.50.2:40000 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "scrcpy-modes.txt", "exit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "0")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{"借麦运行中", "Mock scrcpy started", "已停止。"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("output missing %q:\n%s", want, res.out)
		}
	}
	if strings.Contains(res.out, "Could not get initial audio timestamp") {
		t.Error("harmless scrcpy warning should be filtered")
	}
	if strings.Contains(m.read("adb-calls.log"), "disconnect") {
		t.Errorf("main flow should not call adb disconnect anymore:\n%s", m.read("adb-calls.log"))
	}
	if serverPID := m.serverPID(); serverPID == 0 || win.IsProcessAlive(serverPID) {
		t.Errorf("dedicated adb server should be started and terminated on normal exit, pid=%d", serverPID)
	}
	sc := strings.TrimSpace(m.read("scrcpy-calls.log"))
	if strings.Count(sc, "\n") != 0 {
		t.Errorf("expected one scrcpy invocation, got:\n%s", sc)
	}
	for _, want := range []string{"-s | 192.168.50.2:40000", "--no-video", "--no-window", "--audio-source=mic", "--audio-codec=opus", "--audio-buffer=50", "--require-audio", "--audio-bit-rate=128K", "--no-control"} {
		if !strings.Contains(sc, want) {
			t.Errorf("scrcpy args missing %q:\n%s", want, sc)
		}
	}
	cfg := config.Load(filepath.Join(m.root, "config.json"), nil)
	if cfg.LastSerial != "192.168.50.2:40000" || cfg.LastMode != "Wireless" || cfg.LastWirelessAddress != "192.168.50.2:40000" {
		t.Errorf("unexpected config: %+v", cfg)
	}
	if len(cfg.PairedDevices) != 1 || cfg.PairedDevices[0].ID != "MOCK-SERIAL-001" ||
		cfg.PairedDevices[0].Address != "192.168.50.2:40000" || cfg.PairedDevices[0].Model != "MockPhone 2206123SC" {
		t.Errorf("无线连接成功后应自动写入已保存手机：%+v", cfg.PairedDevices)
	}
	if _, err := os.Stat(filepath.Join(m.root, "bin", "session.lock")); !os.IsNotExist(err) {
		t.Error("session.lock should be removed after normal exit")
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowSavesWirelessBeforeSdkRejectedMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "devices.txt", "192.168.50.2:40000 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "sdk.txt", "29\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "0", "-PauseOnError=false")
	if res.code != 1 {
		t.Fatalf("exit=%d want 1\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "Android SDK=29") {
		t.Errorf("output should report SDK rejection:\n%s", res.out)
	}
	cfg := config.Load(filepath.Join(m.root, "config.json"), nil)
	if len(cfg.PairedDevices) != 1 || cfg.PairedDevices[0].ID != "MOCK-SERIAL-001" ||
		cfg.PairedDevices[0].Address != "192.168.50.2:40000" || cfg.PairedDevices[0].Model != "MockPhone 2206123SC" {
		t.Errorf("即使后续 SDK 检查失败，已连接的无线手机也应先保存：%+v", cfg.PairedDevices)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowUsbDoesNotArchiveMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "devices.txt", "USB-SERIAL-001 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "scrcpy-modes.txt", "exit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "0")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	cfg := config.Load(filepath.Join(m.root, "config.json"), nil)
	if cfg.LastSerial != "USB-SERIAL-001" || cfg.LastMode != "Usb" {
		t.Errorf("unexpected USB config: %+v", cfg)
	}
	if len(cfg.PairedDevices) != 0 {
		t.Errorf("USB 设备不应写入已保存手机：%+v", cfg.PairedDevices)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func readMockUnixMilli(t *testing.T, m *mockRoot, name string) int64 {
	t.Helper()
	raw := strings.TrimSpace(m.read(name))
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		t.Fatalf("invalid timestamp %s=%q: %v", name, raw, err)
	}
	return n
}

func mockConnectTimesFor(t *testing.T, m *mockRoot, addr string) []int64 {
	t.Helper()
	var times []int64
	for _, line := range strings.Split(strings.TrimSpace(m.read("connect-times.log")), "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "|", 2)
		if len(parts) != 2 || parts[1] != addr {
			continue
		}
		n, err := strconv.ParseInt(parts[0], 10, 64)
		if err == nil && n > 0 {
			times = append(times, n)
		}
	}
	return times
}

func mockServerRestartTimes(t *testing.T, m *mockRoot) []int64 {
	t.Helper()
	var times []int64
	for _, line := range strings.Split(strings.TrimSpace(m.read("server-restarts.log")), "\n") {
		n, err := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
		if err == nil && n > 0 {
			times = append(times, n)
		}
	}
	return times
}

func TestMainFlowReconnectMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	newAddr := "192.168.50.2:40001"
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "mdns.txt", "adb-mock-123._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+newAddr)
	m.write(t, "connect-serial.txt", newAddr)
	m.write(t, "scrcpy-modes.txt", "exit2\nexit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "5")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{"与手机的连接已断开（scrcpy 退出码 2）", "设备已重新连接：" + newAddr + "，继续采音。", "已停止。"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("output missing %q:\n%s", want, res.out)
		}
	}
	lines := strings.Split(strings.TrimSpace(m.read("scrcpy-calls.log")), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 scrcpy runs, got %d:\n%s", len(lines), m.read("scrcpy-calls.log"))
	}
	if !strings.Contains(lines[1], "-s | "+newAddr) {
		t.Errorf("second scrcpy run should use reconnected serial:\n%s", lines[1])
	}
	adbCalls := m.read("adb-calls.log")
	if !strings.Contains(adbCalls, "mdns | services") || !strings.Contains(adbCalls, "connect | "+newAddr) {
		t.Errorf("should discover new port through mDNS and connect it:\n%s", adbCalls)
	}
	if strings.Contains(adbCalls, "connect | "+oldAddr) {
		t.Errorf("mDNS candidate exists, should not retry saved old address:\n%s", adbCalls)
	}
	if strings.Contains(adbCalls, "disconnect") {
		t.Errorf("reconnect flow should not call adb disconnect:\n%s", adbCalls)
	}
	if n := strings.Count(m.read("server-calls.log"), "kill-server"); n != 1 {
		t.Errorf("fast reconnect within 6s should not restart adb server, kill-server calls=%d:\n%s", n, m.read("server-calls.log"))
	}
	if restarts := mockServerRestartTimes(t, m); len(restarts) != 0 {
		t.Errorf("fast reconnect within 6s should have no reconnect-time server restarts, got %v", restarts)
	}
	if serverPID := m.serverPID(); serverPID == 0 || win.IsProcessAlive(serverPID) {
		t.Errorf("dedicated adb server should be terminated on normal exit after reconnect, pid=%d", serverPID)
	}
	cfg := config.Load(filepath.Join(m.root, "config.json"), nil)
	if cfg.LastSerial != newAddr || cfg.LastMode != "Wireless" || cfg.LastWirelessAddress != newAddr {
		t.Errorf("unexpected config after reconnect: %+v", cfg)
	}
	if len(cfg.PairedDevices) != 1 || cfg.PairedDevices[0].ID != "MOCK-SERIAL-001" || cfg.PairedDevices[0].Address != newAddr {
		t.Errorf("重连后已保存手机应更新为新地址且保持一条记录：%+v", cfg.PairedDevices)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowReconnectSavedAddressFallbackMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "connect-fail-count.txt", "1")
	m.write(t, "scrcpy-modes.txt", "exit2\nexit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "20")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "设备已重新连接："+oldAddr+"，继续采音。") {
		t.Errorf("saved wireless address should be retried after mDNS stays empty:\n%s", res.out)
	}
	if n := strings.Count(m.read("adb-calls.log"), "connect | "+oldAddr); n < 2 {
		t.Errorf("expected low-frequency saved address retry after first failure, got %d attempts:\n%s", n, m.read("adb-calls.log"))
	}
	times := mockConnectTimesFor(t, m, oldAddr)
	if len(times) < 2 {
		t.Fatalf("expected at least 2 saved address connect timestamps, got %v", times)
	}
	disc := readMockUnixMilli(t, m, "disconnect-time.txt")
	if firstDelay := times[0] - disc; firstDelay < 4500 || firstDelay > 7500 {
		t.Errorf("first saved fallback should start about 5s after disconnect, got %dms", firstDelay)
	}
	if gap := times[1] - times[0]; gap < 7000 || gap > 11000 {
		t.Errorf("saved fallback interval should be about 8s, got %dms", gap)
	}
	if strings.Contains(res.out, "SDK=0") {
		t.Errorf("reconnect should not fail with SDK=0:\n%s", res.out)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowReconnectDoesNotProbeStaleOldTransportMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	newAddr := "192.168.50.2:40001"
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "mdns.txt", "adb-mock-new._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+newAddr)
	m.write(t, "connect-serial.txt", newAddr)
	m.write(t, "stale-bad-serial.txt", oldAddr)
	m.write(t, "getprop-delay-serials.txt", oldAddr+"=2200")
	m.write(t, "scrcpy-modes.txt", "stale-stuck-exit2\nexit0\n")

	start := time.Now()
	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "6")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	// 启动自动连接会优先用 mDNS 新端口并在成功后把新端口记为 LastWirelessAddress；
	// WaitDeviceReconnect 保持不变，mDNS 候选与保存地址相同时按保存地址兜底规则约 5 秒后重试。
	// 这里放宽总耗时上限以容纳该兜底等待，仍通过 getprop 次数断言确认没有探测陈旧的旧 transport。
	if time.Since(start) > 15*time.Second {
		t.Errorf("reconnect should not block on stale old transport, took %s", time.Since(start))
	}
	if !strings.Contains(res.out, "设备已重新连接："+newAddr+"，继续采音。") {
		t.Errorf("should reconnect through mDNS new port:\n%s", res.out)
	}
	calls := m.read("adb-calls.log")
	if n := strings.Count(calls, "-s | "+oldAddr+" | shell | getprop"); n != 1 {
		t.Errorf("should only getprop old transport once during initial connect, got %d:\n%s", n, calls)
	}
	if !strings.Contains(calls, "connect | "+newAddr) {
		t.Errorf("should connect mDNS candidate %s:\n%s", newAddr, calls)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowReconnectSavedAlreadyDoesNotStarveMdnsMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	newAddr := "192.168.50.2:40001"
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "connect-already.txt", oldAddr)
	m.write(t, "connect-serial.txt", newAddr)
	m.write(t, "stale-bad-serial.txt", oldAddr)
	m.write(t, "serialno-map.txt", oldAddr+"=SN-A\n"+newAddr+"=SN-A\n")
	m.write(t, "mdns.txt", "adb-mock-new._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+newAddr)
	m.write(t, "mdns-delay-ms.txt", "6500")
	// 启动时旧地址健康可响应，程序先使用旧 transport；scrcpy 以 stale-stuck-exit2 退出后
	// 由 WaitDeviceReconnect 验证“旧地址 already connected 不能饿死 mDNS 新端口”的重连路径。
	m.write(t, "scrcpy-modes.txt", "stale-stuck-exit2\nexit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "12")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s\nadb calls:\n%s", res.code, res.out, res.err, m.read("adb-calls.log"))
	}
	if !strings.Contains(res.out, "设备已重新连接："+newAddr+"，继续采音。") {
		t.Errorf("saved fallback already connected must not starve mDNS:\n%s", res.out)
	}
	calls := m.read("adb-calls.log")
	if !strings.Contains(calls, "connect | "+oldAddr) {
		t.Errorf("saved fallback should be attempted after initial mDNS rounds:\n%s", calls)
	}
	if !strings.Contains(calls, "connect | "+newAddr) {
		t.Errorf("mDNS new port should still be attempted after saved already connected:\n%s", calls)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowReconnectMdnsPrefersSameIPMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	sameIPNewAddr := "192.168.50.2:40001"
	otherAddr := "192.168.50.9:40001"
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "mdns.txt",
		"adb-other._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+otherAddr+"\n"+
			"adb-same._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+sameIPNewAddr)
	m.write(t, "connect-serial.txt", sameIPNewAddr)
	m.write(t, "scrcpy-modes.txt", "exit2\nexit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "5")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "设备已重新连接："+sameIPNewAddr+"，继续采音。") {
		t.Errorf("should reconnect to same-IP new port first:\n%s", res.out)
	}
	times := mockConnectTimesFor(t, m, sameIPNewAddr)
	if len(times) == 0 {
		t.Fatalf("same-IP candidate was not connected:\n%s", m.read("connect-times.log"))
	}
	if n := len(mockConnectTimesFor(t, m, otherAddr)); n != 0 {
		t.Errorf("other-IP candidate should not be tried before same-IP candidate succeeds, attempts=%d", n)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowReconnectAllowsOtherIPWhenIdentityMatchesMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	otherAddr := "192.168.50.9:40001"
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "mdns.txt", "adb-other._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+otherAddr)
	m.write(t, "connect-serial.txt", otherAddr)
	m.write(t, "serialno-map.txt", oldAddr+"=PHONE-A\n"+otherAddr+"=PHONE-A\n")
	m.write(t, "scrcpy-modes.txt", "exit2\nexit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "5")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "设备已重新连接："+otherAddr+"，继续采音。") {
		t.Errorf("should allow other-IP candidate when serialno matches:\n%s", res.out)
	}
	cfg := config.Load(filepath.Join(m.root, "config.json"), nil)
	if cfg.LastWirelessAddress != otherAddr || cfg.LastSerial != otherAddr {
		t.Errorf("should persist reconnected other-IP address: %+v", cfg)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowReconnectRejectsDifferentPhoneMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	otherAddr := "192.168.50.9:40001"
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "mdns.txt", "adb-other._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+otherAddr)
	m.write(t, "connect-serial.txt", otherAddr)
	m.write(t, "serialno-map.txt", oldAddr+"=PHONE-A\n"+otherAddr+"=PHONE-B\n")
	m.write(t, "scrcpy-modes.txt", "exit2\nexit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "2", "-PauseOnError=false")
	if res.code != 2 {
		t.Fatalf("exit=%d want 2\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{"身份信息与断开前的手机不一致", "等待 2 秒后设备仍未重新连接。"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("output missing %q:\n%s", want, res.out)
		}
	}
	sc := strings.TrimSpace(m.read("scrcpy-calls.log"))
	if strings.Count(sc, "\n") != 0 {
		t.Errorf("must not restart scrcpy on a different phone:\n%s", sc)
	}
	if serverPID := m.serverPID(); serverPID == 0 || win.IsProcessAlive(serverPID) {
		t.Errorf("dedicated adb server should be terminated on failure exit, pid=%d", serverPID)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowReconnectRechecksSDKMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	newAddr := "192.168.50.2:40001"
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "mdns.txt", "adb-mock-123._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+newAddr)
	m.write(t, "connect-serial.txt", newAddr)
	m.write(t, "serialno-map.txt", oldAddr+"=PHONE-SAME\n"+newAddr+"=PHONE-SAME\n")
	m.write(t, "sdk-map.txt", oldAddr+"=34\n"+newAddr+"=29\n")
	m.write(t, "scrcpy-modes.txt", "exit2\nexit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "5", "-PauseOnError=false")
	if res.code != 1 {
		t.Fatalf("exit=%d want 1\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "重连后的设备 Android SDK=29") {
		t.Errorf("output should report reconnected SDK failure:\n%s", res.out)
	}
	sc := strings.TrimSpace(m.read("scrcpy-calls.log"))
	if strings.Count(sc, "\n") != 0 {
		t.Errorf("must not restart scrcpy after SDK recheck failure:\n%s", sc)
	}
	if serverPID := m.serverPID(); serverPID == 0 || win.IsProcessAlive(serverPID) {
		t.Errorf("dedicated adb server should be terminated on failure exit, pid=%d", serverPID)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowReconnectRestartsAdbServerWhenMdnsStaleMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	newAddr := "192.168.50.2:40001"
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "mdns.txt", "adb-mock-old._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+oldAddr)
	m.write(t, "connect-fail-addrs.txt", oldAddr+"\n")
	m.write(t, "mdns-after-restart.txt", "adb-mock-new._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+newAddr)
	m.write(t, "clear-wireless-on-server-restart.txt", "1\n")
	m.write(t, "scrcpy-modes.txt", "exit2\nexit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "12")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{
		"重连 6 秒仍未成功，正在重启专用 ADB 服务以刷新 mDNS 缓存（第 1 次）",
		"专用 ADB 服务已重启，继续发现设备。",
		"设备已重新连接：" + newAddr + "，继续采音。",
	} {
		if !strings.Contains(res.out, want) {
			t.Errorf("output missing %q:\n%s", want, res.out)
		}
	}
	restarts := mockServerRestartTimes(t, m)
	if len(restarts) != 1 {
		t.Fatalf("expected 1 reconnect-time adb server restart, got %v", restarts)
	}
	disc := readMockUnixMilli(t, m, "disconnect-time.txt")
	if delay := restarts[0] - disc; delay < 5000 || delay > 9500 {
		t.Errorf("first server restart should happen about 6s after disconnect, got %dms", delay)
	}
	if n := strings.Count(m.read("server-calls.log"), "kill-server"); n != 2 {
		t.Errorf("expected initial + one reconnect restart, kill-server calls=%d:\n%s", n, m.read("server-calls.log"))
	}
	adbCalls := m.read("adb-calls.log")
	if strings.Contains(adbCalls, "disconnect") {
		t.Errorf("stale-mDNS reconnect should not call adb disconnect:\n%s", adbCalls)
	}
	if !strings.Contains(adbCalls, "connect | "+newAddr) {
		t.Errorf("should connect the refreshed mDNS port:\n%s", adbCalls)
	}
	lines := strings.Split(strings.TrimSpace(m.read("scrcpy-calls.log")), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], "-s | "+newAddr) {
		t.Errorf("second scrcpy run should use refreshed wireless address:\n%s", m.read("scrcpy-calls.log"))
	}
	cfg := config.Load(filepath.Join(m.root, "config.json"), nil)
	if cfg.LastWirelessAddress != newAddr || cfg.LastSerial != newAddr {
		t.Errorf("unexpected config after stale-mDNS recovery: %+v", cfg)
	}
	if serverPID := m.serverPID(); serverPID == 0 || win.IsProcessAlive(serverPID) {
		t.Errorf("restarted adb server should be terminated on normal exit, pid=%d", serverPID)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowReconnectRestartsAdbServerBoundedMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "mdns.txt", "adb-mock-old._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+oldAddr)
	m.write(t, "connect-fail-addrs.txt", oldAddr+"\n")
	m.write(t, "scrcpy-modes.txt", "exit2\n")

	start := time.Now()
	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "20", "-PauseOnError=false")
	if res.code != 2 {
		t.Fatalf("exit=%d want 2\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if elapsed := time.Since(start); elapsed < 18*time.Second || elapsed > 30*time.Second {
		t.Errorf("reconnect wait should stay bounded around 20s, took %s", elapsed)
	}
	if !strings.Contains(res.out, "等待 20 秒后设备仍未重新连接。") {
		t.Errorf("output missing bounded timeout message:\n%s", res.out)
	}
	restarts := mockServerRestartTimes(t, m)
	if len(restarts) != 2 {
		t.Fatalf("expected 2 server restarts within 20s (about 6s and 12s), got %v\n%s", restarts, res.out)
	}
	disc := readMockUnixMilli(t, m, "disconnect-time.txt")
	if delay := restarts[0] - disc; delay < 5000 || delay > 9500 {
		t.Errorf("first restart should happen about 6s after disconnect, got %dms", delay)
	}
	if gap := restarts[1] - restarts[0]; gap < 5500 || gap > 8500 {
		t.Errorf("restart interval should be about 6s, got %dms", gap)
	}
	if n := strings.Count(m.read("server-calls.log"), "kill-server"); n != 3 {
		t.Errorf("expected initial + two reconnect restarts, kill-server calls=%d:\n%s", n, m.read("server-calls.log"))
	}
	if serverPID := m.serverPID(); serverPID == 0 || win.IsProcessAlive(serverPID) {
		t.Errorf("restarted adb server should be terminated on failure exit, pid=%d", serverPID)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowReconnectRestartServerJoinedJobStrongKillMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "mdns.txt", "adb-mock-old._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+oldAddr)
	m.write(t, "connect-fail-addrs.txt", oldAddr+"\n")
	m.write(t, "scrcpy-modes.txt", "exit2\n")

	cmd := exec.Command(filepath.Join(m.root, "BorrowMic.exe"), "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "20", "-PauseOnError=false")
	cmd.Env = m.env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}()

	m.waitFor(t, 15*time.Second, func() bool {
		return len(mockServerRestartTimes(t, m)) >= 1
	}, "重连等待期间重启专用 ADB server")
	m.waitFor(t, 3*time.Second, func() bool {
		pid := m.serverPID()
		return pid > 0 && win.IsProcessAlive(pid)
	}, "重启后的 ADB server 存活")
	restartedPID := m.serverPID()
	if restartedPID == 0 {
		t.Fatal("missing restarted adb server pid")
	}
	// 等重启回调完成 marker 写入和 Job 纳管，再模拟强杀主程序。
	time.Sleep(900 * time.Millisecond)
	if pid := m.serverPID(); pid != restartedPID {
		t.Fatalf("restarted adb server pid changed before strong-kill check: got %d want %d", pid, restartedPID)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_, _ = cmd.Process.Wait()
	m.waitFor(t, 5*time.Second, func() bool {
		return !win.IsProcessAlive(restartedPID)
	}, "强杀主程序后，重启并重新纳入 Job 的 ADB server 被内核清理")
}

func TestMainFlowReconnectUSBMock(t *testing.T) {
	m := setupMockRoot(t)
	serial := "USB-SERIAL-001"
	m.write(t, "devices.txt", serial+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "usb-replug-serial.txt", serial)
	m.write(t, "usb-replug-delay-ms.txt", "800")
	m.write(t, "scrcpy-modes.txt", "exit2\nexit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-Mode", "Usb", "-WaitSec", "2", "-ReconnectSec", "6")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "设备已重新连接："+serial+"，继续采音。") {
		t.Errorf("USB reconnect should wait for same serial to reappear:\n%s", res.out)
	}
	calls := m.read("adb-calls.log")
	if strings.Contains(calls, "mdns | services") || strings.Contains(calls, "connect | ") {
		t.Errorf("USB reconnect must not run mDNS or wireless connect:\n%s", calls)
	}
	if n := strings.Count(m.read("server-calls.log"), "kill-server"); n != 1 {
		t.Errorf("USB reconnect must not restart adb server, kill-server calls=%d:\n%s", n, m.read("server-calls.log"))
	}
	if restarts := mockServerRestartTimes(t, m); len(restarts) != 0 {
		t.Errorf("USB reconnect must have no reconnect-time server restarts, got %v", restarts)
	}
	lines := strings.Split(strings.TrimSpace(m.read("scrcpy-calls.log")), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], "-s | "+serial) {
		t.Errorf("second scrcpy run should use USB serial:\n%s", m.read("scrcpy-calls.log"))
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowSwitchesAndRestoresAudioMock(t *testing.T) {
	m := setupMockRoot(t)
	var origCap [3]string
	for role := 0; role <= 2; role++ {
		id, err := audio.GetDefaultCaptureID(role)
		if err != nil {
			t.Fatalf("get capture role %d: %v", role, err)
		}
		origCap[role] = id
	}
	origRender, err := audio.GetDefaultRenderID(0)
	if err != nil {
		t.Fatal(err)
	}
	restored := false
	defer func() {
		if !restored {
			for role := 0; role <= 2; role++ {
				if origCap[role] != "" {
					_ = audio.SetDefaultCaptureID(origCap[role], role)
				}
			}
			_ = os.Remove(filepath.Join(m.root, "bin", "audio-state.json"))
		}
	}()
	m.write(t, "devices.txt", "192.168.50.2:40000 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "scrcpy-modes.txt", "exit0\n")

	res := m.run(t, "", "-WaitSec", "2", "-ReconnectSec", "0")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{"已临时把系统默认录音（麦克风）切到虚拟声卡", "已恢复默认录音（麦克风）设备。", "已停止。"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("output missing %q:\n%s", want, res.out)
		}
	}
	restored = true
	if _, err := os.Stat(filepath.Join(m.root, "bin", "audio-state.json")); !os.IsNotExist(err) {
		t.Error("audio-state.json should be removed after restore")
	}
	for role := 0; role <= 2; role++ {
		got, _ := audio.GetDefaultCaptureID(role)
		if got != origCap[role] {
			t.Errorf("capture[%d]=%q want %q", role, got, origCap[role])
		}
	}
	if got, _ := audio.GetDefaultRenderID(0); got != origRender {
		t.Errorf("default render changed: %q want %q", got, origRender)
	}
	if serverPID := m.serverPID(); serverPID == 0 || win.IsProcessAlive(serverPID) {
		t.Errorf("dedicated adb server should be terminated on normal exit, pid=%d", serverPID)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestRestoreAudioBranchMock(t *testing.T) {
	m := setupMockRoot(t)
	binDir := filepath.Join(m.root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(binDir, "session.lock")
	statePath := filepath.Join(binDir, "audio-state.json")
	if err := os.WriteFile(lockPath, []byte("999999"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte("{invalid"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := m.run(t, "", "-RestoreAudio", "-PauseOnError=false")
	if res.code != 1 {
		t.Fatalf("invalid backup restore exit=%d want 1\n%s", res.code, res.out)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Error("invalid backup should be kept on restore failure")
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Error("stale session lock should be removed by -RestoreAudio")
	}
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	res = m.run(t, "", "-RestoreAudio")
	if res.code != 0 {
		t.Fatalf("restore without backup exit=%d\n%s", res.code, res.out)
	}
	if !strings.Contains(res.out, "没有发现需要恢复的音频设备备份。") {
		t.Errorf("unexpected output:\n%s", res.out)
	}
}

func TestNoDeviceErrorMock(t *testing.T) {
	m := setupMockRoot(t)
	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "1", "-ReconnectSec", "0", "-PauseOnError=false")
	if res.code != 1 {
		t.Fatalf("exit=%d want 1\n%s", res.code, res.out)
	}
	if !strings.Contains(res.out, "未发现可用的 ADB 设备（已等待 1 秒）") {
		t.Errorf("unexpected output:\n%s", res.out)
	}
	if _, err := os.Stat(filepath.Join(m.root, "bin", "session.lock")); !os.IsNotExist(err) {
		t.Error("session.lock should be released on failure")
	}
	if _, err := os.Stat(filepath.Join(m.root, "bin", "audio-state.json")); !os.IsNotExist(err) {
		t.Error("audio-state.json should not exist")
	}
	if serverPID := m.serverPID(); serverPID == 0 || win.IsProcessAlive(serverPID) {
		t.Errorf("dedicated adb server should be terminated on failure exit, pid=%d", serverPID)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestPauseOnErrorCliParseDefault(t *testing.T) {
	m := setupMockRoot(t)
	res := m.run(t, "\n", "-ScreenOff", "-KeepAwake")
	if res.code != 1 {
		t.Fatalf("exit=%d want 1\n%s", res.code, res.out)
	}
	if !strings.Contains(res.out, "不能同时使用 -ScreenOff 和 -KeepAwake") || !strings.Contains(res.out, "按 Enter 键关闭窗口……") {
		t.Errorf("unexpected output:\n%s", res.out)
	}
}

func TestPauseOnErrorCliParseDisabled(t *testing.T) {
	m := setupMockRoot(t)
	res := m.run(t, "", "-PauseOnError=false", "-ScreenOff", "-KeepAwake")
	if res.code != 1 {
		t.Fatalf("exit=%d want 1\n%s", res.code, res.out)
	}
	if !strings.Contains(res.out, "不能同时使用 -ScreenOff 和 -KeepAwake") {
		t.Errorf("unexpected output:\n%s", res.out)
	}
	if strings.Contains(res.out, "按 Enter 键关闭窗口……") {
		t.Errorf("pause prompt must not appear with -PauseOnError=false:\n%s", res.out)
	}
}

func TestPairMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "mdns.txt", "adb-mock._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t192.168.50.2:40001")
	m.write(t, "connect-serial.txt", "adb-mock._adb-tls-connect._tcp")

	res := m.run(t, "192.168.50.2 37000\n123456\n", "-Pair")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "配对流程结束") || !strings.Contains(res.out, "已连接无线设备并保存地址：192.168.50.2:40001") {
		t.Errorf("unexpected pair output:\n%s", res.out)
	}
	if got := strings.TrimSpace(m.read("pair-args.log")); got != "192.168.50.2:37000 123456" {
		t.Errorf("pair-args=%q", got)
	}
	if server := strings.TrimSpace(m.read("server-calls.log")); server != "" {
		t.Errorf("-Pair must not restart/stop adb server, got:\n%s", server)
	}
	cfg := config.Load(filepath.Join(m.root, "config.json"), nil)
	if cfg.LastWirelessAddress != "192.168.50.2:40001" {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestPairSkipsOtherHostMdnsMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "mdns.txt", "adb-other._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t192.168.50.9:40001")
	res := m.run(t, "192.168.50.2 37000\n123456\n192.168.50.2 40002\n", "-Pair")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{"IP 与配对手机不一致", "已连接无线设备并保存地址：192.168.50.2:40002"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("pair output missing %q:\n%s", want, res.out)
		}
	}
	calls := m.read("adb-calls.log")
	if strings.Contains(calls, "connect | 192.168.50.9:40001") {
		t.Errorf("-Pair must not auto-connect mDNS candidate from another host:\n%s", calls)
	}
	cfg := config.Load(filepath.Join(m.root, "config.json"), nil)
	if cfg.LastWirelessAddress != "192.168.50.2:40002" {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestPairEOFDoesNotHangAndPausesOnErrorDefaultMock(t *testing.T) {
	m := setupMockRoot(t)
	res := m.run(t, "", "-Pair")
	if res.code != 1 {
		t.Fatalf("exit=%d want 1\n%s", res.code, res.out)
	}
	for _, want := range []string{"读取输入已结束（EOF）", "按 Enter 键关闭窗口……"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("output missing %q:\n%s", want, res.out)
		}
	}
}

func TestRestoreAudioBranchPauseOnErrorMock(t *testing.T) {
	m := setupMockRoot(t)
	binDir := filepath.Join(m.root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(binDir, "audio-state.json")
	if err := os.WriteFile(statePath, []byte("{invalid"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := m.run(t, "\n", "-PauseOnError", "-RestoreAudio")
	if res.code != 1 {
		t.Fatalf("exit=%d want 1\n%s", res.code, res.out)
	}
	if !strings.Contains(res.out, "按 Enter 键关闭窗口……") {
		t.Errorf("output missing pause prompt:\n%s", res.out)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Error("invalid backup should be kept on restore failure")
	}
	if _, err := os.Stat(filepath.Join(binDir, "session.lock")); !os.IsNotExist(err) {
		t.Error("temporary session.lock should be released after -RestoreAudio")
	}
}

func TestAddressRetryWhileWaitingMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "devices.txt", "")
	m.write(t, "connect-fail-count.txt", "1")
	m.write(t, "scrcpy-modes.txt", "exit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "8", "-ReconnectSec", "0", "-Address", "192.168.50.2:40000")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "192.168.50.2:40000") {
		t.Errorf("output missing reconnected device:\n%s", res.out)
	}
	calls := m.read("adb-calls.log")
	if n := strings.Count(calls, "connect | 192.168.50.2:40000"); n < 2 {
		t.Errorf("expected -Address connect retry, got %d attempts:\n%s", n, calls)
	}
}

func TestStartupPrefersMdnsOverSavedWirelessMock(t *testing.T) {
	m := setupMockRoot(t)
	if err := os.WriteFile(filepath.Join(m.root, "config.json"), []byte(`{"VirtualPair":"Steam","LastWirelessAddress":"192.168.50.2:40000"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m.write(t, "devices.txt", "")
	m.write(t, "mdns.txt", "adb-mock._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t192.168.50.2:40001")
	m.write(t, "scrcpy-modes.txt", "exit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "0")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	calls := m.read("adb-calls.log")
	if !strings.Contains(calls, "connect | 192.168.50.2:40001") {
		t.Errorf("启动自动连接应优先尝试 mDNS 候选：\n%s", calls)
	}
	if strings.Contains(calls, "connect | 192.168.50.2:40000") {
		t.Errorf("mDNS 已成功时不应再尝试保存的旧地址：\n%s", calls)
	}
	if !strings.Contains(m.read("scrcpy-calls.log"), "192.168.50.2:40001") {
		t.Errorf("scrcpy 应使用 mDNS 新端口：\n%s", m.read("scrcpy-calls.log"))
	}
}

func TestStartupFallsBackToSavedWirelessWhenMdnsEmptyMock(t *testing.T) {
	m := setupMockRoot(t)
	if err := os.WriteFile(filepath.Join(m.root, "config.json"), []byte(`{"VirtualPair":"Steam","LastWirelessAddress":"192.168.50.2:40000"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m.write(t, "devices.txt", "")
	m.write(t, "mdns.txt", "")
	m.write(t, "scrcpy-modes.txt", "exit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "0")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	calls := m.read("adb-calls.log")
	if !strings.Contains(calls, "connect | 192.168.50.2:40000") {
		t.Errorf("mDNS 无候选时应回退尝试保存的旧地址：\n%s", calls)
	}
}

func TestStartupSkipsHalfOpenWirelessAndUsesMdnsMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	newAddr := "192.168.50.2:40001"
	if err := os.WriteFile(filepath.Join(m.root, "config.json"), []byte(`{"VirtualPair":"Steam","LastWirelessAddress":"`+oldAddr+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "getprop-bad-serials.txt", oldAddr+"\n")
	m.write(t, "mdns.txt", "adb-mock._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+newAddr)
	m.write(t, "scrcpy-modes.txt", "exit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "0")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	calls := m.read("adb-calls.log")
	if !strings.Contains(calls, "connect | "+newAddr) {
		t.Errorf("应跳过半开旧 transport 并连接 mDNS 新端口：\n%s", calls)
	}
	if strings.Contains(calls, "connect | "+oldAddr) {
		t.Errorf("已知无响应的旧地址不应再尝试 connect：\n%s", calls)
	}
	for _, line := range strings.Split(calls, "\n") {
		if strings.TrimSpace(line) == "disconnect" {
			t.Errorf("自动选择阶段不应调用 adb disconnect：\n%s", calls)
		}
	}
	if !strings.Contains(res.out, "无响应的无线 ADB 设备") {
		t.Errorf("缺少半开 transport 告警：\n%s", res.out)
	}
	if !strings.Contains(m.read("scrcpy-calls.log"), newAddr) {
		t.Errorf("scrcpy 应连接 mDNS 新端口：\n%s", m.read("scrcpy-calls.log"))
	}
}

func TestStatusMockReadOnly(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "devices.txt", "192.168.50.2:40000 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "config.json", `{"VirtualPair":"Steam","LastWirelessAddress":"192.168.50.2:40000","LastSerial":"192.168.50.2:40000","LastMode":"Wireless"}`)

	res := m.run(t, "", "-Status")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{"借麦运行状态", "scrcpy 5.1-mock", "Android Debug Bridge version 1.0.41-mock", "192.168.50.2:40000", "ADB 专用端口：15037", "【配置】VirtualPair='Steam'", "ClipboardSync=true"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("status output missing %q:\n%s", want, res.out)
		}
	}
	if server := strings.TrimSpace(m.read("server-calls.log")); server != "" {
		t.Errorf("-Status must not restart adb server, got:\n%s", server)
	}
	if _, err := os.Stat(filepath.Join(m.root, "bin", "session.lock")); !os.IsNotExist(err) {
		t.Error("-Status should not create session.lock")
	}
	if _, err := os.Stat(filepath.Join(m.root, "bin", "audio-state.json")); !os.IsNotExist(err) {
		t.Error("-Status should not create audio-state.json")
	}
}

func TestStatusCleansTempAdbServerMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "devices.txt", "192.168.50.2:40000 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "auto-server.txt", "1\n")

	res := m.run(t, "", "-Status")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{"借麦运行状态", "192.168.50.2:40000", "已清理本次 -Status 查询临时拉起的专用 ADB server（PID "} {
		if !strings.Contains(res.out, want) {
			t.Errorf("status output missing %q:\n%s", want, res.out)
		}
	}
	if server := strings.TrimSpace(m.read("server-calls.log")); server != "" {
		t.Errorf("-Status must not restart adb server, got:\n%s", server)
	}
	pid := m.serverPID()
	if pid == 0 {
		t.Fatal("mock should have auto-started a temporary adb server to exercise cleanup")
	}
	if win.IsProcessAlive(pid) {
		t.Errorf("temporary adb server spawned by -Status should be terminated, pid=%d", pid)
	}
}

func TestStatusCorruptConfigReadOnlyMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "devices.txt", "")
	const corrupt = "not json"
	if err := os.WriteFile(filepath.Join(m.root, "config.json"), []byte(corrupt), 0o644); err != nil {
		t.Fatal(err)
	}
	res := m.run(t, "", "-Status", "-PauseOnError=false")
	if res.code != 1 {
		t.Fatalf("exit=%d want 1\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "未备份或修改配置") {
		t.Errorf("status output should mention read-only corrupt config:\n%s", res.out)
	}
	matches, _ := filepath.Glob(filepath.Join(m.root, "config.json.corrupt-*"))
	if len(matches) != 0 {
		t.Errorf("-Status must not create corrupt config backups, got %v", matches)
	}
	data, _ := os.ReadFile(filepath.Join(m.root, "config.json"))
	if string(data) != corrupt {
		t.Errorf("-Status modified config.json: %q", data)
	}
}

func TestStatusMissingScrcpyExitCodeMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "devices.txt", "")
	if err := os.Remove(filepath.Join(m.root, "scrcpy", "scrcpy.exe")); err != nil {
		t.Fatal(err)
	}
	res := m.run(t, "", "-Status", "-PauseOnError=false")
	if res.code != 1 {
		t.Fatalf("exit=%d want 1\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "未找到") || !strings.Contains(res.out, "scrcpy.exe") {
		t.Errorf("status output should report missing scrcpy:\n%s", res.out)
	}
}

func TestOfflineWirelessNoDisconnectMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "devices.txt", "192.168.50.2:40000 offline product:mock model:MockPhone device:mock transport_id:1\n")
	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "1", "-ReconnectSec", "0", "-PauseOnError=false")
	if res.code != 1 {
		t.Fatalf("exit=%d want 1\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	if !strings.Contains(res.out, "发现 offline 的无线设备，继续等待重连") {
		t.Errorf("output missing offline notice:\n%s", res.out)
	}
	if calls := m.read("adb-calls.log"); strings.Contains(calls, "disconnect") {
		t.Errorf("offline wireless device must not trigger adb disconnect:\n%s", calls)
	}
	if serverPID := m.serverPID(); serverPID == 0 || win.IsProcessAlive(serverPID) {
		t.Errorf("dedicated adb server should be terminated on failure exit, pid=%d", serverPID)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowClipboardMissingServerMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "devices.txt", "192.168.50.2:40000 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "scrcpy-modes.txt", "exit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "0")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{"剪贴板同步：随借麦自动启动", "剪贴板同步未启动：缺少", "不影响采音", "已停止。"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("output missing %q:\n%s", want, res.out)
		}
	}
	if strings.Contains(m.read("adb-calls.log"), "push") {
		t.Errorf("missing scrcpy-server should not attempt clipboard push:\n%s", m.read("adb-calls.log"))
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowNoClipboardMock(t *testing.T) {
	m := setupMockRoot(t)
	if err := os.WriteFile(filepath.Join(m.root, "scrcpy", "scrcpy-server"), []byte("mock"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.write(t, "devices.txt", "192.168.50.2:40000 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "scrcpy-modes.txt", "exit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "0", "-NoClipboard")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{"已指定 -NoClipboard：本次不启动剪贴板同步。", "已停止。"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("output missing %q:\n%s", want, res.out)
		}
	}
	if strings.Contains(res.out, "剪贴板同步未启动") {
		t.Errorf("-NoClipboard should not attempt to start clipboard sync:\n%s", res.out)
	}
	if strings.Contains(m.read("adb-calls.log"), "push") {
		t.Errorf("-NoClipboard must not push clipboard server:\n%s", m.read("adb-calls.log"))
	}
	if strings.Contains(m.read("scrcpy-calls.log"), "--version") {
		t.Errorf("-NoClipboard should not query scrcpy version:\n%s", m.read("scrcpy-calls.log"))
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestMainFlowClipboardDisabledConfigMock(t *testing.T) {
	m := setupMockRoot(t)
	if err := os.WriteFile(filepath.Join(m.root, "scrcpy", "scrcpy-server"), []byte("mock"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.root, "config.json"), []byte(`{"VirtualPair":"Steam","ClipboardSync":false}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m.write(t, "devices.txt", "192.168.50.2:40000 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "scrcpy-modes.txt", "exit0\n")

	res := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "0")
	if res.code != 0 {
		t.Fatalf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{"配置文件 ClipboardSync=false：本次不启动剪贴板同步。", "已停止。"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("output missing %q:\n%s", want, res.out)
		}
	}
	if strings.Contains(m.read("adb-calls.log"), "push") {
		t.Errorf("ClipboardSync=false must not push clipboard server:\n%s", m.read("adb-calls.log"))
	}
	cfg := config.Load(filepath.Join(m.root, "config.json"), nil)
	if cfg.ClipboardSync {
		t.Errorf("main flow should preserve ClipboardSync=false, got %+v", cfg)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestClipboardOnlyBranchMock(t *testing.T) {
	m := setupMockRoot(t)
	if err := os.WriteFile(filepath.Join(m.root, "scrcpy", "scrcpy-server"), []byte("mock"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.write(t, "devices.txt", "192.168.50.2:40000 device product:mock model:MockPhone device:mock transport_id:1\n")

	res := m.run(t, "", "-Clipboard", "-WaitSec", "2", "-ReconnectSec", "0", "-PauseOnError=false")
	if res.code != 1 {
		t.Fatalf("exit=%d want 1\nstdout:\n%s\nstderr:\n%s", res.code, res.out, res.err)
	}
	for _, want := range []string{"借麦：剪贴板同步", "剪贴板同步运行中", "剪贴板同步已中断"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("output missing %q:\n%s", want, res.out)
		}
	}
	adbCalls := m.read("adb-calls.log")
	for _, want := range []string{"push", "reverse", "app_process"} {
		if !strings.Contains(adbCalls, want) {
			t.Errorf("adb calls missing %q:\n%s", want, adbCalls)
		}
	}
	if _, err := os.Stat(filepath.Join(m.root, "bin", "session.lock")); !os.IsNotExist(err) {
		t.Error("-Clipboard branch should release session.lock")
	}
	if serverPID := m.serverPID(); serverPID == 0 || win.IsProcessAlive(serverPID) {
		t.Errorf("dedicated adb server should be terminated after -Clipboard failure, pid=%d", serverPID)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}

func TestKillMainJobAndLockMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "devices.txt", "192.168.50.2:40000 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "scrcpy-modes.txt", "sleep\n")

	first := exec.Command(filepath.Join(m.root, "BorrowMic.exe"), "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "0")
	first.Dir = m.root
	first.Env = m.env
	var outBuf, errBuf bytes.Buffer
	first.Stdout = &outBuf
	first.Stderr = &errBuf
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if first.ProcessState == nil {
			_ = first.Process.Kill()
			_, _ = first.Process.Wait()
		}
	}()

	lockPath := filepath.Join(m.root, "bin", "session.lock")
	scrcpyPidPath := filepath.Join(m.stateDir, "scrcpy-pid.txt")
	m.waitFor(t, 15*time.Second, func() bool {
		_, errP := os.Stat(scrcpyPidPath)
		_, errL := os.Stat(lockPath)
		return errP == nil && errL == nil && m.serverPID() > 0
	}, "first BorrowMic session, adb server and scrcpy to start")
	serverPID := m.serverPID()
	if serverPID == 0 || !win.IsProcessAlive(serverPID) {
		t.Fatalf("dedicated adb server should be alive while running, pid=%d", serverPID)
	}

	// 已去掉看门狗：本次会话只应有主进程一个 BorrowMic.exe
	if pids := borrowMicPIDs(m.root); len(pids) != 1 {
		t.Fatalf("expected only one BorrowMic.exe (no watchdog), got %v", pids)
	}

	// 第二个实例应被会话锁拒绝，且不应触碰 adb server 或状态文件
	serverCallsBefore := strings.Count(m.read("server-calls.log"), "\n")
	second := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "1", "-ReconnectSec", "0", "-PauseOnError=false")
	if second.code != 1 {
		t.Fatalf("second instance exit=%d, want 1\n%s", second.code, second.out)
	}
	if !strings.Contains(second.out, "借麦已经在另一个窗口运行") {
		t.Errorf("second instance output:\n%s", second.out)
	}
	if serverCallsAfter := strings.Count(m.read("server-calls.log"), "\n"); serverCallsAfter != serverCallsBefore {
		t.Errorf("rejected second instance touched adb server: before=%d after=%d", serverCallsBefore, serverCallsAfter)
	}
	if !win.IsProcessAlive(uint32(first.Process.Pid)) {
		t.Fatal("first instance should still be running after second was rejected")
	}

	scrcpyPidBytes, _ := os.ReadFile(scrcpyPidPath)
	var scrcpyPID uint32
	for _, ch := range strings.TrimSpace(string(scrcpyPidBytes)) {
		scrcpyPID = scrcpyPID*10 + uint32(ch-'0')
	}
	if scrcpyPID == 0 || !win.IsProcessAlive(scrcpyPID) {
		t.Fatalf("mock scrcpy should be alive before kill, pid=%d", scrcpyPID)
	}

	// 强杀主程序（TerminateProcess，等价直接关闭窗口）：
	// scrcpy 与 15037 专用 adb server 由各自独立的 Job Object 结束；
	// 不调用 adb disconnect；失效会话锁留给下次启动清理。
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_, _ = first.Process.Wait()

	m.waitFor(t, 5*time.Second, func() bool {
		return !win.IsProcessAlive(scrcpyPID) && !win.IsProcessAlive(serverPID)
	}, "mock scrcpy and adb server to be terminated by Job Objects")
	m.waitNoBorrowMic(t, 5*time.Second)
	if calls := m.read("adb-calls.log"); strings.Contains(calls, "disconnect") {
		t.Errorf("force-killed session should not call adb disconnect:\n%s", calls)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Errorf("force-killed session should leave stale lock for next run: %v", err)
	}

	// 下次启动：清理失效锁，重新启动专用 adb server，然后正常连接并退出
	m.write(t, "scrcpy-modes.txt", "exit0\n")
	next := m.run(t, "", "-NoSwitchDefault", "-WaitSec", "2", "-ReconnectSec", "0")
	if next.code != 0 {
		t.Fatalf("next start after force kill exit=%d\nstdout:\n%s\nstderr:\n%s", next.code, next.out, next.err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Error("stale session.lock should be cleared by next start's normal exit")
	}
	if nextPID := m.serverPID(); nextPID == 0 || nextPID == serverPID || win.IsProcessAlive(nextPID) {
		t.Errorf("next start should restart and then terminate a new adb server, old=%d new=%d", serverPID, nextPID)
	}
	m.waitNoBorrowMic(t, 5*time.Second)
}
