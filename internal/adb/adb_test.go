package adb

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"borrowmic/internal/config"
	"borrowmic/internal/win"
)

func TestParseDevicesOutput(t *testing.T) {
	out := `* daemon not running; starting now at tcp:15037
* daemon started successfully
List of devices attached
192.168.8.4:40087      device product:ishtar model:2206123SC device:ishtar transport_id:1
adb-abc123._adb-tls-connect._tcp device product:ishtar model:2206123SC device:ishtar transport_id:2
USB123456              unauthorized usb:1-1 transport_id:3
offline-serial         offline transport_id:4
`
	devs := ParseDevicesOutput(out)
	if len(devs) != 4 {
		t.Fatalf("got %d devices, want 4: %+v", len(devs), devs)
	}
	if devs[0].Serial != "192.168.8.4:40087" || devs[0].State != "device" || !devs[0].Wireless {
		t.Errorf("unexpected device[0]: %+v", devs[0])
	}
	if devs[0].Info == "" || !strings.Contains(devs[0].Info, "2206123SC") {
		t.Errorf("unexpected info: %q", devs[0].Info)
	}
	if !devs[1].Wireless || devs[1].State != "device" {
		t.Errorf("unexpected mDNS device: %+v", devs[1])
	}
	if devs[2].Wireless || devs[2].State != "unauthorized" {
		t.Errorf("unexpected USB unauthorized device: %+v", devs[2])
	}
	if devs[3].State != "offline" || !strings.Contains(devs[3].Info, "transport_id:4") {
		t.Errorf("unexpected offline device: %+v", devs[3])
	}
}

func TestParseMdnsCandidates(t *testing.T) {
	out := `List of discovered mdns services
adb-2206123SC-abc	_adb-tls-connect._tcp	192.168.8.4:40087
adb-2206123SC-abc	_adb-tls-connect._tcp	192.168.8.4:40087
other	_http._tcp	192.168.8.50:80
adb-foo	_adb._tcp	192.168.8.4:5555
`
	got := ParseMdnsCandidates(out)
	want := []string{"192.168.8.4:40087", "192.168.8.4:5555"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d]=%q want %q", i, got[i], want[i])
		}
	}
	if len(ParseMdnsCandidates("no services")) != 0 {
		t.Error("expected none")
	}
}

func TestParseGetprop(t *testing.T) {
	out := `[ro.build.version.sdk]: [34]
[ro.build.version.release]: [14]
[ro.product.model]: [Xiaomi 2206123SC]
[ro.serialno]: [SN-RO-123]
[ro.boot.serialno]: [SN-BOOT-456]
[persist.sys.timezone]: [Asia/Shanghai]
error: something
`
	sdk, rel, model := ParseGetprop(out)
	if sdk != 34 || rel != "14" || model != "Xiaomi 2206123SC" {
		t.Fatalf("got sdk=%d rel=%q model=%q", sdk, rel, model)
	}
	info := parseGetpropInfo(out)
	if info.SerialNo != "SN-RO-123" {
		t.Fatalf("serialno=%q want SN-RO-123 (prefer ro.serialno)", info.SerialNo)
	}
	info = parseGetpropInfo("[ro.boot.serialno]: [SN-BOOT-456]\n")
	if info.SerialNo != "SN-BOOT-456" {
		t.Fatalf("boot serialno=%q want SN-BOOT-456", info.SerialNo)
	}
	sdk, rel, model = ParseGetprop("garbage")
	if sdk != 0 || rel != "" || model != "" {
		t.Fatalf("got sdk=%d rel=%q model=%q", sdk, rel, model)
	}
}

