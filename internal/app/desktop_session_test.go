package app

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"borrowmic/internal/adb"
	"borrowmic/internal/cli"
	"borrowmic/internal/config"
	"borrowmic/internal/console"
	"borrowmic/internal/uibridge"
	"borrowmic/internal/win"
)

type testDesktopRuntime struct {
	mgr      *desktopSessionManager
	cancel   context.CancelFunc
	done     chan struct{}
	stopOnce sync.Once
	stopped  bool
}

func (d *testDesktopRuntime) stop() {
	d.stopOnce.Do(func() {
		d.cancel()
		select {
		case <-d.done:
			d.stopped = true
		case <-time.After(10 * time.Second):
		}
	})
}

func startTestDesktopRuntime(t *testing.T, m *mockRoot, cfg *config.Config, waitSec, reconnectSec int) *testDesktopRuntime {
	t.Helper()
	return startTestDesktopRuntimeWithOptions(t, m, cfg, waitSec, reconnectSec, nil)
}

func startTestDesktopRuntimeWithOptions(t *testing.T, m *mockRoot, cfg *config.Config, waitSec, reconnectSec int, mutate func(*cli.Options)) *testDesktopRuntime {
	t.Helper()
	t.Setenv("MOCK_STATE_DIR", m.stateDir)
	if err := config.Save(filepath.Join(m.root, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}
	adb.SetEnv(adb.ServerPort)
	paths := ResolvePaths(m.root)
	hub := uibridge.NewHub(2000)
	con := console.NewLogOnly(hub.Add)
	save := func(c *config.Config, dev *adb.Device, info adb.DeviceInfo) error {
		return config.Update(paths.Config, func(latest *config.Config) error {
			latest.LastSerial = c.LastSerial
			latest.LastMode = c.LastMode
			latest.LastWirelessAddress = c.LastWirelessAddress
			if dev != nil && dev.Wireless {
				adb.RecordWirelessConnection(latest, *dev, info)
			}
			return nil
		})
	}
	opts := cli.DefaultOptions()
	opts.WaitSec = waitSec
	opts.ReconnectSec = reconnectSec
	opts.NoSwitchDefault = true
	opts.NoClipboard = true
	if mutate != nil {
		mutate(&opts)
	}
	loaded := config.Load(paths.Config, nil)
	mgr := newDesktopSessionManager(&opts, paths, loaded, save, con)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		mgr.run(ctx, loaded)
	}()
	rt := &testDesktopRuntime{mgr: mgr, cancel: cancel, done: done}
	t.Cleanup(func() {
		rt.stop()
		if !rt.stopped {
			t.Errorf("桌面会话执行器未能在 10 秒内退出")
		}
	})
	return rt
}

func waitDesktopState(t *testing.T, mgr *desktopSessionManager, timeout time.Duration, desc string, pred func(uibridge.SessionState) bool) uibridge.SessionState {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last uibridge.SessionState
	for time.Now().Before(deadline) {
		last = mgr.Session()
		if pred(last) {
			return last
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("等待 %s 超时，当前状态：%+v", desc, last)
	return last
}

func scrcpyCallCount(m *mockRoot) int {
	raw := strings.TrimSpace(m.read("scrcpy-calls.log"))
	if raw == "" {
		return 0
	}
	return len(strings.Split(raw, "\n"))
}

func mockClipboardPID(m *mockRoot) uint32 {
	raw := strings.TrimSpace(m.read("clipboard-pid.txt"))
	n, _ := strconv.ParseUint(raw, 10, 64)
	return uint32(n)
}

func clipboardLaunchCount(m *mockRoot) int {
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(m.read("clipboard-calls.log")), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "launched ") {
			n++
		}
	}
	return n
}

func mockScrcpySessionCount(m *mockRoot) int {
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(m.read("scrcpy-calls.log")), "\n") {
		if strings.Contains(line, "--audio-source=mic") {
			n++
		}
	}
	return n
}

func mockScrcpyPID(m *mockRoot) uint32 {
	raw := strings.TrimSpace(m.read("scrcpy-pid.txt"))
	n, _ := strconv.ParseUint(raw, 10, 32)
	return uint32(n)
}

func waitMockScrcpyRunning(t *testing.T, m *mockRoot, count int) uint32 {
	t.Helper()
	m.waitFor(t, 5*time.Second, func() bool {
		pid := mockScrcpyPID(m)
		return mockScrcpySessionCount(m) >= count && pid > 0 && win.IsProcessAlive(pid)
	}, "mock scrcpy running")
	return mockScrcpyPID(m)
}

