package settings

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/windows"

	"borrowmic/internal/adb"
	"borrowmic/internal/config"
	"borrowmic/internal/uibridge"
)

func newTestService(t *testing.T) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	svc := New(Options{
		Root:       dir,
		AdbPath:    filepath.Join(dir, "scrcpy", "adb.exe"),
		ConfigPath: cfgPath,
		LockPath:   filepath.Join(dir, "bin", "session.lock"),
		Version:    "test",
	})
	t.Cleanup(svc.Shutdown)
	return svc, cfgPath
}

func TestGetStateDefaultsWithoutAdb(t *testing.T) {
	svc, _ := newTestService(t)
	st, err := svc.GetState()
	if err != nil {
		t.Fatal(err)
	}
	if st.Version != "test" {
		t.Fatalf("version=%q", st.Version)
	}
	if !st.MicEnabled || !st.ClipboardSync {
		t.Fatalf("默认功能开关应为麦克风和剪贴板开启：mic=%v clip=%v", st.MicEnabled, st.ClipboardSync)
	}
	if st.AdbReady {
		t.Fatal("缺少 adb 时 AdbReady 应为 false")
	}
	if st.Devices == nil || len(st.Devices) != 0 {
		t.Fatalf("devices=%#v", st.Devices)
	}
	if st.Pair.State != "idle" {
		t.Fatalf("pair=%q", st.Pair.State)
	}
}

