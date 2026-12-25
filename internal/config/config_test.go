package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	dir := t.TempDir()
	cfg := Load(filepath.Join(dir, "config.json"), nil)
	if cfg.VirtualPair != "Steam" || cfg.LastWirelessAddress != "" || !cfg.ClipboardSync || !cfg.MicEnabled {
		t.Fatalf("unexpected default: %+v", cfg)
	}
	if cfg.LastPushRemoteDir != "" || cfg.LastPullLocalDir != "" {
		t.Fatalf("transfer dirs should default empty: %+v", cfg)
	}
}

func TestTransferDirFieldsRoundTripAndPreserve(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := Save(path, &Config{
		VirtualPair:       "Steam",
		LastPushRemoteDir: "/sdcard/Pictures/旅行",
		LastPullLocalDir:  `D:\下载\手机文件`,
		PairedDevices:     []PairedDevice{{ID: "S1", Name: "Phone"}},
	}); err != nil {
		t.Fatal(err)
	}
	got := Load(path, nil)
	if got.LastPushRemoteDir != "/sdcard/Pictures/旅行" || got.LastPullLocalDir != `D:\下载\手机文件` {
		t.Fatalf("transfer dirs mismatch: %+v", got)
	}
	if err := Update(path, func(c *Config) error {
		c.LastSerial = "serial-new"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got = Load(path, nil)
	if got.LastSerial != "serial-new" || got.LastPushRemoteDir != "/sdcard/Pictures/旅行" || got.LastPullLocalDir != `D:\下载\手机文件` {
		t.Fatalf("transfer dirs lost after update: %+v", got)
	}
	if len(got.PairedDevices) != 1 || got.PairedDevices[0].ID != "S1" {
		t.Fatalf("paired devices lost: %+v", got.PairedDevices)
	}
}

func TestLoadFillsMissingMicEnabledAsTrue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"ClipboardSync":false,"LastSerial":"abc"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Load(path, nil)
	if !got.MicEnabled {
		t.Fatalf("missing MicEnabled should default to true: %+v", got)
	}
	if got.ClipboardSync || got.LastSerial != "abc" {
		t.Fatalf("explicit fields changed: %+v", got)
	}
}

func TestExplicitMicEnabledFalseIsHonored(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"MicEnabled":false}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Load(path, nil); got.MicEnabled {
		t.Fatalf("MicEnabled=false was not honored: %+v", got)
	}
}

func TestUpdateOnlyTouchesMutatedFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := Save(path, &Config{
		LastWirelessAddress: "192.168.1.10:40001",
		VirtualPair:         "Steam",
		ClipboardSync:       true,
		MicEnabled:          true,
		LastSerial:          "serial-old",
		PairedDevices:       []PairedDevice{{ID: "S1", Name: "Phone", Address: "192.168.1.10:40001"}},
	}); err != nil {
		t.Fatal(err)
	}
	// 模拟主程序只更新 LastSerial/LastMode，不应覆盖设置页写入的开关与设备列表
	if err := Update(path, func(c *Config) error {
		c.LastSerial = "serial-new"
		c.LastMode = "Wireless"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := Update(path, func(c *Config) error {
		c.MicEnabled = false
		c.ClipboardSync = false
		c.PairedDevices = append(c.PairedDevices, PairedDevice{ID: "S2", Name: "Phone 2"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := Load(path, nil)
	if got.LastSerial != "serial-new" || got.LastMode != "Wireless" {
		t.Fatalf("main fields lost: %+v", got)
	}
	if got.MicEnabled || got.ClipboardSync {
		t.Fatalf("feature toggles not applied: %+v", got)
	}
	if len(got.PairedDevices) != 2 || got.PairedDevices[0].ID != "S1" || got.PairedDevices[1].ID != "S2" {
		t.Fatalf("paired devices mismatch: %+v", got.PairedDevices)
	}
	if got.PairedDevices[0].Address != "192.168.1.10:40001" {
		t.Fatalf("existing device record lost: %+v", got.PairedDevices[0])
	}
}

func TestUpdateMissingFileStartsFromDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := Update(path, func(c *Config) error {
		c.MicEnabled = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := Load(path, nil)
	if got.MicEnabled {
		t.Fatalf("update not applied: %+v", got)
	}
	if !got.ClipboardSync || got.VirtualPair != "Steam" {
		t.Fatalf("defaults not preserved: %+v", got)
	}
}

func TestLoadExplicitFalseClipboardSync(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"ClipboardSync":false}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Load(path, nil); got.ClipboardSync {
		t.Fatalf("ClipboardSync=false was not honored: %+v", got)
	}
}

func TestSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg := &Config{LastWirelessAddress: "192.168.8.4:40087", VirtualPair: "Steam", LastSerial: "adb-1._adb-tls-connect._tcp", ClipboardSync: true}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	got := Load(path, nil)
	if !reflect.DeepEqual(got, cfg) {
		t.Fatalf("roundtrip mismatch: %+v != %+v", got, cfg)
	}
	cfg.ClipboardSync = false
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	got = Load(path, nil)
	if !reflect.DeepEqual(got, cfg) {
		t.Fatalf("roundtrip mismatch (false): %+v != %+v", got, cfg)
	}
}

func TestLoadFillsMissingFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"LastWirelessAddress":"1.2.3.4:5555"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Load(path, nil)
	if got.LastWirelessAddress != "1.2.3.4:5555" || got.VirtualPair != "Steam" {
		t.Fatalf("unexpected: %+v", got)
	}
}

func TestLoadReadOnlyDoesNotBackupCorrupt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`not json`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadReadOnly(path, nil)
	if err == nil {
		t.Fatal("expected error for corrupt config")
	}
	if cfg.VirtualPair != "Steam" {
		t.Fatalf("expected defaults: %+v", cfg)
	}
	matches, _ := filepath.Glob(path + ".corrupt-*")
	if len(matches) != 0 {
		t.Fatalf("LoadReadOnly must not create corrupt backups, got %v", matches)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "not json" {
		t.Fatalf("LoadReadOnly modified config file: %q", data)
	}

	// 顶层数组同样视为损坏，且不备份
	if err := os.WriteFile(path, []byte(`[1,2,3]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadReadOnly(path, nil); err == nil {
		t.Fatal("expected error for top-level array")
	}
	if matches, _ := filepath.Glob(path + ".corrupt-*"); len(matches) != 0 {
		t.Fatalf("LoadReadOnly must not create corrupt backups for array, got %v", matches)
	}
}

func TestLoadReadOnlyValidAndMissing(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadReadOnly(filepath.Join(dir, "missing.json"), nil)
	if err != nil || cfg.VirtualPair != "Steam" {
		t.Fatalf("missing config: cfg=%+v err=%v", cfg, err)
	}
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"LastWirelessAddress":"1.2.3.4:5555"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadReadOnly(path, nil)
	if err != nil || cfg.LastWirelessAddress != "1.2.3.4:5555" || cfg.VirtualPair != "Steam" {
		t.Fatalf("valid config: cfg=%+v err=%v", cfg, err)
	}
}

func TestCorruptConfigBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`not json`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Load(path, nil)
	if got.VirtualPair != "Steam" {
		t.Fatalf("expected defaults: %+v", got)
	}
	matches, err := filepath.Glob(path + ".corrupt-*")
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected one corrupt backup, got %v err=%v", matches, err)
	}
	data, _ := os.ReadFile(matches[0])
	if string(data) != "not json" {
		t.Fatalf("backup content mismatch: %q", data)
	}
}

func TestTopLevelArrayIsCorrupt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`[1,2,3]`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Load(path, nil)
	if got.VirtualPair != "Steam" {
		t.Fatalf("expected defaults: %+v", got)
	}
	matches, _ := filepath.Glob(path + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("expected corrupt backup, got %v", matches)
	}
	_ = json.Valid([]byte(`{}`))
}

func TestWindowPlacementRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	want := &WindowPlacement{X: -1200, Y: 80, Width: 1100, Height: 760, Maximised: true}
	if err := Save(path, &Config{WindowPlacement: want}); err != nil {
		t.Fatal(err)
	}
	got := Load(path, nil)
	if got.WindowPlacement == nil || *got.WindowPlacement != *want {
		t.Fatalf("window placement roundtrip mismatch: %+v != %+v", got.WindowPlacement, want)
	}
}

func TestWindowPlacementPreservedByUpdate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	want := &WindowPlacement{X: 120, Y: 90, Width: 1024, Height: 700}
	if err := Save(path, &Config{WindowPlacement: want}); err != nil {
		t.Fatal(err)
	}
	if err := Update(path, func(c *Config) error {
		c.MicEnabled = false
		c.PairedDevices = append(c.PairedDevices, PairedDevice{ID: "S1", Name: "Phone"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := Load(path, nil)
	if got.WindowPlacement == nil || *got.WindowPlacement != *want {
		t.Fatalf("Update lost window placement: %+v", got.WindowPlacement)
	}
	if got.MicEnabled || len(got.PairedDevices) != 1 {
		t.Fatalf("Update did not apply other fields: %+v", got)
	}
}

func TestWindowPlacementMissingIsNil(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"MicEnabled":false}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Load(path, nil); got.WindowPlacement != nil {
		t.Fatalf("missing WindowPlacement should be nil: %+v", got.WindowPlacement)
	}
}
