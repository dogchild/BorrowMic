package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	dir := t.TempDir()
	cfg := Load(filepath.Join(dir, "config.json"), nil)
	if cfg.VirtualPair != "Steam" || cfg.LastWirelessAddress != "" || !cfg.ClipboardSync {
		t.Fatalf("unexpected default: %+v", cfg)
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
	if *got != *cfg {
		t.Fatalf("roundtrip mismatch: %+v != %+v", got, cfg)
	}
	cfg.ClipboardSync = false
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	got = Load(path, nil)
	if *got != *cfg {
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