func TestGetSavedStateReturnsLocalArchiveWithoutAdbAndMigratesLegacy(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	adbPath := filepath.Join(dir, "scrcpy", "adb.exe")
	if err := os.MkdirAll(filepath.Dir(adbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adbPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	legacy := config.Default()
	legacy.LastWirelessAddress = "192.168.8.4:40001"
	legacy.LastSerial = "192.168.8.4:40001"
	legacy.LastMode = "Wireless"
	if err := config.Save(cfgPath, legacy); err != nil {
		t.Fatal(err)
	}

	svc := New(Options{
		Root:       dir,
		AdbPath:    adbPath,
		ConfigPath: cfgPath,
		LockPath:   filepath.Join(dir, "bin", "session.lock"),
		Version:    "test",
	})
	t.Cleanup(svc.Shutdown)
	deviceCalls := 0
	svc.getDevices = func(string) []adb.Device {
		deviceCalls++
		return []adb.Device{{Serial: "192.168.8.4:40001", State: "device", Wireless: true}}
	}
	svc.getDeviceInfo = func(_ string, d adb.Device) adb.DeviceInfo {
		deviceCalls++
		return adb.DeviceInfo{SerialNo: "SN-X", Model: "OnlinePhone", SDK: 35, Wireless: true}
	}

	st, err := svc.GetSavedState()
	if err != nil {
		t.Fatal(err)
	}
	if deviceCalls != 0 {
		t.Fatalf("GetSavedState 不应查询在线设备，调用次数=%d", deviceCalls)
	}
	if len(st.Devices) != 1 {
		t.Fatalf("旧版无线记录应即时显示：%+v", st.Devices)
	}
	d := st.Devices[0]
	if d.Connection != "wireless" || d.Online || !d.Deletable || !d.Default ||
		d.ID != "192.168.8.4:40001" || d.Address != "192.168.8.4:40001" || d.Name != "192.168.8.4:40001" {
		t.Fatalf("旧版迁移后的首屏设备异常：%+v", d)
	}
	saved := config.Load(cfgPath, nil)
	if len(saved.PairedDevices) != 1 || saved.PairedDevices[0].ID != "192.168.8.4:40001" || saved.PairedDevices[0].Address != "192.168.8.4:40001" {
		t.Fatalf("旧版记录应写回 PairedDevices 存档：%+v", saved.PairedDevices)
	}

	// 再次调用不应重复追加。
	if _, err := svc.GetSavedState(); err != nil {
		t.Fatal(err)
	}
	if saved = config.Load(cfgPath, nil); len(saved.PairedDevices) != 1 {
		t.Fatalf("重复调用不应重复迁移：%+v", saved.PairedDevices)
	}
}

func TestSetFeaturesPreservesUnrelatedFields(t *testing.T) {
	svc, cfgPath := newTestService(t)
	want := &config.Config{
		LastWirelessAddress: "192.168.8.4:40001",
		VirtualPair:         "Steam",
		ProbePassed:         true,
		LastSerial:          "SN1",
		LastMode:            "Wireless",
		ClipboardSync:       true,
		MicEnabled:          true,
		PairedDevices: []config.PairedDevice{{
			ID: "SN1", Name: "手机A", Address: "192.168.8.4:40001",
		}},
	}
	if err := config.Save(cfgPath, want); err != nil {
		t.Fatal(err)
	}

	if err := svc.SetFeatures(false, false); err != nil {
		t.Fatal(err)
	}
	got := config.Load(cfgPath, nil)
	if got.MicEnabled || got.ClipboardSync {
		t.Fatalf("功能开关未保存：mic=%v clip=%v", got.MicEnabled, got.ClipboardSync)
	}
	if got.LastWirelessAddress != want.LastWirelessAddress || got.VirtualPair != want.VirtualPair ||
		!got.ProbePassed || got.LastSerial != want.LastSerial || got.LastMode != want.LastMode ||
		len(got.PairedDevices) != 1 || got.PairedDevices[0].Name != "手机A" {
		t.Fatalf("其他字段被覆盖：%+v", got)
	}

	if err := svc.SetFeatures(true, true); err != nil {
		t.Fatal(err)
	}
	got = config.Load(cfgPath, nil)
	if !got.MicEnabled || !got.ClipboardSync {
		t.Fatal("功能开关应恢复为开启")
	}
}

func TestDeviceListDefaultDeleteAndSetDefault(t *testing.T) {
	svc, cfgPath := newTestService(t)
	cfg := config.Default()
	cfg.LastWirelessAddress = "192.168.8.5:40002"
	cfg.LastSerial = "192.168.8.5:40002"
	cfg.LastMode = "Wireless"
	cfg.PairedDevices = []config.PairedDevice{
		{ID: "SN-A", Name: "手机A", Model: "Xiaomi 15", Release: "15", SDK: 35, Address: "192.168.8.4:40001"},
		{ID: "SN-B", Name: "", Model: "Redmi K80", Address: "192.168.8.5:40002"},
		{ID: "SN-C", Name: "", Model: "", Address: "192.168.8.6:40003"},
	}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	st, err := svc.GetState()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Devices) != 3 {
		t.Fatalf("devices=%d", len(st.Devices))
	}
	names := map[string]string{}
	defaults := map[string]bool{}
	for _, d := range st.Devices {
		if d.Connection != "wireless" || !d.Deletable {
			t.Fatalf("无线设备应可删除：%+v", d)
		}
		names[d.ID] = d.Name
		defaults[d.ID] = d.Default
	}
	if names["SN-B"] != "Redmi K80" || names["SN-C"] != "192.168.8.6:40003" {
		t.Fatalf("名称回退不对：%+v", names)
	}
	if !defaults["SN-B"] || defaults["SN-A"] || defaults["SN-C"] {
		t.Fatalf("默认标记不对：%+v", defaults)
	}

	if err := svc.SetDefaultDevice("SN-A"); err != nil {
		t.Fatal(err)
	}
	saved := config.Load(cfgPath, nil)
	if saved.LastWirelessAddress != "192.168.8.4:40001" || saved.LastSerial != "192.168.8.4:40001" || saved.LastMode != "Wireless" {
		t.Fatalf("设为默认写入不对：%+v", saved)
	}
	if err := svc.SetDefaultDevice("不存在"); err == nil {
		t.Fatal("不存在的设备应报错")
	}

	if err := svc.DeleteDevice("SN-A"); err != nil {
		t.Fatal(err)
	}
	saved = config.Load(cfgPath, nil)
	if len(saved.PairedDevices) != 2 {
		t.Fatalf("删除后数量=%d", len(saved.PairedDevices))
	}
	if saved.LastWirelessAddress != "" || saved.LastSerial != "" {
		t.Fatalf("删除默认设备后应清空默认地址：%+v", saved)
	}
	if saved.LastMode != "Wireless" || len(saved.PairedDevices) != 2 {
		t.Fatalf("无关字段不应被改动：%+v", saved)
	}
	if err := svc.DeleteDevice("SN-A"); err == nil {
		t.Fatal("重复删除应报错")
	}
	if err := svc.DeleteDevice(""); err == nil {
		t.Fatal("空 ID 应报错")
	}
}

func TestStartPairValidation(t *testing.T) {
	svc, _ := newTestService(t)
	if err := svc.StartPair("192.168.8.4 37000", "123456"); err == nil || !strings.Contains(err.Error(), "缺少") {
		t.Fatalf("缺少 adb 应报错，实际 %v", err)
	}

	adbPath := filepath.Join(t.TempDir(), "adb.exe")
	if err := os.WriteFile(adbPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc.opts.AdbPath = adbPath
	if err := svc.StartPair("不是地址", "123456"); err == nil {
		t.Fatal("非法地址应报错")
	}
	if err := svc.StartPair("192.168.8.4 37000", "12345"); err == nil {
		t.Fatal("短配对码应报错")
	}
	if err := svc.StartPair("192.168.8.4 37000", "12ab56"); err == nil {
		t.Fatal("非数字配对码应报错")
	}
	if err := svc.ConnectDevice(""); err == nil {
		t.Fatal("空连接地址应报错")
	}
	if err := svc.ConnectDevice("bad"); err == nil {
		t.Fatal("非法连接地址应报错")
	}
}

func TestShutdownIdempotentWithoutAdb(t *testing.T) {
	svc, _ := newTestService(t)
	svc.Shutdown()
	svc.Shutdown()
}

func TestSetStartInTrayPreservesOtherFields(t *testing.T) {
	svc, cfgPath := newTestService(t)
	if err := svc.SetFeatures(true, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetStartInTray(true); err != nil {
		t.Fatal(err)
	}
	got := config.Load(cfgPath, nil)
	if !got.StartInTray || !got.MicEnabled || got.ClipboardSync {
		t.Fatalf("启动方式保存异常：%+v", got)
	}
	st, err := svc.GetState()
	if err != nil {
		t.Fatal(err)
	}
	if !st.StartInTray || st.BackendAlive {
		t.Fatalf("state.startInTray=%v backendAlive=%v", st.StartInTray, st.BackendAlive)
	}
}

func TestGetLogsWithoutBridge(t *testing.T) {
	svc, _ := newTestService(t)
	res, err := svc.GetLogs(0)
	if err != nil {
		t.Fatal(err)
	}
	if res.BackendRunning || len(res.Entries) != 0 || res.Message == "" {
		t.Fatalf("res=%+v", res)
	}
}

func TestGetStateShowsSavedWirelessAndLiveUSBOnly(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	adbPath := filepath.Join(dir, "scrcpy", "adb.exe")
	if err := os.MkdirAll(filepath.Dir(adbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adbPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	bridgePath := filepath.Join(dir, "bin", "ui-bridge.json")
	ctrl := &testUIControl{session: uibridge.SessionState{State: "idle"}}
	br, err := uibridge.StartWithControl(bridgePath, uibridge.NewHub(20), "test", os.Getpid(), ctrl)
	if err != nil {
		t.Fatal(err)
	}
	defer br.Close()

	cfg := config.Default()
	cfg.LastWirelessAddress = "192.168.8.4:40001"
	cfg.PairedDevices = []config.PairedDevice{
		{ID: "SN-A", Name: "手机A", Model: "Xiaomi 15", Release: "15", SDK: 35, Address: "192.168.8.4:40001"},
		{ID: "SN-B", Name: "手机B", Model: "Redmi K80", Release: "15", SDK: 35, Address: "192.168.8.5:40002"},
		{ID: "SN-C", Name: "", Model: "", Address: "192.168.8.6:40003"},
	}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	svc := New(Options{
		Root:       dir,
		AdbPath:    adbPath,
		ConfigPath: cfgPath,
		BridgePath: bridgePath,
		Version:    "test",
	})
	t.Cleanup(svc.Shutdown)

	infoCalls := map[string]int{}
	online := []adb.Device{
		{Serial: "192.168.8.50:41000", State: "device", Wireless: true}, // 存档 B 的新地址：ADB 在线也不据此标在线
		{Serial: "192.168.8.99:42000", State: "device", Wireless: true}, // 在线但未存档：不应出现在列表中
		{Serial: "USB-SERIAL-A", State: "device", Wireless: false},      // USB 与存档 A 同硬件序列号，也只按 USB 展示
	}
	infos := map[string]adb.DeviceInfo{
		"192.168.8.50:41000": {Serial: "192.168.8.50:41000", SerialNo: "SN-B", Model: "Redmi K80", Release: "15", SDK: 35, Wireless: true},
		"192.168.8.99:42000": {Serial: "192.168.8.99:42000", SerialNo: "SN-X", Model: "Other", Release: "14", SDK: 34, Wireless: true},
		"USB-SERIAL-A":       {Serial: "USB-SERIAL-A", SerialNo: "SN-A", Model: "Xiaomi 15", Release: "15", SDK: 35},
	}
	svc.getDevices = func(string) []adb.Device { return append([]adb.Device(nil), online...) }
	svc.getDeviceInfo = func(_ string, d adb.Device) adb.DeviceInfo {
		infoCalls[d.Serial]++
		return infos[d.Serial]
	}

	st, err := svc.GetState()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Devices) != 4 {
		t.Fatalf("应只有 3 台存档无线 + 1 台在线 USB，实际 %d：%+v", len(st.Devices), st.Devices)
	}
	byID := map[string]SavedDevice{}
	var usb []SavedDevice
	for _, d := range st.Devices {
		if d.Connection == "usb" {
			usb = append(usb, d)
			continue
		}
		byID[d.ID] = d
	}
	if len(usb) != 1 || usb[0].Address != "USB-SERIAL-A" || !usb[0].Online || usb[0].Deletable {
		t.Fatalf("USB 条目异常：%+v", usb)
	}
	if d := byID["SN-A"]; d.Online || !d.Deletable || !d.Default {
		t.Fatalf("存档 A 不应因 USB 插入而标成无线在线：%+v", d)
	}
	if d := byID["SN-B"]; d.Online || d.Active || !d.Deletable || d.Default {
		t.Fatalf("未作为当前会话连接的存档 B 应保持离线：%+v", d)
	}
	if d := byID["SN-C"]; d.Online || d.Name != "192.168.8.6:40003" {
		t.Fatalf("存档 C 异常：%+v", d)
	}
	for _, d := range st.Devices {
		if d.ID == "SN-X" {
			t.Fatalf("在线未存档无线设备不应混入列表：%+v", d)
		}
	}
	if infoCalls["192.168.8.50:41000"] != 0 || infoCalls["192.168.8.99:42000"] != 0 || infoCalls["USB-SERIAL-A"] != 1 {
		t.Fatalf("无线设备不应执行 getprop，仅 USB 读取信息：%+v", infoCalls)
	}

	// 第二次查询命中 USB getprop 缓存，不再重复启动 adb shell。
	if _, err := svc.GetState(); err != nil {
		t.Fatal(err)
	}
	if infoCalls["USB-SERIAL-A"] != 1 {
		t.Fatalf("USB getprop 未缓存：%+v", infoCalls)
	}

	// 当前后台会话连接的无线手机才标记为在线并 Active，仍然不执行无线 getprop。
	ctrl.setSession(uibridge.SessionState{
		State: "running", DeviceID: "SN-B", DeviceName: "手机B", Connection: "wireless",
		Serial: "192.168.8.50:41000", Address: "192.168.8.50:41000",
	})
	st, err = svc.GetState()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range st.Devices {
		if d.ID == "SN-B" {
			if !d.Online || !d.Active {
				t.Fatalf("当前会话连接的存档 B 应在线且使用中：%+v", d)
			}
		} else if d.Connection == "wireless" && (d.Online || d.Active) {
			t.Fatalf("其他存档无线应保持离线：%+v", d)
		}
	}
	if infoCalls["192.168.8.50:41000"] != 0 {
		t.Fatalf("会话在线判断不应触发无线 getprop：%+v", infoCalls)
	}

	ctrl.setSession(uibridge.SessionState{State: "disconnected"})
	st, err = svc.GetState()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range st.Devices {
		if d.ID == "SN-B" && (d.Online || d.Active) {
			t.Fatalf("断开后存档 B 应恢复离线：%+v", d)
		}
	}

	// 拔出 USB 后条目立即消失；重新插入时重新读取设备信息。
	online = []adb.Device{{Serial: "192.168.8.50:41000", State: "device", Wireless: true}}
	st, err = svc.GetState()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Devices) != 3 {
		t.Fatalf("拔掉 USB 后应只剩 3 台存档无线：%+v", st.Devices)
	}
	for _, d := range st.Devices {
		if d.Connection == "usb" {
			t.Fatalf("USB 拔出后不应保留：%+v", d)
		}
	}
	online = append(online, adb.Device{Serial: "USB-SERIAL-A", State: "device", Wireless: false})
	if _, err := svc.GetState(); err != nil {
		t.Fatal(err)
	}
	if infoCalls["USB-SERIAL-A"] != 2 {
		t.Fatalf("USB 重新插入后应重新读取信息：%+v", infoCalls)
	}
}

func TestGetLogsViaBridge(t *testing.T) {
	dir := t.TempDir()
	bridgePath := filepath.Join(dir, "bin", "ui-bridge.json")
	hub := uibridge.NewHub(20)
	br, err := uibridge.Start(bridgePath, hub, "test", os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	defer br.Close()
	hub.Add("ok", "第一行")
	svc := New(Options{
		Root:       dir,
		AdbPath:    filepath.Join(dir, "scrcpy", "adb.exe"),
		ConfigPath: filepath.Join(dir, "config.json"),
		LockPath:   filepath.Join(dir, "bin", "session.lock"),
		BridgePath: bridgePath,
		Version:    "test",
	})
	t.Cleanup(svc.Shutdown)
	st, err := svc.GetState()
	if err != nil {
		t.Fatal(err)
	}
	if !st.BackendAlive {
		t.Fatal("桥可用时 BackendAlive 应为 true")
	}
	res, err := svc.GetLogs(0)
	if err != nil {
		t.Fatal(err)
	}
	if !res.BackendRunning || len(res.Entries) != 1 || res.Entries[0].Text != "第一行" || res.Last != 1 || res.Instance == "" {
		t.Fatalf("res=%+v", res)
	}
	firstInstance := res.Instance
	hub.Add("warn", "第二行")
	res, err = svc.GetLogs(res.Last)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Kind != "warn" || res.Entries[0].Text != "第二行" || res.Last != 2 || res.Instance != firstInstance {
		t.Fatalf("增量 res=%+v", res)
	}

	// 后台重启后使用新的日志实例和从 1 开始的新序号，前端据此重置游标。
	br.Close()
	hub2 := uibridge.NewHub(20)
	hub2.Add("info", "新后台第一行")
	br2, err := uibridge.Start(bridgePath, hub2, "test", os.Getpid()+1)
	if err != nil {
		t.Fatal(err)
	}
	defer br2.Close()
	res, err = svc.GetLogs(2)
	if err != nil {
		t.Fatal(err)
	}
	if !res.BackendRunning || res.Instance == "" || res.Instance == firstInstance || res.Last != 1 {
		t.Fatalf("新实例结果异常：%+v", res)
	}
}

type testUIControl struct {
	mu          sync.Mutex
	session     uibridge.SessionState
	connectReqs []uibridge.ConnectRequest
	disconnects int
	featureReqs []uibridge.FeatureRequest
	featureErr  error
	transfer    uibridge.TransferState
	transfers   []uibridge.TransferRequest
	transferErr error
	cancelCount int
}

func (c *testUIControl) Session() uibridge.SessionState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

func (c *testUIControl) RequestConnect(req uibridge.ConnectRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.connectReqs = append(c.connectReqs, req)
	return nil
}

func (c *testUIControl) RequestDisconnect() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.disconnects++
	return nil
}

func (c *testUIControl) UpdateFeatures(req uibridge.FeatureRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.featureErr != nil {
		return c.featureErr
	}
	c.featureReqs = append(c.featureReqs, req)
	c.session.MicEnabled = req.MicEnabled
	c.session.ClipboardSync = req.ClipboardSync
	c.session.FileTransfer = req.FileTransfer
	return nil
}

func (c *testUIControl) TransferState() uibridge.TransferState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.transfer
}

func (c *testUIControl) StartTransfer(req uibridge.TransferRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.transferErr != nil {
		return c.transferErr
	}
	c.transfers = append(c.transfers, req)
	return nil
}

func (c *testUIControl) CancelTransfer() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancelCount++
	return nil
}

func (c *testUIControl) setSession(st uibridge.SessionState) {
	c.mu.Lock()
	c.session = st
	c.mu.Unlock()
}

func TestSessionControlMarksActiveAndProtectsDelete(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	bridgePath := filepath.Join(dir, "bin", "ui-bridge.json")
	cfg := config.Default()
	cfg.LastWirelessAddress = "192.168.8.4:38973"
	cfg.PairedDevices = []config.PairedDevice{{
		ID: "SN-XIAOMI", Name: "小米手机", Model: "2206123SC", Address: "192.168.8.4:38973",
	}}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	ctrl := &testUIControl{session: uibridge.SessionState{
		State: "running", DeviceID: "SN-XIAOMI", DeviceName: "小米手机", Connection: "wireless", Serial: "192.168.8.4:38973", Address: "192.168.8.4:38973",
	}}
	br, err := uibridge.StartWithControl(bridgePath, uibridge.NewHub(20), "test", os.Getpid(), ctrl)
	if err != nil {
		t.Fatal(err)
	}
	defer br.Close()
	svc := New(Options{
		Root:       dir,
		AdbPath:    filepath.Join(dir, "scrcpy", "adb.exe"),
		ConfigPath: cfgPath,
		LockPath:   filepath.Join(dir, "bin", "session.lock"),
		BridgePath: bridgePath,
		Version:    "test",
	})
	t.Cleanup(svc.Shutdown)

	// 首屏本地存档立即显示，即使不查在线状态，当前会话使用中的无线手机也直接标记在线/使用中。
	st, err := svc.GetSavedState()
	if err != nil {
		t.Fatal(err)
	}
	if !st.BackendAlive || st.Session.State != "running" {
		t.Fatalf("alive=%v session=%+v", st.BackendAlive, st.Session)
	}
	if len(st.Devices) != 1 || !st.Devices[0].Active || !st.Devices[0].Online {
		t.Fatalf("devices=%+v（当前会话使用的无线应标记在线且 Active）", st.Devices)
	}

	if err := svc.ConnectSavedDevice("SN-XIAOMI", "小米手机", "wireless", "", "192.168.8.4:38973"); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	if len(ctrl.connectReqs) != 1 || ctrl.connectReqs[0].DeviceID != "SN-XIAOMI" || ctrl.connectReqs[0].Connection != "wireless" {
		t.Fatalf("connectReqs=%+v", ctrl.connectReqs)
	}
	ctrl.mu.Unlock()
	if err := svc.ConnectSavedDevice("", "", "wireless", "", ""); err == nil {
		t.Fatal("缺少无线设备身份应报错")
	}
	if err := svc.DisconnectAllDevices(); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	if ctrl.disconnects != 1 {
		t.Fatalf("disconnects=%d", ctrl.disconnects)
	}
	ctrl.mu.Unlock()

	// 正在使用的无线设备禁止删除。
	if err := svc.DeleteDevice("SN-XIAOMI"); err == nil || !strings.Contains(err.Error(), "断开所有") {
		t.Fatalf("活跃设备删除应被拒绝，err=%v", err)
	}
	ctrl.setSession(uibridge.SessionState{State: "disconnected"})
	if err := svc.DeleteDevice("SN-XIAOMI"); err != nil {
		t.Fatalf("断开后应允许删除：%v", err)
	}
	st, err = svc.GetSavedState()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Devices) != 0 || st.Session.State != "disconnected" {
		t.Fatalf("删除后 state=%+v", st)
	}
}