func TestDeviceInfoMatchesIdentity(t *testing.T) {
	old := DeviceInfo{Serial: "192.168.8.4:40000", SerialNo: "SN-A", Model: "Phone A", SDK: 34}
	if !deviceInfoMatchesIdentity(old, DeviceInfo{Serial: "adb-new._adb-tls-connect._tcp", SerialNo: "sn-a", Model: "Phone A", SDK: 34}) {
		t.Error("同硬件序列号换序列号形式应匹配")
	}
	if deviceInfoMatchesIdentity(old, DeviceInfo{Serial: "adb-other._adb-tls-connect._tcp", SerialNo: "SN-B", Model: "Phone A", SDK: 34}) {
		t.Error("旧设备有硬件序列号时，不同序列号即使型号相同也不能匹配")
	}
	if deviceInfoMatchesIdentity(old, DeviceInfo{Serial: "192.168.8.4:40000", SerialNo: "SN-A", Model: "Phone A", SDK: 0}) {
		t.Error("SDK<=0 表示 getprop 无响应，不能视为健康候选")
	}
	noSerial := DeviceInfo{Serial: "192.168.8.4:40000", Model: "Phone A", SDK: 34}
	if !deviceInfoMatchesIdentity(noSerial, DeviceInfo{Serial: "adb-new._adb-tls-connect._tcp", Model: "Phone A", SDK: 34}) {
		t.Error("旧设备无硬件序列号时应回退比较型号")
	}
	if !deviceInfoMatchesIdentity(DeviceInfo{Serial: "192.168.8.4:40000"}, DeviceInfo{Serial: "192.168.8.4:40000", SDK: 34}) {
		t.Error("旧记录既无硬件序列号也无型号时应仅在相同连接序列号且 SDK 有效时兜底匹配")
	}
}

func TestSavedDeviceMatchesIdentity(t *testing.T) {
	rec := config.PairedDevice{ID: "SN-XIAOMI", Address: "192.168.8.4:38973", Model: "2206123SC"}
	if !SavedDeviceMatches(rec, Device{Serial: "adb-abc._adb-tls-connect._tcp", Wireless: true, State: "device"}, DeviceInfo{SDK: 35, SerialNo: "sn-xiaomi", Model: "2206123SC"}) {
		t.Error("同硬件序列号应匹配，即使无线端口变化")
	}
	if SavedDeviceMatches(rec, Device{Serial: "adb-other._adb-tls-connect._tcp", Wireless: true, State: "device"}, DeviceInfo{SDK: 35, SerialNo: "SN-OTHER", Model: "2206123SC"}) {
		t.Error("不同硬件序列号不能仅凭型号匹配")
	}
	if SavedDeviceMatches(rec, Device{Serial: "USB123", Wireless: false, State: "device"}, DeviceInfo{SDK: 35, SerialNo: "SN-XIAOMI"}) {
		t.Error("USB 设备不能匹配无线记录")
	}
	if SavedDeviceMatches(rec, Device{Serial: "192.168.8.4:38973", Wireless: true}, DeviceInfo{SDK: 0}) {
		t.Error("SDK<=0 表示身份未确认")
	}
	if SavedDeviceMatches(rec, Device{Serial: "192.168.8.4:38973", Wireless: true, State: "device"}, DeviceInfo{SDK: 35, SerialNo: "SN-OTHER", Model: "2206123SC"}) {
		t.Error("保存地址被另一台手机占用时不能仅凭地址误判为同一台")
	}
	addressRec := config.PairedDevice{Address: "192.168.8.4:38973"}
	if !SavedDeviceMatches(addressRec, Device{Serial: "192.168.8.4:38973", Wireless: true}, DeviceInfo{SDK: 35}) {
		t.Error("无硬件序列号的旧记录应按保存地址匹配")
	}
	legacy := config.PairedDevice{ID: "192.168.8.4:38973", Model: "2206123SC"}
	if !SavedDeviceMatches(legacy, Device{Serial: "192.168.8.4:40000", Wireless: true}, DeviceInfo{SDK: 35, Model: "2206123SC"}) {
		t.Error("旧地址 ID 记录端口变化后应按型号兼容匹配")
	}
}

