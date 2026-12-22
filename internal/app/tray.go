package app

import (
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"

	"borrowmic/internal/tray"
)

const uiExeName = "BorrowMicUI.exe"

// ensureTray 在主程序运行时顺带拉起托盘进程（若托盘已在运行或设置界面程序不存在则跳过）。
func ensureTray(root string) {
	if os.Getenv("BORROWMIC_NO_TRAY") == "1" {
		return
	}
	if _, err := os.Stat(filepath.Join(root, uiExeName)); err != nil {
		return
	}
	if tray.MutexExists() {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "-Tray")
	cmd.Dir = root
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		return
	}
	_ = cmd.Process.Release()
}

func runTray(root string) int {
	if err := tray.Run(filepath.Join(root, uiExeName)); err != nil {
		return 1
	}
	return 0
}