func TestSaveFeaturesPersistsAndHotApplies(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	bridgePath := filepath.Join(dir, "bin", "ui-bridge.json")
	cfg := config.Default()
	cfg.MicEnabled = true
	cfg.ClipboardSync = true
	cfg.StartInTray = false
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	ctrl := &testUIControl{session: uibridge.SessionState{State: "running", MicEnabled: true, ClipboardSync: true}}
	br, err := uibridge.StartWithControl(bridgePath, uibridge.NewHub(20), "test", os.Getpid(), ctrl)
	if err != nil {
		t.Fatal(err)
	}
	defer br.Close()
	svc := New(Options{
		Root:       dir,
		AdbPath:    filepath.Join(dir, "scrcpy", "adb.exe"),
		ConfigPath: cfgPath,
		LockPath:   filepath.Join(dir, "bin", "session.lock"),
		BridgePath: bridgePath,
		Version:    "test",
	})
	t.Cleanup(svc.Shutdown)

	if err := svc.SaveFeatures(false, true, true, true); err != nil {
		t.Fatal(err)
	}
	saved := config.Load(cfgPath, nil)
	if saved.MicEnabled || !saved.ClipboardSync || !saved.FileTransfer || !saved.StartInTray {
		t.Fatalf("配置未完整保存：%+v", saved)
	}
	ctrl.mu.Lock()
	if len(ctrl.featureReqs) != 1 || ctrl.featureReqs[0].MicEnabled || !ctrl.featureReqs[0].ClipboardSync || !ctrl.featureReqs[0].FileTransfer {
		t.Fatalf("featureReqs=%+v", ctrl.featureReqs)
	}
	ctrl.mu.Unlock()
	st, err := svc.GetSavedState()
	if err != nil {
		t.Fatal(err)
	}
	if !st.AppliedClipboardSync || st.AppliedMicEnabled || !st.AppliedFileTransfer || !st.FileTransfer {
		t.Fatalf("Applied 字段未反映后台运行状态：%+v", st)
	}

	// 后台热应用失败：配置仍保存，但返回包含“配置已保存”的明确错误。
	ctrl.mu.Lock()
	ctrl.featureErr = errors.New("缺少 scrcpy-server")
	ctrl.mu.Unlock()
	err = svc.SaveFeatures(true, false, false, false)
	if err == nil || !strings.Contains(err.Error(), "配置已保存") || !strings.Contains(err.Error(), "缺少 scrcpy-server") {
		t.Fatalf("热应用失败错误应明确，err=%v", err)
	}
	saved = config.Load(cfgPath, nil)
	if !saved.MicEnabled || saved.ClipboardSync || saved.FileTransfer || saved.StartInTray {
		t.Fatalf("热应用失败后配置仍应保存：%+v", saved)
	}

	// 后台未运行时只保存，不报错。
	offline := New(Options{
		Root:       dir,
		AdbPath:    filepath.Join(dir, "scrcpy", "adb.exe"),
		ConfigPath: cfgPath,
		LockPath:   filepath.Join(dir, "bin", "session.lock"),
		BridgePath: filepath.Join(dir, "missing", "ui-bridge.json"),
		Version:    "test",
	})
	t.Cleanup(offline.Shutdown)
	if err := offline.SaveFeatures(false, false, false, true); err != nil {
		t.Fatalf("后台未运行时 SaveFeatures 应只保存：%v", err)
	}
	if saved = config.Load(cfgPath, nil); saved.MicEnabled || saved.ClipboardSync || saved.FileTransfer || !saved.StartInTray {
		t.Fatalf("后台未运行保存结果异常：%+v", saved)
	}
}