func TestDesktopSessionConnectFailureStaysIdleAndDisconnectAllStopsMock(t *testing.T) {
	m := setupMockRoot(t)
	cfg := config.Default()
	cfg.ClipboardSync = false
	// 未设置默认连接地址：启动自动连接时不会去尝试已保存设备，只等待局域网发现。
	cfg.PairedDevices = []config.PairedDevice{{
		ID: "SN-B", Name: "手机B", Model: "MockPhone 2206123SC", Address: "192.168.50.3:40002",
	}}
	m.write(t, "serialno-map.txt", "adb-b._adb-tls-connect._tcp=SN-B\n")
	m.write(t, "connect-serial.txt", "adb-b._adb-tls-connect._tcp\n")
	m.write(t, "scrcpy-modes.txt", "sleep\n")
	rt := startTestDesktopRuntime(t, m, cfg, 1, 1)

	// 启动时局域网无设备：自动连接失败后必须保持 idle，后台执行器不能退出。
	idle := waitDesktopState(t, rt.mgr, 4*time.Second, "启动自动连接失败后 idle", func(st uibridge.SessionState) bool {
		return st.State == "idle" && st.Message != ""
	})
	if idle.Message == "" || strings.Contains(idle.Message, "所有功能均已关闭") {
		t.Fatalf("启动失败应显示可读原因：%+v", idle)
	}

	// 手动连接失败：回到 idle，之后仍能继续接受手动连接。
	m.write(t, "connect-fail.txt", "1\n")
	if err := rt.mgr.RequestConnect(uibridge.ConnectRequest{
		DeviceID: "SN-B", DeviceName: "手机B", Connection: "wireless", Address: "192.168.50.3:40002",
	}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 3*time.Second, "手动连接中", func(st uibridge.SessionState) bool { return st.State == "connecting" })
	failed := waitDesktopState(t, rt.mgr, 4*time.Second, "手动连接失败回到 idle", func(st uibridge.SessionState) bool {
		return st.State == "idle" && strings.Contains(st.Message, "连接失败")
	})
	if !strings.Contains(failed.Message, "连接失败") {
		t.Fatalf("失败信息异常：%+v", failed)
	}
	os.Remove(filepath.Join(m.stateDir, "connect-fail.txt"))

	if err := rt.mgr.RequestConnect(uibridge.ConnectRequest{
		DeviceID: "SN-B", DeviceName: "手机B", Connection: "wireless", Address: "192.168.50.3:40002",
	}); err != nil {
		t.Fatal(err)
	}
	running := waitDesktopState(t, rt.mgr, 5*time.Second, "手动连接成功 running", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-B" && st.Connection == "wireless"
	})
	if running.Serial != "adb-b._adb-tls-connect._tcp" || running.Address != "192.168.50.3:40002" {
		t.Fatalf("running snapshot=%+v", running)
	}
	pid := waitMockScrcpyRunning(t, m, 1)
	if !strings.Contains(m.read("scrcpy-calls.log"), "adb-b._adb-tls-connect._tcp") {
		t.Fatalf("scrcpy 应连接目标 B：\n%s", m.read("scrcpy-calls.log"))
	}
	// 连接成功必须落档：Last* 与 PairedDevices 都更新。
	savedCfg := config.Load(filepath.Join(m.root, "config.json"), nil)
	if savedCfg.LastSerial != "adb-b._adb-tls-connect._tcp" || savedCfg.LastMode != "Wireless" || savedCfg.LastWirelessAddress != "192.168.50.3:40002" {
		t.Fatalf("成功后应持久化运行时连接：%+v", savedCfg)
	}
	if len(savedCfg.PairedDevices) != 1 || savedCfg.PairedDevices[0].ID != "SN-B" || savedCfg.PairedDevices[0].Address != "192.168.50.3:40002" {
		t.Fatalf("无线设备应记录地址：%+v", savedCfg.PairedDevices)
	}

	if err := rt.mgr.RequestDisconnect(); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 2*time.Second, "断开所有后 disconnected", func(st uibridge.SessionState) bool {
		return st.State == "disconnected"
	})
	m.waitFor(t, 5*time.Second, func() bool {
		return strings.Contains(m.read("adb-calls.log"), "\ndisconnect\n") || strings.HasPrefix(m.read("adb-calls.log"), "disconnect\n")
	}, "adb disconnect 调用")
	m.waitFor(t, 5*time.Second, func() bool {
		return pid == 0 || !win.IsProcessAlive(pid)
	}, "旧 scrcpy 退出")
	// 本次运行内不自动重连：等待超过 ReconnectSec 后仍为 disconnected，且不再启动 scrcpy。
	time.Sleep(1500 * time.Millisecond)
	if st := rt.mgr.Session(); st.State != "disconnected" {
		t.Fatalf("手动断开后不应自动重连：%+v", st)
	}
	if scrcpyCallCount(m) != 1 {
		t.Fatalf("断开后不应再启动 scrcpy：\n%s", m.read("scrcpy-calls.log"))
	}
	if strings.TrimSpace(m.read("devices.txt")) != "" {
		t.Fatalf("adb disconnect 后无线设备应被移除：%q", m.read("devices.txt"))
	}
	rt.stop()
	if !rt.stopped {
		t.Fatal("管理器退出超时")
	}
	if _, err := os.Stat(filepath.Join(m.root, "bin", "session.lock")); !os.IsNotExist(err) {
		t.Fatal("退出后应释放 session.lock")
	}
}

func TestDesktopSessionConnectSavedHalfOpenFallsBackToMdnsMock(t *testing.T) {
	m := setupMockRoot(t)
	cfg := config.Default()
	cfg.ClipboardSync = false
	oldAddr := "192.168.50.3:40002"
	newAddr := "192.168.50.3:40003"
	newSerial := "adb-b-new._adb-tls-connect._tcp"
	cfg.PairedDevices = []config.PairedDevice{{
		ID: "SN-B", Name: "手机B", Model: "MockPhone 2206123SC", Address: oldAddr,
	}}
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "getprop-bad-serials.txt", oldAddr+"\n")
	m.write(t, "connect-already.txt", oldAddr)
	m.write(t, "connect-serial.txt", newSerial+"\n")
	m.write(t, "serialno-map.txt", oldAddr+"=SN-OTHER\n"+newSerial+"=SN-B\n")
	m.write(t, "mdns.txt", "")
	m.write(t, "scrcpy-modes.txt", "sleep\n")
	rt := startTestDesktopRuntime(t, m, cfg, 4, 1)

	waitDesktopState(t, rt.mgr, 6*time.Second, "启动自动连接失败后 idle", func(st uibridge.SessionState) bool {
		return st.State == "idle" && st.Message != ""
	})
	// 手动点击已保存设备：旧地址 connect 返回 already 且当前 transport 半开，
	// 必须限时清理并继续尝试 mDNS 新端口，不能被旧地址长期阻塞。
	m.write(t, "mdns.txt", "adb-b-new._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+newAddr)
	if err := rt.mgr.RequestConnect(uibridge.ConnectRequest{
		DeviceID: "SN-B", DeviceName: "手机B", Connection: "wireless", Address: oldAddr,
	}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 8*time.Second, "旧地址半开时转用 mDNS 候选成功", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-B" && st.Serial == newSerial
	})
	calls := m.read("adb-calls.log")
	if !strings.Contains(calls, "connect | "+oldAddr) || !strings.Contains(calls, "connect | "+newAddr) {
		t.Fatalf("应先尝试旧地址再尝试 mDNS 新端口：\n%s", calls)
	}
	m.waitFor(t, 5*time.Second, func() bool {
		return strings.Contains(m.read("scrcpy-calls.log"), newSerial)
	}, "scrcpy 使用 mDNS 新端口设备")
	if !strings.Contains(m.read("scrcpy-calls.log"), newSerial) {
		t.Fatalf("scrcpy 应连接 mDNS 新端口设备：\n%s", m.read("scrcpy-calls.log"))
	}
}

