package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"borrowmic/internal/adb"
	"borrowmic/internal/cli"
	"borrowmic/internal/clipbridge"
	"borrowmic/internal/config"
	"borrowmic/internal/console"
	"borrowmic/internal/session"
	"borrowmic/internal/winclip"
)

// clipboardServerPath 返回随仓库提供的 scrcpy-server（剪贴板实例与主采音实例共用同一二进制文件）。
func clipboardServerPath(p Paths) string {
	return filepath.Join(p.ScrcpyDir, "scrcpy-server")
}

func clipboardReporter(con *console.Console) clipbridge.Reporter {
	return clipbridge.Reporter{
		Info: func(text string) {
			con.Ok("剪贴板：" + text)
		},
		Warn: func(text string) {
			con.Warn("剪贴板：" + text)
		},
		Event: func(ev clipbridge.Event) {
			dir := "电脑 → 手机"
			if ev.Direction == clipbridge.FromPhone {
				dir = "手机 → 电脑"
			}
			suffix := ""
			if ev.Truncated {
				suffix = "，内容超过 256 KB 已截断"
			}
			con.Color(fmt.Sprintf("  [剪贴板] %s（%d 字%s）", dir, ev.Chars, suffix), console.AttrDarkGray)
		},
	}
}

// clipboardRunner 管理随主采音会话生命周期运行的剪贴板同步。
type clipboardRunner struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	con     *console.Console
	paths   Paths
	enabled bool
}

func (r *clipboardRunner) start(parent context.Context, serial string) {
	r.stop()
	if !r.enabled {
		return
	}
	serverPath := clipboardServerPath(r.paths)
	if _, err := os.Stat(serverPath); err != nil {
		r.con.Warn("剪贴板同步未启动：缺少 " + serverPath + "（不影响采音）")
		return
	}
	ctx, cancel := context.WithCancel(parent)
	r.mu.Lock()
	r.cancel = cancel
	r.mu.Unlock()

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		rep := clipboardReporter(r.con)
		fastFailures := 0
		for {
			started := time.Now()
			err := clipbridge.Run(ctx, clipbridge.Options{
				AdbPath:    r.paths.Adb,
				AdbDir:     r.paths.ScrcpyDir,
				ScrcpyPath: r.paths.Scrcpy,
				Serial:     serial,
				ServerPath: serverPath,
			}, winclip.System{}, rep)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				r.con.Warn("剪贴板同步已停止：" + err.Error() + "（不影响采音，稍后自动重试）")
			}
			if time.Since(started) < 5*time.Second {
				fastFailures++
			} else {
				fastFailures = 0
			}
			if fastFailures >= 3 {
				r.con.Warn("剪贴板同步连续多次启动失败，本次会话不再重试（不影响采音；可重启借麦或使用 -Clipboard 单独排查）。")
				return
			}
			select {
			case <-time.After(3 * time.Second):
			case <-ctx.Done():
				return
			}
		}
	}()
}

func (r *clipboardRunner) stop() {
	r.mu.Lock()
	cancel := r.cancel
	r.cancel = nil
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.wg.Wait()
}