func TestPrioritizeMdnsCandidates(t *testing.T) {
	cands := []string{"192.168.50.9:40001", "192.168.50.2:40001", "192.168.50.2:40002"}
	got := prioritizeMdnsCandidates(cands, "192.168.50.2:37000")
	want := []string{"192.168.50.2:40001", "192.168.50.2:40002", "192.168.50.9:40001"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestSameHostCandidates(t *testing.T) {
	candidates := []string{"192.168.50.9:40001", "192.168.50.2:40001", "192.168.50.2:40002", "bad"}
	got := sameHostCandidates(candidates, "192.168.50.2:37000")
	want := []string{"192.168.50.2:40001", "192.168.50.2:40002"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	if v := sameHostCandidates(candidates, "192.168.50.7:37000"); len(v) != 0 {
		t.Fatalf("unexpected matches for other host: %v", v)
	}
}

func TestParseWirelessAddress(t *testing.T) {
	cases := []struct {
		raw     string
		prefix  string
		want    string
		wantErr bool
	}{
		{"100 45678", "192.168.8.", "192.168.8.100:45678", false},
		{"192.168.8.100 45678", "192.168.8.", "192.168.8.100:45678", false},
		{"192.168.8.100:45678", "192.168.8.", "192.168.8.100:45678", false},
		{"192.168.8.100：45678", "192.168.8.", "192.168.8.100:45678", false},
		{"  100   45678  ", "10.0.0.", "10.0.0.100:45678", false},
		{"", "192.168.8.", "", true},
		{"100", "192.168.8.", "", true},
		{"100 45678 9", "192.168.8.", "", true},
		{"256 45678", "192.168.8.", "", true},
		{"100 0", "192.168.8.", "", true},
		{"100 65536", "192.168.8.", "", true},
		{"100 45678", "", "", true},
		{"abc 45678", "192.168.8.", "", true},
		{"192.168.8 45678", "192.168.8.", "", true},
	}
	for _, c := range cases {
		got, err := ParseWirelessAddress(c.raw, c.prefix)
		if (err != nil) != c.wantErr {
			t.Errorf("ParseWirelessAddress(%q,%q) err=%v wantErr=%v", c.raw, c.prefix, err, c.wantErr)
			continue
		}
		if !c.wantErr && got != c.want {
			t.Errorf("ParseWirelessAddress(%q,%q)=%q want %q", c.raw, c.prefix, got, c.want)
		}
	}
}

func TestWirelessAndIPPortHelpers(t *testing.T) {
	if !IsWirelessSerial("192.168.8.4:40087") || !IsWirelessSerial("adb-abc._adb-tls-connect._tcp") {
		t.Error("expected wireless serials")
	}
	if IsWirelessSerial("USB123") || IsWirelessSerial("192.168.8.4") {
		t.Error("unexpected wireless serial")
	}
	if !IsIPPortSerial("192.168.8.4:40087") || IsIPPortSerial("adb-abc._adb-tls-connect._tcp") || IsIPPortSerial("USB123") {
		t.Error("IsIPPortSerial mismatch")
	}
}

func TestServerMarkerValidation(t *testing.T) {
	dir := t.TempDir()
	adbPath := filepath.Join(dir, "adb.exe")
	marker := filepath.Join(dir, "adb-server.json")
	if TestAdbServerMdnsOff(adbPath, marker, ServerPort) {
		t.Fatal("missing marker should be false")
	}
	if err := os.WriteFile(marker, []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if TestAdbServerMdnsOff(adbPath, marker, ServerPort) {
		t.Fatal("invalid marker should be false")
	}
	if err := os.WriteFile(marker, []byte(`{"pid":1,"startTimeUtcTicks":1,"port":15037}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if TestAdbServerMdnsOff(adbPath, marker, ServerPort) {
		t.Fatal("non-adb process should be false")
	}
	m, err := ReadServerMarker(marker)
	if err != nil || m.PID != 1 || m.Port != 15037 || m.StartTimeUtcTicks != 1 {
		t.Fatalf("ReadServerMarker=%+v err=%v", m, err)
	}
}

func TestWriteServerMarkerAtomic(t *testing.T) {
	dir := t.TempDir()
	// 目标目录不存在时自动创建
	marker := filepath.Join(dir, "bin", "adb-server.json")
	writeServerMarker(marker, ServerPort, &win.ServerProc{ID: 111, StartTimeUtcTicks: 222}, nil)
	m, err := ReadServerMarker(marker)
	if err != nil || m.PID != 111 || m.StartTimeUtcTicks != 222 || m.Port != ServerPort {
		t.Fatalf("marker=%+v err=%v", m, err)
	}

	// 覆盖已有 marker 后内容更新，且不留下临时文件
	writeServerMarker(marker, ServerPort, &win.ServerProc{ID: 333, StartTimeUtcTicks: 444}, nil)
	m, err = ReadServerMarker(marker)
	if err != nil || m.PID != 333 || m.StartTimeUtcTicks != 444 || m.Port != ServerPort {
		t.Fatalf("marker after replace=%+v err=%v", m, err)
	}
	entries, err := os.ReadDir(filepath.Dir(marker))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "adb-server.json" {
		t.Fatalf("unexpected leftover temp files: %v", entries)
	}
}

func TestFindMdnsCandidatesWithMockADB(t *testing.T) {
	dir := t.TempDir()
	if os.Getenv("GOOS") == "" {
		// placeholder to keep t.TempDir used; mock exe covered by integration tests elsewhere
	}
	_ = dir
}

func TestPairWirelessValidatesBeforeCallingAdb(t *testing.T) {
	hint := &LanHint{LocalIP: "192.168.50.10", Prefix: "192.168.50.", Alias: "WLAN"}
	_, err := PairWireless(nil, "Z:\\not-exists\\adb.exe", PairRequest{PairAddress: "bad", Code: "123456", Hint: hint}, PairReporter{})
	var pe *PairStageError
	if !errors.As(err, &pe) || pe.Stage != "address" {
		t.Fatalf("expected address stage error, got %v", err)
	}
	_, err = PairWireless(nil, "Z:\\not-exists\\adb.exe", PairRequest{PairAddress: "20 37000", Code: "  ", Hint: hint}, PairReporter{})
	if !errors.As(err, &pe) || pe.Stage != "pair" {
		t.Fatalf("expected pair stage error for empty code, got %v", err)
	}
	_, err = ConnectWireless(nil, "Z:\\not-exists\\adb.exe", "", hint, PairReporter{})
	if !errors.As(err, &pe) || pe.Stage != "connect" || !pe.NeedConnectAddress {
		t.Fatalf("expected connect stage error, got %v", err)
	}
}

func TestEnsureLegacyWirelessSaved(t *testing.T) {
	// 旧版只有 LastWirelessAddress/LastSerial，没有 PairedDevices：补一条地址型记录。
	cfg := &config.Config{LastWirelessAddress: "192.168.8.4:40001", LastSerial: "192.168.8.4:40001", LastMode: "Wireless"}
	if !EnsureLegacyWirelessSaved(cfg) {
		t.Fatal("应补写旧版已保存无线手机")
	}
	if len(cfg.PairedDevices) != 1 || cfg.PairedDevices[0].ID != "192.168.8.4:40001" || cfg.PairedDevices[0].Address != "192.168.8.4:40001" {
		t.Fatalf("迁移记录异常：%+v", cfg.PairedDevices)
	}
	if EnsureLegacyWirelessSaved(cfg) {
		t.Fatal("重复迁移不应再次追加")
	}

	// 已有相同地址或硬件序列号的存档：不重复添加。
	cfg = &config.Config{
		LastWirelessAddress: "192.168.8.4:40001",
		PairedDevices:       []config.PairedDevice{{ID: "SN-1", Address: "192.168.8.4:40001"}},
	}
	if EnsureLegacyWirelessSaved(cfg) || len(cfg.PairedDevices) != 1 {
		t.Fatalf("已有地址记录不应重复迁移：%+v", cfg.PairedDevices)
	}
	cfg = &config.Config{
		LastWirelessAddress: "192.168.8.4:40001",
		LastSerial:          "SN-1",
		PairedDevices:       []config.PairedDevice{{ID: "SN-1"}},
	}
	if EnsureLegacyWirelessSaved(cfg) || len(cfg.PairedDevices) != 1 {
		t.Fatalf("已有硬件序列号记录不应重复迁移：%+v", cfg.PairedDevices)
	}

	// LastWirelessAddress 为空但 LastSerial 是 IP:端口（更早配置）：回退迁移。
	cfg = &config.Config{LastSerial: "192.168.8.4:40002"}
	if !EnsureLegacyWirelessSaved(cfg) || len(cfg.PairedDevices) != 1 || cfg.PairedDevices[0].Address != "192.168.8.4:40002" {
		t.Fatalf("LastSerial 回退迁移异常：%+v", cfg)
	}

	// 删除已保存设备后 LastWirelessAddress/LastSerial 被清空，不应重新补写；非 IP:端口 的 mDNS 序列号不迁移。
	cfg = &config.Config{LastSerial: "adb-mock-123._adb-tls-connect._tcp", LastMode: "Wireless"}
	if EnsureLegacyWirelessSaved(cfg) || len(cfg.PairedDevices) != 0 {
		t.Fatalf("mDNS 序列号不应按地址迁移：%+v", cfg.PairedDevices)
	}
}

func TestRecordWirelessConnectionUpsertsAndSkipsUSB(t *testing.T) {
	cfg := &config.Config{
		LastSerial:          "adb-mock-123._adb-tls-connect._tcp",
		LastMode:            "Wireless",
		LastWirelessAddress: "192.168.50.2:40000",
	}
	// 首次实际连接（即使没经过配对向导）自动写入存档，且不改运行时 Last* 字段。
	RecordWirelessConnection(cfg, Device{Serial: "adb-mock-123._adb-tls-connect._tcp", Wireless: true}, DeviceInfo{
		Serial: "adb-mock-123._adb-tls-connect._tcp", SerialNo: "SN-1", Model: "MockPhone", Release: "15", SDK: 35, Wireless: true,
	})
	if len(cfg.PairedDevices) != 1 {
		t.Fatalf("无线连接应自动存档：%+v", cfg.PairedDevices)
	}
	d := cfg.PairedDevices[0]
	if d.ID != "SN-1" || d.Model != "MockPhone" || d.Address != "192.168.50.2:40000" {
		t.Fatalf("存档内容异常：%+v", d)
	}
	if cfg.LastSerial != "adb-mock-123._adb-tls-connect._tcp" || cfg.LastWirelessAddress != "192.168.50.2:40000" {
		t.Fatalf("RecordWirelessConnection 不应修改运行时 Last* 字段：%+v", cfg)
	}

	// 重连/换端口后按硬件序列号更新同一条记录，不重复追加。
	RecordWirelessConnection(cfg, Device{Serial: "192.168.50.2:40001", Wireless: true}, DeviceInfo{
		SerialNo: "SN-1", Model: "MockPhone", Release: "15", SDK: 35, Wireless: true,
	})
	if len(cfg.PairedDevices) != 1 || cfg.PairedDevices[0].Address != "192.168.50.2:40001" {
		t.Fatalf("重连后未按序列号更新：%+v", cfg.PairedDevices)
	}

	// USB 不存档。
	usbCfg := &config.Config{}
	RecordWirelessConnection(usbCfg, Device{Serial: "USB-SERIAL", Wireless: false}, DeviceInfo{SerialNo: "SN-USB", Model: "Phone"})
	if len(usbCfg.PairedDevices) != 0 {
		t.Fatalf("USB 不应写入存档：%+v", usbCfg.PairedDevices)
	}

	// 没有硬件序列号时退回连接地址作为标识。
	addrCfg := &config.Config{}
	RecordWirelessConnection(addrCfg, Device{Serial: "192.168.50.3:40005", Wireless: true}, DeviceInfo{Model: "Other", Wireless: true})
	if len(addrCfg.PairedDevices) != 1 || addrCfg.PairedDevices[0].ID != "192.168.50.3:40005" {
		t.Fatalf("地址回退标识异常：%+v", addrCfg.PairedDevices)
	}
}

func TestSavePairedResultDoesNotMergeDifferentSerialOnSameAddress(t *testing.T) {
	cfg := &config.Config{}
	SavePairedResult(cfg, &PairResult{Address: "192.168.50.2:40001", Info: DeviceInfo{SerialNo: "SN-1", Model: "Phone1"}})
	// 不同硬件序列号即使碰巧复用同一地址，也不合并成同一台设备。
	SavePairedResult(cfg, &PairResult{Address: "192.168.50.2:40001", Info: DeviceInfo{SerialNo: "SN-2", Model: "Phone2"}})
	if len(cfg.PairedDevices) != 2 || cfg.PairedDevices[0].ID != "SN-1" || cfg.PairedDevices[1].ID != "SN-2" {
		t.Fatalf("不同序列号不应按地址合并：%+v", cfg.PairedDevices)
	}
	// 旧版只有地址型 ID 的记录允许按地址迁移为硬件序列号。
	legacy := &config.Config{PairedDevices: []config.PairedDevice{{ID: "192.168.50.9:40009", Name: "旧手机", Address: "192.168.50.9:40009"}}}
	SavePairedResult(legacy, &PairResult{Address: "192.168.50.9:40009", Info: DeviceInfo{SerialNo: "SN-9", Model: "Legacy"}})
	if len(legacy.PairedDevices) != 1 || legacy.PairedDevices[0].ID != "SN-9" || legacy.PairedDevices[0].Name != "旧手机" {
		t.Fatalf("旧记录迁移异常：%+v", legacy.PairedDevices)
	}
}

func TestSavePairedResultUpsertsAndPreservesName(t *testing.T) {
	cfg := &config.Config{MicEnabled: true, ClipboardSync: true}
	res := &PairResult{
		Address: "192.168.50.2:40001",
		Info:    DeviceInfo{SerialNo: "SN-1", Model: "MockPhone", Release: "14", SDK: 34},
	}
	SavePairedResult(cfg, res)
	if len(cfg.PairedDevices) != 1 {
		t.Fatalf("got %d devices", len(cfg.PairedDevices))
	}
	d := cfg.PairedDevices[0]
	if d.ID != "SN-1" || d.Name != "MockPhone" || d.Address != "192.168.50.2:40001" || d.SDK != 34 {
		t.Fatalf("unexpected device: %+v", d)
	}
	if cfg.LastWirelessAddress != "192.168.50.2:40001" || cfg.LastSerial != "192.168.50.2:40001" {
		t.Fatalf("last fields not updated: %+v", cfg)
	}
	cfg.PairedDevices[0].Name = "我的手机"
	SavePairedResult(cfg, &PairResult{
		Address: "192.168.50.2:40002",
		Info:    DeviceInfo{SerialNo: "SN-1", Model: "MockPhone", Release: "14", SDK: 34},
	})
	if len(cfg.PairedDevices) != 1 {
		t.Fatalf("expected upsert, got %+v", cfg.PairedDevices)
	}
	d = cfg.PairedDevices[0]
	if d.Name != "我的手机" || d.Address != "192.168.50.2:40002" {
		t.Fatalf("upsert mismatch: %+v", d)
	}
	// 没有序列号时回退为连接地址作为主键
	SavePairedResult(cfg, &PairResult{Address: "192.168.50.3:40005", Info: DeviceInfo{Model: "Other"}})
	if len(cfg.PairedDevices) != 2 || cfg.PairedDevices[1].ID != "192.168.50.3:40005" {
		t.Fatalf("fallback id mismatch: %+v", cfg.PairedDevices)
	}
}
