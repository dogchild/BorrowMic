package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"borrowmic/internal/adb"
	"borrowmic/internal/cli"
	"borrowmic/internal/config"
	"borrowmic/internal/console"
	"borrowmic/internal/tray"
	"borrowmic/internal/uibridge"
)

const uiExeName = "BorrowMicUI.exe"

var (
	procGetConsoleWindow      = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")
	procGetConsoleProcessList = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleProcessList")
	procShowWindow            = windows.NewLazySystemDLL("user32.dll").NewProc("ShowWindow")
)

const swHide = 0

// hideOwnConsoleWindow 仅在当前进程独占控制台（资源管理器双击启动）时隐藏控制台窗口。
// 从已有终端（cmd/PowerShell）启动时控制台属于父进程，不隐藏，避免把用户终端一起藏掉。
func hideOwnConsoleWindow() {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		return
	}
	var pids [2]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), 2)
	if n == 1 {
		procShowWindow.Call(hwnd, swHide)
	}
}

// runDesktop 是默认桌面模式：无控制台窗口的纯 Go 常驻后台 + 托盘 + 按需拉起的设置页。
func runDesktop(opts *cli.Options, root string, forceTray bool) int {
	uiPath := filepath.Join(root, uiExeName)
	inst, already, err := tray.AcquireInstance()
	if err != nil {
		return 1
	}
	if already {
		inst.Close()
		if !forceTray {
			tray.OpenUI(uiPath)
		}
		return 0
	}
	defer inst.Close()
	hideOwnConsoleWindow()

	hub := uibridge.NewHub(2000)
	con := console.NewLogOnly(hub.Add)
	adb.SetEnv(adb.ServerPort)
	paths := ResolvePaths(root)
	bridge, bridgeErr := uibridge.Start(paths.Bridge, hub, Version, os.Getpid())
	if bridgeErr != nil {
		con.Warn("日志服务启动失败：" + bridgeErr.Error())
	}
	var closeOnce sync.Once
	closeBridge := func() {
		closeOnce.Do(func() {
			if bridge != nil {
				bridge.Close()
			}
		})
	}
	defer closeBridge()

	con.Title("借麦后台")
	con.Info(fmt.Sprintf("借麦后台已启动（版本 %s，PID %d）。关闭设置窗口不会退出后台，退出请右键托盘图标选择“退出”。", Version, os.Getpid()))
	cfg := config.Load(paths.Config, con)
	// 兼容旧版配置：先补写 LastWirelessAddress/LastSerial 对应的已保存无线手机，再启动后台和设置页。
	if adb.EnsureLegacyWirelessSaved(cfg) {
		if err := config.Update(paths.Config, func(latest *config.Config) error {
			adb.EnsureLegacyWirelessSaved(latest)
			return nil
		}); err != nil {
			con.Warn("补写旧版已保存无线手机失败：" + err.Error())
		} else {
			cfg = config.Load(paths.Config, con)
		}
	}
	saveRuntime := func(c *config.Config, dev *adb.Device, info adb.DeviceInfo) error {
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

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runDesktopRuntime(ctx, opts, paths, cfg, saveRuntime, con)
	}()

	// 清理顺序：取消后台 → 等待恢复默认录音/关闭 ADB server/释放会话锁 → 删除日志桥发现文件。
	cleanup := func() {
		cancel()
		<-done
		closeBridge()
	}
	defer cleanup()

	if !forceTray && !cfg.StartInTray {
		tray.OpenUI(uiPath)
	} else if !forceTray {
		con.Info("配置为启动时直接驻留托盘：双击托盘图标可打开设置。")
	}
	if err := tray.Run(uiPath, cleanup); err != nil {
		con.Bad("托盘运行失败：" + err.Error())
		return 1
	}
	con.Info("借麦已退出。")
	return 0
}

func runDesktopRuntime(ctx context.Context, opts *cli.Options, paths Paths, cfg *config.Config, save saveRuntimeFunc, con *console.Console) {
	if !cfg.MicEnabled {
		if cfg.ClipboardSync && !opts.NoClipboard {
			con.Color("设置中已关闭麦克风功能：本次仅运行剪贴板同步。", console.AttrDarkGray)
			code := runClipboardOnly(ctx, opts, paths, cfg, save, con)
			if ctx.Err() == nil {
				if code != 0 {
					con.Bad(fmt.Sprintf("剪贴板后台异常退出（代码 %d），请查看上方日志或托盘退出后重启。", code))
				} else {
					con.Info("剪贴板同步已停止。")
				}
			}
			return
		}
		con.Info("所有功能均已关闭（麦克风、剪贴板同步）。请在设置页开启至少一项功能，然后退出并重新启动借麦。")
		return
	}
	code := runMain(ctx, opts, paths, cfg, save, con)
	if ctx.Err() == nil && code != 0 {
		con.Bad(fmt.Sprintf("采音后台异常退出（代码 %d），请查看上方日志，或从托盘退出后重新启动借麦。", code))
	}
}