func TestDesktopSessionSwitchWirelessKeepsOneActiveMock(t *testing.T) {
	m := setupMockRoot(t)
	cfg := config.Default()
	cfg.ClipboardSync = false
	cfg.LastWirelessAddress = "192.168.50.2:40001"
	cfg.PairedDevices = []config.PairedDevice{
		{ID: "SN-A", Name: "手机A", Model: "MockPhone 2206123SC", Address: "192.168.50.2:40001"},
		{ID: "SN-B", Name: "手机B", Model: "MockPhone 2206123SC", Address: "192.168.50.3:40002"},
	}
	m.write(t, "devices.txt", "192.168.50.2:40001 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "192.168.50.2:40001=SN-A\nadb-b._adb-tls-connect._tcp=SN-B\n")
	m.write(t, "connect-serial.txt", "adb-b._adb-tls-connect._tcp\n")
	m.write(t, "scrcpy-modes.txt", "sleep\nsleep\n")
	rt := startTestDesktopRuntime(t, m, cfg, 1, 1)

	waitDesktopState(t, rt.mgr, 5*time.Second, "自动连接 A 运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-A"
	})
	pidA := waitMockScrcpyRunning(t, m, 1)

	// 点击 B 的“连接”：自动停止 A、执行 adb disconnect 并只启动 B。
	if err := rt.mgr.RequestConnect(uibridge.ConnectRequest{
		DeviceID: "SN-B", DeviceName: "手机B", Connection: "wireless", Address: "192.168.50.3:40002",
	}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 6*time.Second, "切换到 B 运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-B" && st.Serial == "adb-b._adb-tls-connect._tcp"
	})
	waitMockScrcpyRunning(t, m, 2)
	m.waitFor(t, 5*time.Second, func() bool { return pidA == 0 || !win.IsProcessAlive(pidA) }, "A 的 scrcpy 停止")
	if scrcpyCallCount(m) != 2 {
		t.Fatalf("A→B 切换应只启动两次 scrcpy（A、B）：\n%s", m.read("scrcpy-calls.log"))
	}
	lines := strings.Split(strings.TrimSpace(m.read("scrcpy-calls.log")), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], "adb-b._adb-tls-connect._tcp") {
		t.Fatalf("最后一次 scrcpy 应为 B：\n%s", m.read("scrcpy-calls.log"))
	}
	if logs := m.read("adb-calls.log"); !strings.Contains(logs, "\ndisconnect\n") && !strings.HasPrefix(logs, "disconnect\n") {
		t.Fatalf("切换应调用无参数 adb disconnect：\n%s", logs)
	}
	devs := m.read("devices.txt")
	if strings.Contains(devs, "192.168.50.2:40001") || !strings.Contains(devs, "adb-b._adb-tls-connect._tcp") {
		t.Fatalf("切换后 ADB 只应保留 B：\n%s", devs)
	}
	savedCfg := config.Load(filepath.Join(m.root, "config.json"), nil)
	if len(savedCfg.PairedDevices) != 2 || savedCfg.LastSerial != "adb-b._adb-tls-connect._tcp" || savedCfg.LastWirelessAddress != "192.168.50.3:40002" {
		t.Fatalf("切换后配置异常：%+v", savedCfg)
	}
	rt.stop()
	if !rt.stopped {
		t.Fatal("管理器退出超时")
	}
}

func TestDesktopSessionWirelessSwitchStopsUSBAndKeepsUSBInAdbMock(t *testing.T) {
	m := setupMockRoot(t)
	cfg := config.Default()
	cfg.ClipboardSync = false
	cfg.PairedDevices = []config.PairedDevice{{
		ID: "SN-B", Name: "手机B", Model: "MockPhone 2206123SC", Address: "192.168.50.3:40002",
	}}
	m.write(t, "devices.txt", "USB-A device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "USB-A=SN-USB\nadb-b._adb-tls-connect._tcp=SN-B\n")
	m.write(t, "connect-serial.txt", "adb-b._adb-tls-connect._tcp\n")
	m.write(t, "scrcpy-modes.txt", "sleep\nsleep\n")
	rt := startTestDesktopRuntime(t, m, cfg, 1, 1)

	usbRunning := waitDesktopState(t, rt.mgr, 5*time.Second, "自动使用 USB", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.Connection == "usb" && st.Serial == "USB-A"
	})
	if usbRunning.DeviceID != "SN-USB" {
		t.Fatalf("USB snapshot=%+v", usbRunning)
	}
	pidUSB := waitMockScrcpyRunning(t, m, 1)

	if err := rt.mgr.RequestConnect(uibridge.ConnectRequest{
		DeviceID: "SN-B", DeviceName: "手机B", Connection: "wireless", Address: "192.168.50.3:40002",
	}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 6*time.Second, "无线 B 运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.Connection == "wireless" && st.DeviceID == "SN-B"
	})
	waitMockScrcpyRunning(t, m, 2)
	m.waitFor(t, 5*time.Second, func() bool { return pidUSB == 0 || !win.IsProcessAlive(pidUSB) }, "USB 会话的 scrcpy 停止")
	if scrcpyCallCount(m) != 2 {
		t.Fatalf("USB→无线只应有两个会话：\n%s", m.read("scrcpy-calls.log"))
	}
	devs := m.read("devices.txt")
	if !strings.Contains(devs, "USB-A") || !strings.Contains(devs, "adb-b._adb-tls-connect._tcp") {
		t.Fatalf("adb disconnect 不应移除 USB，且应连上 B：\n%s", devs)
	}
	if strings.Contains(devs, "192.168.50.2:40001") {
		t.Fatalf("不应残留旧无线设备：\n%s", devs)
	}

	if err := rt.mgr.RequestDisconnect(); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 2*time.Second, "断开所有", func(st uibridge.SessionState) bool { return st.State == "disconnected" })
	m.waitFor(t, 10*time.Second, func() bool {
		d := m.read("devices.txt")
		return !strings.Contains(d, "adb-b._adb-tls-connect._tcp")
	}, "无线 B 被 adb disconnect 移除")
	time.Sleep(300 * time.Millisecond)
	if devs := m.read("devices.txt"); !strings.Contains(devs, "USB-A") {
		t.Fatalf("adb disconnect 后 USB 仍应在 ADB 中：%q", devs)
	}
	if scrcpyCallCount(m) != 2 {
		t.Fatalf("断开后不应重连或重启 scrcpy：\n%s", m.read("scrcpy-calls.log"))
	}
	rt.stop()
	if !rt.stopped {
		t.Fatal("管理器退出超时")
	}
}

func TestDesktopSessionCancelDuringReconnectWaitMock(t *testing.T) {
	m := setupMockRoot(t)
	cfg := config.Default()
	cfg.ClipboardSync = false
	cfg.LastWirelessAddress = "192.168.50.2:40001"
	cfg.PairedDevices = []config.PairedDevice{{
		ID: "SN-A", Name: "手机A", Model: "MockPhone 2206123SC", Address: "192.168.50.2:40001",
	}}
	m.write(t, "devices.txt", "192.168.50.2:40001 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "192.168.50.2:40001=SN-A\n")
	m.write(t, "scrcpy-modes.txt", "exit2\n")
	rt := startTestDesktopRuntime(t, m, cfg, 1, 20)

	waitDesktopState(t, rt.mgr, 6*time.Second, "进入等待重连", func(st uibridge.SessionState) bool {
		return st.State == "reconnecting" && st.DeviceID == "SN-A"
	})
	// 等待重连期间点击“断开所有”：立即取消重连，不启动新的 scrcpy。
	if err := rt.mgr.RequestDisconnect(); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 2*time.Second, "取消重连并断开", func(st uibridge.SessionState) bool { return st.State == "disconnected" })
	m.waitFor(t, 5*time.Second, func() bool {
		logs := m.read("adb-calls.log")
		return strings.Contains(logs, "\ndisconnect\n") || strings.HasPrefix(logs, "disconnect\n")
	}, "取消重连时执行 adb disconnect")
	time.Sleep(500 * time.Millisecond)
	if st := rt.mgr.Session(); st.State != "disconnected" {
		t.Fatalf("取消重连后应保持 disconnected：%+v", st)
	}
	if scrcpyCallCount(m) != 1 {
		t.Fatalf("取消重连后不应启动新 scrcpy：\n%s", m.read("scrcpy-calls.log"))
	}
	rt.stop()
	if !rt.stopped {
		t.Fatal("管理器退出超时")
	}
}