func TestParseLsOutputSortsAndHidesRestrictedDirs(t *testing.T) {
	raw := "Movies/\r\nDownload/\r\nnotes.txt\r\n.\r\n..\r\nPictures/\r\n 前导空格.txt\r\n"
	entries := parseLsOutput(raw, "/sdcard")
	want := []string{"Download/", "Movies/", "Pictures/", " 前导空格.txt", "notes.txt"}
	if len(entries) != len(want) {
		t.Fatalf("entries=%+v", entries)
	}
	for i, e := range entries {
		if e.Name+map[bool]string{true: "/", false: ""}[e.IsDir] != want[i] {
			t.Fatalf("entry[%d]=%+v want %s", i, e, want[i])
		}
		if e.Path != "/sdcard/"+e.Name {
			t.Fatalf("entry path=%q", e.Path)
		}
	}
	entries = parseLsOutput("data/\nobb/\nDocuments/\nfoo.txt\n", "/sdcard/Android")
	if len(entries) != 2 || entries[0].Name != "Documents" || entries[1].Name != "foo.txt" {
		t.Fatalf("Android dir entries=%+v", entries)
	}
	if !restrictedAndroidDir("/sdcard/Android/data/x") || !restrictedAndroidDir("/sdcard/Android/obb") || restrictedAndroidDir("/sdcard/Android/datax") {
		t.Fatal("restrictedAndroidDir mismatch")
	}
}

