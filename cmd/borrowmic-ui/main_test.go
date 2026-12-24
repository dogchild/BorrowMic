package main

import (
	"os"
	"path/filepath"
	"testing"

	"borrowmic/internal/uibridge"
)

func TestCheckBackendRunning(t *testing.T) {
	dir := t.TempDir()
	bridgePath := filepath.Join(dir, "bin", "ui-bridge.json")

	if err := checkBackendRunning(bridgePath); err == nil {
		t.Fatal("没有日志桥发现文件时应判定后台未运行")
	}

	br, err := uibridge.Start(bridgePath, uibridge.NewHub(10), "test", os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(bridgePath)
	if err != nil {
		br.Close()
		t.Fatal(err)
	}
	if err := checkBackendRunning(bridgePath); err != nil {
		br.Close()
		t.Fatalf("日志桥可用时应判定后台运行：%v", err)
	}
	br.Close()

	// 残留的发现文件指向已停止的后台，必须通过 Ping 失败而不能只看文件存在。
	if err := os.WriteFile(bridgePath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkBackendRunning(bridgePath); err == nil {
		t.Fatal("后台已停止但发现文件残留时应判定后台未运行")
	}
}