func TestDesktopSessionHotFeaturesLazyInitAndAutoReconnectMock(t *testing.T) {
	m := setupMockRoot(t)
	cfg := config.Default()
	cfg.MicEnabled = false
	cfg.ClipboardSync = false
	cfg.LastWirelessAddress = "192.168.50.2:40001"
	cfg.PairedDevices = []config.PairedDevice{{
		ID: "SN-A", Name: "手机A", Model: "MockPhone 2206123SC", Address: "192.168.50.2:40001",
	}}
	m.write(t, "devices.txt", "192.168.50.2:40001 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "192.168.50.2:40001=SN-A\n")
	m.write(t, "scrcpy-modes.txt", "sleep\nsleep\n")
	rt := startTestDesktopRuntime(t, m, cfg, 1, 1)

	idle := waitDesktopState(t, rt.mgr, 3*time.Second, "两项功能关闭时 idle", func(st uibridge.SessionState) bool {
		return st.State == "idle" && strings.Contains(st.Message, "所有功能均已关闭")
	})
	if idle.MicEnabled || idle.ClipboardSync {
		t.Fatalf("关闭功能时快照开关应全为 false：%+v", idle)
	}
	if _, err := os.Stat(filepath.Join(m.root, "bin", "session.lock")); !os.IsNotExist(err) {
		t.Fatal("两项功能关闭启动时不应抢占 session.lock")
	}
	if scrcpyCallCount(m) != 0 {
		t.Fatalf("两项功能关闭时不应启动 scrcpy：\n%s", m.read("scrcpy-calls.log"))
	}

	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: true, ClipboardSync: false}); err != nil {
		t.Fatal(err)
	}
	running := waitDesktopState(t, rt.mgr, 5*time.Second, "热开启麦克风后自动连接", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-A"
	})
	if !running.MicEnabled || running.ClipboardSync {
		t.Fatalf("热开启后快照开关异常：%+v", running)
	}
	waitMockScrcpyRunning(t, m, 1)
	if _, err := os.Stat(filepath.Join(m.root, "bin", "session.lock")); err != nil {
		t.Fatalf("首次启用后应已初始化 session.lock：%v", err)
	}

	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: false, ClipboardSync: false}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 4*time.Second, "热关闭全部功能后 idle", func(st uibridge.SessionState) bool {
		return st.State == "idle" && strings.Contains(st.Message, "所有功能均已关闭")
	})
	m.waitFor(t, 5*time.Second, func() bool {
		pid := mockScrcpyPID(m)
		return pid == 0 || !win.IsProcessAlive(pid)
	}, "热关闭后 scrcpy 退出")
	if scrcpyCallCount(m) != 1 {
		t.Fatalf("热关闭不应再启动 scrcpy：\n%s", m.read("scrcpy-calls.log"))
	}
	if logs := m.read("adb-calls.log"); strings.Contains(logs, "\ndisconnect\n") || strings.HasPrefix(logs, "disconnect\n") {
		t.Fatalf("热关闭全部功能不应执行用户式 adb disconnect：\n%s", logs)
	}

	// 未处于手动断开状态：重新开启功能后应复用现有在线设备自动连接。
	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: true, ClipboardSync: false}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 5*time.Second, "重新开启麦克风后自动连接", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-A"
	})
	waitMockScrcpyRunning(t, m, 2)
	rt.stop()
	if !rt.stopped {
		t.Fatal("管理器退出超时")
	}
	if _, err := os.Stat(filepath.Join(m.root, "bin", "session.lock")); !os.IsNotExist(err) {
		t.Fatal("退出后应释放 session.lock")
	}
}

func TestDesktopSessionFileTransferOnlyAutoConnectAndDetectDisconnectMock(t *testing.T) {
	m := setupMockRoot(t)
	cfg := config.Default()
	cfg.MicEnabled = false
	cfg.ClipboardSync = false
	cfg.FileTransfer = true
	cfg.LastWirelessAddress = "192.168.50.2:40001"
	cfg.PairedDevices = []config.PairedDevice{{
		ID: "SN-A", Name: "手机A", Model: "MockPhone 2206123SC", Address: "192.168.50.2:40001",
	}}
	m.write(t, "devices.txt", "192.168.50.2:40001 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "192.168.50.2:40001=SN-A\n")
	rt := startTestDesktopRuntime(t, m, cfg, 1, 1)

	running := waitDesktopState(t, rt.mgr, 5*time.Second, "仅开启文件互传启动后自动连接", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-A"
	})
	if !running.FileTransfer || running.MicEnabled || running.ClipboardSync {
		t.Fatalf("仅文件互传时快照开关异常：%+v", running)
	}
	if scrcpyCallCount(m) != 0 {
		t.Fatalf("仅文件互传时不应启动 scrcpy：\n%s", m.read("scrcpy-calls.log"))
	}

	// 仅文件互传时没有 scrcpy 连接可感知断线，心跳应发现设备丢失并进入统一重连。
	m.write(t, "connect-fail.txt", "1\n")
	m.write(t, "devices.txt", "")
	waitDesktopState(t, rt.mgr, 12*time.Second, "文件互传心跳检测设备断开后进入重连", func(st uibridge.SessionState) bool {
		return st.State == "reconnecting"
	})

	rt.stop()
	if !rt.stopped {
		t.Fatal("管理器退出超时")
	}
	if _, err := os.Stat(filepath.Join(m.root, "bin", "session.lock")); !os.IsNotExist(err) {
		t.Fatal("退出后应释放 session.lock")
	}
}

func TestDesktopSessionFileHeartbeatOnlyWhenMicAndClipboardOffMock(t *testing.T) {
	m := setupMockRoot(t)
	cfg := config.Default()
	cfg.MicEnabled = true
	cfg.ClipboardSync = false
	cfg.FileTransfer = true
	cfg.LastWirelessAddress = "192.168.50.2:40001"
	cfg.PairedDevices = []config.PairedDevice{{
		ID: "SN-A", Name: "手机A", Model: "MockPhone 2206123SC", Address: "192.168.50.2:40001",
	}}
	m.write(t, "devices.txt", "192.168.50.2:40001 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "192.168.50.2:40001=SN-A\n")
	m.write(t, "scrcpy-modes.txt", "sleep\n")
	rt := startTestDesktopRuntime(t, m, cfg, 1, 1)

	waitDesktopState(t, rt.mgr, 5*time.Second, "麦克风与文件互传同时开启时自动连接", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-A"
	})
	waitMockScrcpyRunning(t, m, 1)

	devicesCalls := func() int {
		n := 0
		for _, line := range strings.Split(m.read("adb-calls.log"), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "devices") {
				n++
			}
		}
		return n
	}
	before := devicesCalls()
	time.Sleep(2600 * time.Millisecond)
	if got := devicesCalls(); got != before {
		t.Fatalf("麦克风开启时不应运行文件互传 adb 心跳：devices 调用从 %d 增至 %d\n%s", before, got, m.read("adb-calls.log"))
	}

	// 关闭麦克风、只留文件互传后，心跳应接管断线检测。
	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: false, ClipboardSync: false, FileTransfer: true}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 3*time.Second, "关闭麦克风后文件互传会话保持运行中", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-A"
	})
	m.write(t, "connect-fail.txt", "1\n")
	m.write(t, "devices.txt", "")
	waitDesktopState(t, rt.mgr, 12*time.Second, "仅文件互传心跳检测设备断开后进入重连", func(st uibridge.SessionState) bool {
		return st.State == "reconnecting"
	})

	rt.stop()
	if !rt.stopped {
		t.Fatal("管理器退出超时")
	}
	if _, err := os.Stat(filepath.Join(m.root, "bin", "session.lock")); !os.IsNotExist(err) {
		t.Fatal("退出后应释放 session.lock")
	}
}