// runClipboardOnly 对应 -Clipboard：不采集麦克风，仅常驻运行剪贴板双向同步。
func runClipboardOnly(ctx context.Context, opts *cli.Options, paths Paths, cfg *config.Config, save func(*config.Config) error, con *console.Console) int {
	fail := func(msg string) int {
		con.Bad(msg)
		return 1
	}
	if _, err := os.Stat(paths.Adb); err != nil {
		return fail("缺少 " + paths.Adb)
	}
	serverPath := clipboardServerPath(paths)
	if _, err := os.Stat(serverPath); err != nil {
		return fail("缺少 " + serverPath)
	}

	var err error
	lock, err := session.EnterLock(paths.Lock)
	if err != nil {
		return fail(err.Error())
	}
	defer session.Release(lock)
	stopStaleScrcpyProcesses(paths, con)

	con.Title("借麦：剪贴板同步")
	printAdbReady := func() {
		con.Color(fmt.Sprintf("  已按“禁止 mDNS 自动重连”模式准备好本工具专用 ADB 服务（端口 %d，不影响其他 ADB 工具）；它随本程序退出自动结束。", adb.ServerPort), console.AttrDarkGray)
	}
	serverGuard := &adbServerJob{}
	if guard, jobErr := newAdbServerJob(); jobErr != nil {
		con.Warn("无法创建 ADB 服务退出清理 Job（" + jobErr.Error() + "）；正常退出时会显式结束专用 ADB 服务，但强关时可能无法自动结束。")
	} else {
		serverGuard = guard
	}
	defer serverGuard.close()
	_, restarted := serverGuard.start(paths, con)
	if restarted && serverGuard.protected() {
		printAdbReady()
	}

	rep := clipboardReporter(con)
	fastFailures := 0
	for {
		if ctx.Err() != nil {
			return 0
		}
		if serverGuard != nil {
			serverGuard.verify(paths, con)
		}
		device, err := adb.ResolveDevice(ctx, paths.Adb, opts.Mode, opts.Serial, opts.Address, opts.WaitSec, cfg, con)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return 0
			}
			return fail(err.Error())
		}
		info := adb.GetDeviceInfo(paths.Adb, *device)
		connType := "USB"
		if device.Wireless {
			connType = "无线"
		}
		con.Ok(fmt.Sprintf("设备：%s（Android %s，SDK %d）  %s %s", info.Model, info.Release, info.SDK, connType, device.Serial))
		if info.SDK < 30 || info.SDK == 0 {
			return fail(fmt.Sprintf("手机 Android SDK=%d（Android %s）；剪贴板同步需要 Android 11（SDK 30）及以上。", info.SDK, info.Release))
		}

		cfg.LastSerial = device.Serial
		if device.Wireless {
			cfg.LastMode = "Wireless"
		} else {
			cfg.LastMode = "Usb"
		}
		if device.Wireless && adb.IsIPPortSerial(device.Serial) {
			cfg.LastWirelessAddress = device.Serial
		}
		if err := save(cfg); err != nil {
			return fail(err.Error())
		}

		con.Plain("  剪贴板同步运行中：手机解锁亮屏时，在手机或电脑上复制文字会自动同步到另一端（锁屏/息屏时 Android 禁止读取手机剪贴板，手机 → 电脑不会同步）。按 Ctrl+C 停止。")
		con.Plain("")

		started := time.Now()
		err = clipbridge.Run(ctx, clipbridge.Options{
			AdbPath:    paths.Adb,
			AdbDir:     paths.ScrcpyDir,
			ScrcpyPath: paths.Scrcpy,
			Serial:     device.Serial,
			ServerPath: serverPath,
		}, winclip.System{}, rep)
		if ctx.Err() != nil {
			return 0
		}
		if err == nil {
			return 0
		}
		con.Warn("剪贴板同步已中断：" + err.Error())
		if opts.ReconnectSec <= 0 {
			return 1
		}
		if time.Since(started) < 2*time.Second {
			fastFailures++
		} else {
			fastFailures = 0
		}
		if fastFailures >= 3 {
			con.Bad("连续多次启动剪贴板同步失败，已停止。")
			return 1
		}
		con.Color(fmt.Sprintf("  2 秒后尝试恢复（最多等待设备重连 %d 秒，按 Ctrl+C 停止）……", opts.ReconnectSec), console.AttrYellow)
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return 0
		}
		if serverGuard != nil {
			serverGuard.verify(paths, con)
		}
		reconnected := adb.WaitDeviceReconnect(ctx, paths.Adb, *device, info, opts.ReconnectSec, cfg, con)
		if ctx.Err() != nil {
			return 0
		}
		if reconnected == nil {
			con.Bad(fmt.Sprintf("等待 %d 秒后设备仍未重新连接。", opts.ReconnectSec))
			return 1
		}
		reconnectedInfo := adb.GetDeviceInfo(paths.Adb, *reconnected)
		if reconnectedInfo.SDK < 30 || reconnectedInfo.SDK == 0 {
			return fail(fmt.Sprintf("重连后的设备 Android SDK=%d（Android %s）；剪贴板同步需要 Android 11（SDK 30）及以上。", reconnectedInfo.SDK, reconnectedInfo.Release))
		}
		device = reconnected
		info = reconnectedInfo
		con.Ok(fmt.Sprintf("设备已重新连接：%s，继续剪贴板同步。", device.Serial))
	}
}
