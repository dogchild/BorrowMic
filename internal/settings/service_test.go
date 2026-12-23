package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	if !res.BackendRunning || len(res.Entries) != 1 || res.Entries[0].Text != "第一行" || res.Last != 1 {
		t.Fatalf("res=%+v", res)
	}
	hub.Add("warn", "第二行")
	res, err = svc.GetLogs(res.Last)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Kind != "warn" || res.Entries[0].Text != "第二行" || res.Last != 2 {
		t.Fatalf("增量 res=%+v", res)
	}
}