func TestDesktopSessionDisconnectAllWhenAllFeaturesOffMock(t *testing.T) {
	m := setupMockRoot(t)
	cfg := config.Default()
	cfg.MicEnabled = true
	cfg.ClipboardSync = false
	cfg.LastWirelessAddress = "192.168.50.2:40001"
	cfg.PairedDevices = []config.PairedDevice{{
		ID: "SN-A", Name: "手机A", Model: "MockPhone 2206123SC", Address: "192.168.50.2:40001",
	}}
	m.write(t, "devices.txt", "192.168.50.2:40001 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "192.168.50.2:40001=SN-A\n")
	m.write(t, "scrcpy-modes.txt", "sleep\n")
	rt := startTestDesktopRuntime(t, m, cfg, 1, 1)

	waitDesktopState(t, rt.mgr, 5*time.Second, "自动连接 A 运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-A"
	})
	pid := waitMockScrcpyRunning(t, m, 1)

	// 运行中热关闭全部功能只停止会话、不执行 adb disconnect，无线 transport 可能残留。
	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: false, ClipboardSync: false}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 4*time.Second, "热关闭全部功能后 idle", func(st uibridge.SessionState) bool {
		return st.State == "idle" && strings.Contains(st.Message, "所有功能均已关闭")
	})
	m.waitFor(t, 5*time.Second, func() bool { return pid == 0 || !win.IsProcessAlive(pid) }, "热关闭后 scrcpy 退出")
	if logs := m.read("adb-calls.log"); strings.Contains(logs, "\ndisconnect\n") || strings.HasPrefix(logs, "disconnect\n") {
		t.Fatalf("热关闭全部功能本身不应执行 adb disconnect：\n%s", logs)
	}

	// 功能全关时仍允许“断开所有”，并真正清理残留无线连接。
	if err := rt.mgr.RequestDisconnect(); err != nil {
		t.Fatalf("功能全关时“断开所有”应被接受：%v", err)
	}
	waitDesktopState(t, rt.mgr, 3*time.Second, "功能全关时断开所有", func(st uibridge.SessionState) bool {
		return st.State == "disconnected"
	})
	m.waitFor(t, 5*time.Second, func() bool {
		logs := m.read("adb-calls.log")
		return strings.Contains(logs, "\ndisconnect\n") || strings.HasPrefix(logs, "disconnect\n")
	}, "功能全关时执行 adb disconnect")
	m.waitFor(t, 5*time.Second, func() bool {
		return !strings.Contains(m.read("devices.txt"), "192.168.50.2:40001")
	}, "残留无线连接被清理")

	// 前端已禁用连接，后端仍保留防线：功能全关时拒绝手动连接。
	if err := rt.mgr.RequestConnect(uibridge.ConnectRequest{
		DeviceID: "SN-A", DeviceName: "手机A", Connection: "wireless", Address: "192.168.50.2:40001",
	}); err == nil || !strings.Contains(err.Error(), "均已关闭") {
		t.Fatalf("功能全关时手动连接应被拒绝，err=%v", err)
	}
	rt.stop()
	if !rt.stopped {
		t.Fatal("管理器退出超时")
	}
}

func TestDesktopSessionDisconnectAllWhenAllFeaturesOffAtStartupMock(t *testing.T) {
	m := setupMockRoot(t)
	cfg := config.Default()
	cfg.MicEnabled = false
	cfg.ClipboardSync = false
	rt := startTestDesktopRuntime(t, m, cfg, 1, 1)

	waitDesktopState(t, rt.mgr, 3*time.Second, "两项功能关闭时 idle", func(st uibridge.SessionState) bool {
		return st.State == "idle" && strings.Contains(st.Message, "所有功能均已关闭")
	})
	if err := rt.mgr.RequestDisconnect(); err != nil {
		t.Fatalf("两项功能关闭启动时“断开所有”应被接受：%v", err)
	}
	waitDesktopState(t, rt.mgr, 3*time.Second, "断开所有后 disconnected", func(st uibridge.SessionState) bool {
		return st.State == "disconnected"
	})
	time.Sleep(200 * time.Millisecond)
	// 未初始化专用 ADB server 时不应为了空断开临时拉起 adb（否则会留下无人纳管的 server）。
	if calls := strings.TrimSpace(m.read("adb-calls.log")); calls != "" {
		t.Fatalf("两项功能关闭启动时不应调用 adb：\n%s", calls)
	}
	if pid := m.serverPID(); pid != 0 {
		t.Fatalf("两项功能关闭启动时不应拉起专用 ADB server，pid=%d", pid)
	}
	rt.stop()
	if !rt.stopped {
		t.Fatal("管理器退出超时")
	}
}