func TestParseLsOutputDoesNotTruncateOver2000Entries(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 2500; i++ {
		fmt.Fprintf(&b, "文件%04d.txt\r\n", i)
	}
	entries := parseLsOutput(b.String(), "/sdcard/批量")
	if len(entries) != 2500 {
		t.Fatalf("entries=%d, want 2500", len(entries))
	}
	if entries[0].Name != "文件0000.txt" || entries[2499].Name != "文件2499.txt" {
		t.Fatalf("first=%q last=%q", entries[0].Name, entries[2499].Name)
	}
}

func TestListLocalDirSortsAndDoesNotRecurse(t *testing.T) {
	dir := t.TempDir()
	writeFile := func(rel string, data []byte) string {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	writeFile("b.txt", []byte("bb"))
	writeFile("A.txt", []byte("a"))
	writeFile("子目录/嵌套/深层.txt", []byte("deep"))
	if err := os.MkdirAll(filepath.Join(dir, "a目录"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := New(Options{Root: t.TempDir(), ConfigPath: filepath.Join(t.TempDir(), "config.json")})
	t.Cleanup(svc.Shutdown)
	got, err := svc.ListLocalDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != filepath.Clean(dir) {
		t.Fatalf("path=%q", got.Path)
	}
	want := []string{"a目录/", "子目录/", "A.txt", "b.txt"}
	if len(got.Entries) != len(want) {
		t.Fatalf("entries=%+v", got.Entries)
	}
	for i, w := range want {
		e := got.Entries[i]
		name := e.Name
		if e.IsDir {
			name += "/"
		}
		if name != w {
			t.Fatalf("entry[%d]=%q want %q", i, name, w)
		}
		if e.Path != filepath.Join(dir, e.Name) {
			t.Fatalf("entry path=%q", e.Path)
		}
	}
	if got.Entries[0].Path != filepath.Join(dir, "a目录") || got.Entries[2].Size != 1 {
		t.Fatalf("unexpected entries: %+v", got.Entries)
	}
	// 不递归：嵌套目录内的文件不应出现在顶层结果中。
	for _, e := range got.Entries {
		if e.Name == "深层.txt" {
			t.Fatal("ListLocalDir must not recurse")
		}
	}
	if _, err := svc.ListLocalDir(filepath.Join(dir, "b.txt")); err == nil {
		t.Fatal("non-directory should fail")
	}
	if _, err := svc.ListLocalDir("relative/path"); err == nil {
		t.Fatal("relative path should fail")
	}
	if _, err := svc.ListLocalDir(filepath.Join(dir, "不存在")); err == nil {
		t.Fatal("missing directory should fail")
	}
}

func TestSaveTransferDirsPersistAndExposeInState(t *testing.T) {
	svc, cfgPath := newTestService(t)
	cfg := config.Default()
	cfg.LastSerial = "keep-me"
	cfg.PairedDevices = []config.PairedDevice{{ID: "S1", Name: "Phone"}}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	localDir := filepath.Join(t.TempDir(), "我的下载", "手机文件")
	if err := svc.SavePushRemoteDir("/sdcard/Pictures/旅行/"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SavePullLocalDir(localDir + string(os.PathSeparator)); err != nil {
		t.Fatal(err)
	}
	saved := config.Load(cfgPath, nil)
	if saved.LastPushRemoteDir != "/sdcard/Pictures/旅行" || saved.LastPullLocalDir != filepath.Clean(localDir) {
		t.Fatalf("saved dirs mismatch: push=%q pull=%q", saved.LastPushRemoteDir, saved.LastPullLocalDir)
	}
	if saved.LastSerial != "keep-me" || len(saved.PairedDevices) != 1 || saved.PairedDevices[0].ID != "S1" {
		t.Fatalf("unrelated config fields lost: %+v", saved)
	}
	for name, getState := range map[string]func() (*State, error){
		"GetSavedState": svc.GetSavedState,
		"GetState":      svc.GetState,
	} {
		st, err := getState()
		if err != nil {
			t.Fatal(err)
		}
		if st.PushRemoteDir != "/sdcard/Pictures/旅行" || st.PullLocalDir != filepath.Clean(localDir) {
			t.Fatalf("%s dirs mismatch: push=%q pull=%q", name, st.PushRemoteDir, st.PullLocalDir)
		}
	}
	for _, bad := range []string{"", "/etc", "/sdcard/Android/data", "/sdcard/../etc"} {
		if err := svc.SavePushRemoteDir(bad); err == nil {
			t.Fatalf("invalid push remote dir %q should fail", bad)
		}
	}
	for _, bad := range []string{"", "relative/dir", "bad\x00dir"} {
		if err := svc.SavePullLocalDir(bad); err == nil {
			t.Fatalf("invalid pull local dir %q should fail", bad)
		}
	}
	saved = config.Load(cfgPath, nil)
	if saved.LastPushRemoteDir != "/sdcard/Pictures/旅行" || saved.LastPullLocalDir != filepath.Clean(localDir) {
		t.Fatalf("invalid saves should not overwrite remembered dirs: %+v", saved)
	}
}

func TestGetDefaultDownloadDirUsesConfiguredKnownFolder(t *testing.T) {
	svc := New(Options{Root: t.TempDir()})
	got := svc.GetDefaultDownloadDir()
	if got == "" {
		t.Fatal("GetDefaultDownloadDir should return a path")
	}
	want, err := windows.KnownFolderPath(windows.FOLDERID_Downloads, windows.KF_FLAG_DONT_VERIFY)
	if err == nil && strings.TrimSpace(want) != "" {
		if got != strings.TrimSpace(want) {
			t.Fatalf("GetDefaultDownloadDir()=%q, want configured Downloads known folder %q (must not use KF_FLAG_DEFAULT_PATH)", got, strings.TrimSpace(want))
		}
	}
}

func TestTransferServiceForwardingAndErrors(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	bridgePath := filepath.Join(dir, "bin", "ui-bridge.json")
	if err := config.Save(cfgPath, config.Default()); err != nil {
		t.Fatal(err)
	}
	ctrl := &testUIControl{
		session:  uibridge.SessionState{State: "running", Serial: "192.168.8.4:38973", FileTransfer: true},
		transfer: uibridge.TransferState{TaskID: 3, Kind: "pull", Phase: "running", Percent: 30},
	}
	br, err := uibridge.StartWithControl(bridgePath, uibridge.NewHub(20), "test", os.Getpid(), ctrl)
	if err != nil {
		t.Fatal(err)
	}
	defer br.Close()
	svc := New(Options{
		Root:       dir,
		AdbPath:    filepath.Join(dir, "scrcpy", "adb.exe"),
		ConfigPath: cfgPath,
		LockPath:   filepath.Join(dir, "bin", "session.lock"),
		BridgePath: bridgePath,
		Version:    "test",
	})
	t.Cleanup(svc.Shutdown)

	if st := svc.GetTransferState(); st.TaskID != 3 || st.Percent != 30 {
		t.Fatalf("GetTransferState=%+v", st)
	}
	if err := svc.StartTransfer("push", []string{`C:\a.txt`}, nil, "/sdcard/Pictures", ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.StartTransfer("pull", nil, []string{"/sdcard/Download/a.jpg"}, "", `C:\Users\L\Downloads`); err != nil {
		t.Fatal(err)
	}
	if err := svc.StartTransfer("push", nil, nil, "/sdcard/Download", ""); err == nil {
		t.Fatal("invalid request should fail before bridge")
	}
	if err := svc.CancelTransfer(); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	if len(ctrl.transfers) != 2 || ctrl.transfers[0].Kind != "push" || ctrl.transfers[0].RemoteDir != "/sdcard/Pictures" ||
		ctrl.transfers[1].Kind != "pull" || ctrl.transfers[1].LocalDir != `C:\Users\L\Downloads` || ctrl.cancelCount != 1 {
		t.Fatalf("transfers=%+v cancel=%d", ctrl.transfers, ctrl.cancelCount)
	}
	ctrl.transferErr = errors.New("当前已有传输任务正在进行")
	ctrl.mu.Unlock()
	if err := svc.StartTransfer("pull", nil, []string{"/sdcard/Download/a.jpg"}, "", `C:\out`); err == nil || !strings.Contains(err.Error(), "当前已有传输任务") {
		t.Fatalf("bridge error should surface: %v", err)
	}
	ctrl.setSession(uibridge.SessionState{State: "idle"})
	if _, err := svc.ListPhoneDir("/sdcard"); err == nil || !strings.Contains(err.Error(), "会话运行中") {
		t.Fatalf("ListPhoneDir without running session err=%v", err)
	}
	if _, err := svc.ListPhoneDir("/etc"); err == nil {
		t.Fatal("ListPhoneDir outside /sdcard should fail")
	}
	if _, err := svc.ListPhoneDir("/sdcard/Android/data"); err == nil || !strings.Contains(err.Error(), "Android/data") {
		t.Fatalf("ListPhoneDir restricted dir err=%v", err)
	}
	if svc.GetDefaultDownloadDir() == "" {
		t.Fatal("GetDefaultDownloadDir should return a path")
	}
	offline := New(Options{Root: dir, ConfigPath: cfgPath, BridgePath: filepath.Join(dir, "missing.json")})
	t.Cleanup(offline.Shutdown)
	if st := offline.GetTransferState(); st.Phase != "idle" {
		t.Fatalf("offline state=%+v", st)
	}
}