func TestDesktopSessionHotFeaturesRejectAndManualDisconnectSuppressionMock(t *testing.T) {
	m := setupMockRoot(t)
	cfg := config.Default()
	cfg.ClipboardSync = false
	cfg.LastWirelessAddress = "192.168.50.2:40001"
	cfg.PairedDevices = []config.PairedDevice{{
		ID: "SN-A", Name: "手机A", Model: "MockPhone 2206123SC", Address: "192.168.50.2:40001",
	}}
	m.write(t, "devices.txt", "192.168.50.2:40001 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "192.168.50.2:40001=SN-A\n")
	m.write(t, "scrcpy-modes.txt", "sleep\nsleep\n")
	rt := startTestDesktopRuntime(t, m, cfg, 1, 1)

	waitDesktopState(t, rt.mgr, 5*time.Second, "自动连接 A 运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-A"
	})
	pid := waitMockScrcpyRunning(t, m, 1)

	// -NoClipboard 本次启动固定禁用剪贴板：热开启必须拒绝且不影响当前采音。
	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: true, ClipboardSync: true}); err == nil || !strings.Contains(err.Error(), "NoClipboard") {
		t.Fatalf("NoClipboard 下热开启剪贴板应被拒绝，err=%v", err)
	}
	if st := rt.mgr.Session(); st.State != "running" || !st.MicEnabled || st.ClipboardSync {
		t.Fatalf("拒绝热更新后不应改变运行状态：%+v", st)
	}
	time.Sleep(300 * time.Millisecond)
	if !win.IsProcessAlive(pid) || scrcpyCallCount(m) != 1 {
		t.Fatalf("拒绝热更新不应重启 scrcpy：\n%s", m.read("scrcpy-calls.log"))
	}

	if err := rt.mgr.RequestDisconnect(); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 3*time.Second, "手动断开", func(st uibridge.SessionState) bool { return st.State == "disconnected" })
	m.waitFor(t, 5*time.Second, func() bool { return pid == 0 || !win.IsProcessAlive(pid) }, "断开后 scrcpy 退出")
	m.waitFor(t, 5*time.Second, func() bool {
		logs := m.read("adb-calls.log")
		return strings.Contains(logs, "\ndisconnect\n") || strings.HasPrefix(logs, "disconnect\n")
	}, "手动断开执行 adb disconnect")

	// 手动“断开所有”后热切换功能：保持 disconnected，不自动连接。
	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: false, ClipboardSync: false}); err != nil {
		t.Fatal(err)
	}
	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: true, ClipboardSync: false}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	st := rt.mgr.Session()
	if st.State != "disconnected" || !st.MicEnabled || st.ClipboardSync {
		t.Fatalf("手动断开后热更新功能不应自动连接：%+v", st)
	}
	if scrcpyCallCount(m) != 1 {
		t.Fatalf("手动断开后不应因功能开关启动 scrcpy：\n%s", m.read("scrcpy-calls.log"))
	}

	// 用户手动点击连接该设备后恢复运行，并清除手动断开抑制。
	if err := rt.mgr.RequestConnect(uibridge.ConnectRequest{
		DeviceID: "SN-A", DeviceName: "手机A", Connection: "wireless", Address: "192.168.50.2:40001",
	}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 5*time.Second, "手动连接恢复运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-A"
	})
	waitMockScrcpyRunning(t, m, 2)
	rt.stop()
	if !rt.stopped {
		t.Fatal("管理器退出超时")
	}
}

func TestDesktopSessionHotClipboardToggleKeepsScrcpyMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "clipboard-live.txt", "1\n")
	serverPath := filepath.Join(m.root, "scrcpy", "scrcpy-server")
	if err := os.WriteFile(serverPath, []byte("mock-scrcpy-server"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.MicEnabled = true
	cfg.ClipboardSync = false
	cfg.LastWirelessAddress = "192.168.50.2:40001"
	cfg.PairedDevices = []config.PairedDevice{{
		ID: "SN-A", Name: "手机A", Model: "MockPhone 2206123SC", Address: "192.168.50.2:40001",
	}}
	m.write(t, "devices.txt", "192.168.50.2:40001 device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "192.168.50.2:40001=SN-A\n")
	m.write(t, "scrcpy-modes.txt", "sleep\n")
	rt := startTestDesktopRuntimeWithOptions(t, m, cfg, 1, 1, func(o *cli.Options) {
		o.NoClipboard = false
	})

	waitDesktopState(t, rt.mgr, 5*time.Second, "仅麦克风运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.DeviceID == "SN-A" && st.MicEnabled && !st.ClipboardSync
	})
	pid := waitMockScrcpyRunning(t, m, 1)

	scrcpySessionCalls := func() int {
		n := 0
		for _, line := range strings.Split(strings.TrimSpace(m.read("scrcpy-calls.log")), "\n") {
			if strings.TrimSpace(line) == "" || strings.Contains(line, "--version") {
				continue
			}
			n++
		}
		return n
	}
	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: true, ClipboardSync: true}); err != nil {
		t.Fatal(err)
	}
	st := waitDesktopState(t, rt.mgr, 2*time.Second, "热开启剪贴板", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && st.ClipboardSync
	})
	if st.DeviceID != "SN-A" {
		t.Fatalf("热开启剪贴板后设备变化：%+v", st)
	}
	time.Sleep(400 * time.Millisecond)
	if !win.IsProcessAlive(pid) || scrcpySessionCalls() != 1 {
		t.Fatalf("仅切换剪贴板不应重启 scrcpy（pid=%d）：\n%s", pid, m.read("scrcpy-calls.log"))
	}

	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: true, ClipboardSync: false}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 2*time.Second, "热关闭剪贴板", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && !st.ClipboardSync
	})
	time.Sleep(300 * time.Millisecond)
	if !win.IsProcessAlive(pid) || scrcpySessionCalls() != 1 {
		t.Fatalf("热关闭剪贴板不应重启 scrcpy（pid=%d）：\n%s", pid, m.read("scrcpy-calls.log"))
	}
	rt.stop()
	if !rt.stopped {
		t.Fatal("管理器退出超时")
	}
}

func TestDesktopSessionHotMicToggleKeepsClipboardMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "clipboard-live.txt", "1\n")
	if err := os.WriteFile(filepath.Join(m.root, "scrcpy", "scrcpy-server"), []byte("mock-scrcpy-server"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.MicEnabled = true
	cfg.ClipboardSync = true
	m.write(t, "devices.txt", "USB-A device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "USB-A=SN-USB\n")
	m.write(t, "scrcpy-modes.txt", "sleep\nsleep\n")
	rt := startTestDesktopRuntimeWithOptions(t, m, cfg, 1, 1, func(o *cli.Options) {
		o.NoClipboard = false
	})

	waitDesktopState(t, rt.mgr, 5*time.Second, "麦克风+剪贴板运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && st.ClipboardSync
	})
	scrcpyPID := waitMockScrcpyRunning(t, m, 1)
	m.waitFor(t, 5*time.Second, func() bool {
		pid := mockClipboardPID(m)
		return clipboardLaunchCount(m) == 1 && pid > 0 && win.IsProcessAlive(pid)
	}, "剪贴板实例启动")
	clipboardPID := mockClipboardPID(m)

	// 麦克风关闭：剪贴板进程保持原实例，不重启，会话继续运行。
	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: false, ClipboardSync: true}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 2*time.Second, "热关闭麦克风后仅剪贴板运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && !st.MicEnabled && st.ClipboardSync
	})
	m.waitFor(t, 5*time.Second, func() bool { return !win.IsProcessAlive(scrcpyPID) }, "旧 scrcpy 退出")
	time.Sleep(300 * time.Millisecond)
	if !win.IsProcessAlive(clipboardPID) || clipboardLaunchCount(m) != 1 {
		t.Fatalf("关闭麦克风不应重启剪贴板：pid=%d alive=%v launches=%d", clipboardPID, win.IsProcessAlive(clipboardPID), clipboardLaunchCount(m))
	}

	// 再开启麦克风：剪贴板仍保持原实例，只启动新的 scrcpy。
	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: true, ClipboardSync: true}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 5*time.Second, "重新开启麦克风", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && st.ClipboardSync
	})
	waitMockScrcpyRunning(t, m, 2)
	time.Sleep(300 * time.Millisecond)
	if !win.IsProcessAlive(clipboardPID) || clipboardLaunchCount(m) != 1 {
		t.Fatalf("开启麦克风不应重启剪贴板：pid=%d alive=%v launches=%d", clipboardPID, win.IsProcessAlive(clipboardPID), clipboardLaunchCount(m))
	}
}

func TestDesktopSessionClipOnlyHotMicToggleMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "clipboard-live.txt", "1\n")
	if err := os.WriteFile(filepath.Join(m.root, "scrcpy", "scrcpy-server"), []byte("mock-scrcpy-server"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.MicEnabled = false
	cfg.ClipboardSync = true
	m.write(t, "devices.txt", "USB-A device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "USB-A=SN-USB\n")
	m.write(t, "scrcpy-modes.txt", "sleep\n")
	rt := startTestDesktopRuntimeWithOptions(t, m, cfg, 1, 1, func(o *cli.Options) {
		o.NoClipboard = false
	})

	waitDesktopState(t, rt.mgr, 5*time.Second, "仅剪贴板运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && !st.MicEnabled && st.ClipboardSync
	})
	m.waitFor(t, 5*time.Second, func() bool {
		pid := mockClipboardPID(m)
		return clipboardLaunchCount(m) == 1 && pid > 0 && win.IsProcessAlive(pid)
	}, "仅剪贴板实例启动")
	clipboardPID := mockClipboardPID(m)
	if mockScrcpySessionCount(m) != 0 {
		t.Fatalf("仅剪贴板模式不应启动 scrcpy：%s", m.read("scrcpy-calls.log"))
	}

	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: true, ClipboardSync: true}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 5*time.Second, "热开启麦克风", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && st.ClipboardSync
	})
	waitMockScrcpyRunning(t, m, 1)
	time.Sleep(300 * time.Millisecond)
	if !win.IsProcessAlive(clipboardPID) || clipboardLaunchCount(m) != 1 {
		t.Fatalf("热开启麦克风不应重启剪贴板：pid=%d alive=%v launches=%d", clipboardPID, win.IsProcessAlive(clipboardPID), clipboardLaunchCount(m))
	}
}

func TestDesktopSessionRestartsAdbServerOnStaleMdnsMock(t *testing.T) {
	m := setupMockRoot(t)
	oldAddr := "192.168.50.2:40000"
	newAddr := "192.168.50.2:40001"
	cfg := config.Default()
	cfg.MicEnabled = true
	cfg.ClipboardSync = false
	m.write(t, "devices.txt", oldAddr+" device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "mdns.txt", "adb-mock-old._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+oldAddr)
	m.write(t, "connect-fail-addrs.txt", oldAddr+"\n")
	m.write(t, "mdns-after-restart.txt", "adb-mock-new._adb-tls-connect._tcp\t_adb-tls-connect._tcp\t"+newAddr)
	m.write(t, "clear-wireless-on-server-restart.txt", "1\n")
	m.write(t, "scrcpy-modes.txt", "sleep\nsleep\n")
	rt := startTestDesktopRuntime(t, m, cfg, 2, 12)

	waitDesktopState(t, rt.mgr, 5*time.Second, "初始连接", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.Serial == oldAddr && st.MicEnabled
	})
	waitMockScrcpyRunning(t, m, 1)

	m.write(t, "scrcpy-trigger-exit2.txt", "1\n")
	waitDesktopState(t, rt.mgr, 4*time.Second, "进入等待重连", func(st uibridge.SessionState) bool {
		return st.State == "reconnecting"
	})
	waitDesktopState(t, rt.mgr, 12*time.Second, "重启 ADB server 后恢复新端口", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.Serial == newAddr && st.MicEnabled
	})
	if restarts := mockServerRestartTimes(t, m); len(restarts) != 1 {
		t.Fatalf("desktop reconnect should restart adb server once, got %v", restarts)
	}
	waitMockScrcpyRunning(t, m, 2)

	rt.stop()
	if serverPID := m.serverPID(); serverPID == 0 || win.IsProcessAlive(serverPID) {
		t.Errorf("desktop session shutdown should terminate restarted adb server, pid=%d", serverPID)
	}
}

func TestDesktopSessionHotClipboardOffDoesNotBlockReconnectMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "clipboard-live.txt", "1\n")
	if err := os.WriteFile(filepath.Join(m.root, "scrcpy", "scrcpy-server"), []byte("mock-scrcpy-server"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.MicEnabled = true
	cfg.ClipboardSync = false
	m.write(t, "devices.txt", "USB-A device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "USB-A=SN-USB\n")
	m.write(t, "scrcpy-modes.txt", "sleep\nsleep\n")
	rt := startTestDesktopRuntimeWithOptions(t, m, cfg, 1, 1, func(o *cli.Options) {
		o.NoClipboard = false
	})

	waitDesktopState(t, rt.mgr, 5*time.Second, "麦克风运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && !st.ClipboardSync
	})
	waitMockScrcpyRunning(t, m, 1)

	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: true, ClipboardSync: true}); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 3*time.Second, "热开启剪贴板", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && st.ClipboardSync
	})
	m.waitFor(t, 5*time.Second, func() bool {
		pid := mockClipboardPID(m)
		return clipboardLaunchCount(m) == 1 && pid > 0 && win.IsProcessAlive(pid)
	}, "剪贴板实例启动")

	// 让旧剪贴板清理故意变慢，验证热关闭请求本身不等待清理。
	m.write(t, "clipboard-cleanup-delay-ms.txt", "3000\n")
	start := time.Now()
	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: true, ClipboardSync: false}); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 800*time.Millisecond {
		t.Fatalf("热关闭剪贴板不应阻塞等待清理，耗时 %s", elapsed)
	}

	// 清理尚未结束时模拟 scrcpy 断开，重连应立即进入等待并按最新开关恢复。
	m.write(t, "scrcpy-trigger-exit2.txt", "1\n")
	waitDesktopState(t, rt.mgr, 3*time.Second, "进入等待重连", func(st uibridge.SessionState) bool {
		return st.State == "reconnecting"
	})
	// USB 模拟重插，设备列表恢复后应快速重连并只重启麦克风。
	m.write(t, "devices.txt", "USB-A device product:mock model:MockPhone device:mock transport_id:1\n")
	waitDesktopState(t, rt.mgr, 5*time.Second, "重连后仅麦克风恢复", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && !st.ClipboardSync && st.Serial == "USB-A"
	})
	waitMockScrcpyRunning(t, m, 2)
	time.Sleep(300 * time.Millisecond)
	if clipboardLaunchCount(m) != 1 {
		t.Fatalf("热关闭后重连不应再次启动剪贴板：%s", m.read("clipboard-calls.log"))
	}
}

func TestDesktopSessionClipboardDeviceLostTriggersSingleReconnectMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "clipboard-live.txt", "1\n")
	if err := os.WriteFile(filepath.Join(m.root, "scrcpy", "scrcpy-server"), []byte("mock-scrcpy-server"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.MicEnabled = true
	cfg.ClipboardSync = true
	m.write(t, "devices.txt", "USB-A device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "USB-A=SN-USB\n")
	m.write(t, "scrcpy-modes.txt", "sleep\nsleep\n")
	rt := startTestDesktopRuntimeWithOptions(t, m, cfg, 1, 1, func(o *cli.Options) {
		o.NoClipboard = false
	})

	waitDesktopState(t, rt.mgr, 5*time.Second, "麦克风+剪贴板运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && st.ClipboardSync
	})
	waitMockScrcpyRunning(t, m, 1)
	m.waitFor(t, 5*time.Second, func() bool {
		pid := mockClipboardPID(m)
		return clipboardLaunchCount(m) == 1 && pid > 0 && win.IsProcessAlive(pid)
	}, "剪贴板实例启动")
	oldClipPID := mockClipboardPID(m)

	// 模拟剪贴板服务端意外退出：应只触发一次统一重连，麦克风与剪贴板一起在新设备代次恢复。
	m.write(t, "clipboard-exit.txt", "1\n")
	waitDesktopState(t, rt.mgr, 5*time.Second, "剪贴板断开后重连恢复", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && st.ClipboardSync
	})
	waitMockScrcpyRunning(t, m, 2)
	m.waitFor(t, 5*time.Second, func() bool {
		pid := mockClipboardPID(m)
		return clipboardLaunchCount(m) >= 2 && pid > 0 && pid != oldClipPID && win.IsProcessAlive(pid)
	}, "剪贴板在新代次重启")
	time.Sleep(1200 * time.Millisecond)
	if mockScrcpySessionCount(m) != 2 || clipboardLaunchCount(m) != 2 {
		t.Fatalf("一次设备断开只应触发一次重连：scrcpy=%d clipboard=%d\nscrcpy:\n%s\nclipboard:\n%s",
			mockScrcpySessionCount(m), clipboardLaunchCount(m), m.read("scrcpy-calls.log"), m.read("clipboard-calls.log"))
	}
}

func TestDesktopSessionToggleDuringReconnectMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "clipboard-live.txt", "1\n")
	if err := os.WriteFile(filepath.Join(m.root, "scrcpy", "scrcpy-server"), []byte("mock-scrcpy-server"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.MicEnabled = true
	cfg.ClipboardSync = false
	m.write(t, "devices.txt", "USB-A device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "USB-A=SN-USB\n")
	m.write(t, "scrcpy-modes.txt", "sleep\nsleep\n")
	rt := startTestDesktopRuntimeWithOptions(t, m, cfg, 1, 1, func(o *cli.Options) {
		o.NoClipboard = false
	})

	waitDesktopState(t, rt.mgr, 5*time.Second, "麦克风运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && !st.ClipboardSync
	})
	waitMockScrcpyRunning(t, m, 1)

	m.write(t, "scrcpy-trigger-exit2.txt", "1\n")
	waitDesktopState(t, rt.mgr, 3*time.Second, "进入等待重连", func(st uibridge.SessionState) bool {
		return st.State == "reconnecting"
	})
	// 重连等待期间只更新期望开关，不立即启动功能；设备恢复后按最新期望启动。
	if err := rt.mgr.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: true, ClipboardSync: true}); err != nil {
		t.Fatal(err)
	}
	if clipboardLaunchCount(m) != 0 {
		t.Fatalf("等待重连期间不应启动剪贴板：%s", m.read("clipboard-calls.log"))
	}
	m.write(t, "devices.txt", "USB-A device product:mock model:MockPhone device:mock transport_id:1\n")
	waitDesktopState(t, rt.mgr, 5*time.Second, "重连后按最新开关启动", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && st.ClipboardSync && st.Serial == "USB-A"
	})
	waitMockScrcpyRunning(t, m, 2)
	m.waitFor(t, 5*time.Second, func() bool {
		pid := mockClipboardPID(m)
		return clipboardLaunchCount(m) == 1 && pid > 0 && win.IsProcessAlive(pid)
	}, "重连后启动剪贴板")
}

func TestDesktopSessionManualDisconnectWaitsCleanupBoundedMock(t *testing.T) {
	m := setupMockRoot(t)
	m.write(t, "clipboard-live.txt", "1\n")
	if err := os.WriteFile(filepath.Join(m.root, "scrcpy", "scrcpy-server"), []byte("mock-scrcpy-server"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.MicEnabled = true
	cfg.ClipboardSync = true
	m.write(t, "devices.txt", "USB-A device product:mock model:MockPhone device:mock transport_id:1\n")
	m.write(t, "serialno-map.txt", "USB-A=SN-USB\n")
	m.write(t, "scrcpy-modes.txt", "sleep\n")
	rt := startTestDesktopRuntimeWithOptions(t, m, cfg, 1, 1, func(o *cli.Options) {
		o.NoClipboard = false
	})

	waitDesktopState(t, rt.mgr, 5*time.Second, "麦克风+剪贴板运行", func(st uibridge.SessionState) bool {
		return st.State == "running" && st.MicEnabled && st.ClipboardSync
	})
	scrcpyPID := waitMockScrcpyRunning(t, m, 1)
	m.waitFor(t, 5*time.Second, func() bool {
		pid := mockClipboardPID(m)
		return clipboardLaunchCount(m) == 1 && pid > 0 && win.IsProcessAlive(pid)
	}, "剪贴板实例启动")
	clipPID := mockClipboardPID(m)

	// 清理故意超过单次超时，验证手动断开会等待清理但有上限，再执行 adb disconnect。
	m.write(t, "clipboard-cleanup-delay-ms.txt", "8000\n")
	start := time.Now()
	if err := rt.mgr.RequestDisconnect(); err != nil {
		t.Fatal(err)
	}
	waitDesktopState(t, rt.mgr, 8*time.Second, "手动断开完成", func(st uibridge.SessionState) bool {
		return st.State == "disconnected"
	})
	m.waitFor(t, 8*time.Second, func() bool {
		logs := m.read("adb-calls.log")
		return strings.Contains(logs, "\ndisconnect\n") || strings.HasPrefix(logs, "disconnect\n")
	}, "清理后执行 adb disconnect")
	if elapsed := time.Since(start); elapsed > 7500*time.Millisecond {
		t.Fatalf("手动断开等待清理应有上限，实际耗时 %s", elapsed)
	}
	m.waitFor(t, 3*time.Second, func() bool {
		return !win.IsProcessAlive(scrcpyPID) && !win.IsProcessAlive(clipPID)
	}, "断开后旧实例退出")
}
