package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"borrowmic/internal/adb"
	"borrowmic/internal/audio"
	"borrowmic/internal/cli"
	"borrowmic/internal/config"
	"borrowmic/internal/console"
	"borrowmic/internal/scrcpy"
	"borrowmic/internal/session"
)

const Version = "2.2.2"

// saveRuntimeFunc 持久化运行时连接信息：Last* 字段与无线设备存档（USB 不入档）。
type saveRuntimeFunc func(c *config.Config, dev *adb.Device, info adb.DeviceInfo) error

// saveConnectedDevice 更新运行时连接字段并立即持久化；无线设备同时写入已保存手机存档。
// 连接一旦成功就调用，不等待后续 SDK/虚拟声卡检查，避免“连接过却没有保存”。
func saveConnectedDevice(cfg *config.Config, device *adb.Device, info adb.DeviceInfo, save saveRuntimeFunc) error {
	if device == nil {
		return nil
	}
	cfg.LastSerial = device.Serial
	if device.Wireless {
		cfg.LastMode = "Wireless"
	} else {
		cfg.LastMode = "Usb"
	}
	// 只把 IP:端口 形式写入 LastWirelessAddress；mDNS 自动连接的序列号（adb-xxx._adb-tls-connect._tcp）不能用于 adb connect
	if device.Wireless && adb.IsIPPortSerial(device.Serial) {
		cfg.LastWirelessAddress = device.Serial
	}
	return save(cfg, device, info)
}

// Run 是 BorrowMic 主程序入口：无参数默认走无窗口桌面模式，显式参数保留命令行行为。
func Run(opts *cli.Options, root string) int {
	if cli.IsDesktop(opts) {
		return runDesktop(opts, root, opts.Tray)
	}
	con := console.New()
	return runWithConsole(opts, root, con)
}

func runWithConsole(opts *cli.Options, root string, con *console.Console) (exitCode int) {
	defer func() {
		if opts.PauseOnError && exitCode != 0 {
			con.Plain("")
			con.Color("按 Enter 键关闭窗口……", console.AttrYellow)
			_, _ = con.ReadLine("")
		}
	}()

	adb.SetEnv(adb.ServerPort)
	paths := ResolvePaths(root)
	if opts.Status {
		return showStatus(paths, con)
	}
	cfg := config.Load(paths.Config, con)
	updateConfig := func(mutate func(*config.Config)) error {
		return config.Update(paths.Config, func(c *config.Config) error {
			mutate(c)
			return nil
		})
	}
	saveProbe := func(c *config.Config) error {
		return config.Update(paths.Config, func(latest *config.Config) error {
			latest.VirtualPair = c.VirtualPair
			latest.ProbePassed = c.ProbePassed
			latest.ProbeAt = c.ProbeAt
			return nil
		})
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

	if opts.Pair {
		if _, err := os.Stat(paths.Adb); err != nil {
			con.Bad("缺少 " + paths.Adb)
			return 1
		}
		if err := adb.InvokeWirelessPair(paths.Adb, updateConfig, con); err != nil {
			con.Bad(err.Error())
			return 1
		}
		return 0
	}
	if opts.RestoreAudio {
		lock, err := session.EnterLock(paths.Lock)
		if err != nil {
			con.Bad(err.Error())
			return 1
		}
		defer session.Release(lock)
		stopStaleScrcpyProcesses(paths, con)
		did, err := audio.RestoreAudioDefaults(paths.AudioState, false, con)
		if err != nil {
			con.Bad(err.Error())
			return 1
		}
		if !did {
			con.Plain("没有发现需要恢复的音频设备备份。")
		}
		return 0
	}
	if opts.Probe {
		lock, err := session.EnterLock(paths.Lock)
		if err != nil {
			con.Bad(err.Error())
			return 1
		}
		defer session.Release(lock)
		probeCtx, stopProbe := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stopProbe()
		if _, err := audio.InvokeProbe(probeCtx, cfg, saveProbe, con); err != nil {
			if errors.Is(err, context.Canceled) || probeCtx.Err() != nil {
				return 0
			}
			con.Bad(err.Error())
			return 1
		}
		return 0
	}
	runClipboardBranch := func() int {
		clipCtx, stopClip := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stopClip()
		code := runClipboardOnly(clipCtx, opts, paths, cfg, saveRuntime, con)
		stopClip()
		if code == 0 {
			con.Plain("")
			con.Color("已停止。", console.AttrCyan)
		}
		return code
	}
	if opts.Clipboard {
		return runClipboardBranch()
	}
	if !cfg.MicEnabled {
		if cfg.ClipboardSync && !opts.NoClipboard {
			con.Color("设置中已关闭麦克风功能：本次仅运行剪贴板同步。", console.AttrDarkGray)
			return runClipboardBranch()
		}
		if cfg.FileTransfer {
			con.Title("借麦")
			con.Plain("设置中已开启文件互传：请使用桌面模式（无参数启动或从托盘打开“借麦设置”）进行文件互传。")
			return 0
		}
		con.Title("借麦")
		con.Plain("所有功能均已在设置中关闭。")
		con.Plain("请从系统托盘打开“借麦设置”，至少开启一项功能后再启动 BorrowMic.exe。")
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	exitCode = runMain(ctx, opts, paths, cfg, saveRuntime, con)
	stop()
	if exitCode == 0 {
		con.Plain("")
		con.Color("已停止。", console.AttrCyan)
	}
	return exitCode
}

func runMain(ctx context.Context, opts *cli.Options, paths Paths, cfg *config.Config, save saveRuntimeFunc, con *console.Console) (exitCode int) {
	lockTaken := false
	var lock *session.Lock
	var serverGuard *adbServerJob

	defer func() {
		if !lockTaken {
			return
		}
		if _, err := os.Stat(paths.AudioState); err == nil {
			if _, err := audio.RestoreAudioDefaults(paths.AudioState, false, con); err != nil {
				con.Bad(err.Error())
				if exitCode == 0 {
					exitCode = 1
				}
			}
		}
		// 关闭独立 Job，结束本工具的 15037 专用 ADB server（正常退出与强关都不残留）。
		if serverGuard != nil {
			serverGuard.close()
		}
		session.Release(lock)
	}()

	fail := func(msg string) int {
		con.Bad(msg)
		return 1
	}

	if _, err := os.Stat(paths.Adb); err != nil {
		return fail("缺少 " + paths.Adb)
	}
	if _, err := os.Stat(paths.Scrcpy); err != nil {
		return fail("缺少 " + paths.Scrcpy)
	}
	if opts.ScreenOff && opts.KeepAwake {
		return fail("不能同时使用 -ScreenOff 和 -KeepAwake：前者熄屏，后者保持屏幕点亮。")
	}

	var err error
	lock, err = session.EnterLock(paths.Lock)
	if err != nil {
		return fail(err.Error())
	}
	lockTaken = true
	_ = lock

	// 清理上次异常退出（如直接关闭窗口强杀）残留的本项目 scrcpy 进程，再恢复残留备份的默认录音设备
	stopStaleScrcpyProcesses(paths, con)
	if _, err := os.Stat(paths.AudioState); err == nil {
		con.Warn("检测到上次异常退出留下的音频设备备份，先恢复默认设备……")
		if _, err := audio.RestoreAudioDefaults(paths.AudioState, true, con); err != nil {
			con.Bad(err.Error())
			return 1
		}
	}

	con.Title("借麦：连接手机")
	printAdbReady := func() {
		con.Color(fmt.Sprintf("  已按“禁止 mDNS 自动重连”模式准备好本工具专用 ADB 服务（端口 %d，不影响其他 ADB 工具和手机上的“无线调试”开关）；它随本程序退出自动结束。", adb.ServerPort), console.AttrDarkGray)
	}
	serverGuard = &adbServerJob{}
	if guard, jobErr := newAdbServerJob(); jobErr != nil {
		con.Warn("无法创建 ADB 服务退出清理 Job（" + jobErr.Error() + "）；正常退出时会显式结束专用 ADB 服务，但强关时可能无法自动结束。")
	} else {
		serverGuard = guard
	}
	ready, restarted := serverGuard.start(paths, con)
	if ready && restarted && serverGuard.protected() {
		printAdbReady()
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
	// 先落档再做 SDK/虚拟声卡检查：即使后续无法启动采音，这台无线手机也已经保存。
	if err := saveConnectedDevice(cfg, device, info, save); err != nil {
		return fail(err.Error())
	}
	if info.SDK < 30 || info.SDK == 0 {
		return fail(fmt.Sprintf("手机 Android SDK=%d（Android %s）；scrcpy 麦克风采集需要 Android 11（SDK 30）及以上。", info.SDK, info.Release))
	}
	if info.SDK == 30 {
		con.Warn("Android 11 启动 scrcpy 时手机必须保持解锁；建议升级到 Android 12+。")
	}

	virtualPair := audio.FindVirtualPair(cfg.VirtualPair)
	if virtualPair == nil {
		return fail(audio.VirtualPairMissingMessage)
	}

	con.Ok(fmt.Sprintf("虚拟声卡：%s（输出端 '%s' / 录音端 '%s'）", virtualPair.Label, virtualPair.Render.Name, virtualPair.Capture.Name))
	appRouteRenderID := ""
	if !opts.NoSwitchDefault {
		if err := audio.SwitchAudioToVirtual(*virtualPair, paths.AudioState); err != nil {
			return fail(err.Error())
		}
		appRouteRenderID = virtualPair.Render.ID
		con.Ok("已临时把系统默认录音（麦克风）切到虚拟声卡（默认播放/扬声器保持不变，退出时自动恢复）。")
		con.Color("  scrcpy 的声音会按应用单独路由到虚拟声卡输出端，不会改动系统默认播放设备。", console.AttrDarkGray)
	} else {
		con.Warn("已指定 -NoSwitchDefault：不修改默认录音设备，也不自动设置 scrcpy.exe 的按应用输出路由。")
		con.Color("  请确认 Windows“应用音量和设备偏好”里 scrcpy.exe 的输出是虚拟声卡，且会议软件麦克风选择虚拟录音端。", console.AttrDarkGray)
	}

	stopHint := "按 Ctrl+C 停止"
	if con.IsDesktopMode() {
		stopHint = "右键托盘图标选择“退出”"
	}
	con.Plain("")
	con.Color("────────────────────────────────────────────────────────────", console.AttrDarkGray)
	con.Color("  借麦运行中。"+stopHint+"，退出后会自动恢复默认录音（麦克风）设备。", console.AttrGreen)
	con.Color(fmt.Sprintf("  会议/录音软件里的麦克风请选择：“%s”", virtualPair.Dshow), console.AttrGreen)
	con.Color("  建议戴耳机，避免电脑扬声器声音进入手机麦克风造成回声。", console.AttrDarkGray)
	con.Color("────────────────────────────────────────────────────────────", console.AttrDarkGray)
	con.Plain("")

	clipRunner := &clipboardRunner{
		con:     con,
		paths:   paths,
		enabled: cfg.ClipboardSync && !opts.NoClipboard,
	}
	if opts.NoClipboard {
		con.Color("  已指定 -NoClipboard：本次不启动剪贴板同步。", console.AttrDarkGray)
	} else if !cfg.ClipboardSync {
		con.Color("  配置文件 ClipboardSync=false：本次不启动剪贴板同步。", console.AttrDarkGray)
	} else {
		con.Color("  剪贴板同步：随借麦自动启动（仅在手机亮屏并解锁时双向同步；可用 -NoClipboard 关闭）。", console.AttrDarkGray)
	}
	defer clipRunner.stop()
	clipRunner.start(ctx, device.Serial)

	for {
		if serverGuard != nil {
			serverGuard.verify(paths, con)
		}
		scOpts := scrcpy.Options{
			ScrcpyPath:    paths.Scrcpy,
			ScrcpyDir:     paths.ScrcpyDir,
			Serial:        device.Serial,
			Source:        opts.Source,
			Codec:         opts.Codec,
			BitRate:       opts.BitRate,
			BufferMs:      opts.BufferMs,
			ScreenOff:     opts.ScreenOff,
			KeepAwake:     opts.KeepAwake,
			RouteRenderID: appRouteRenderID,
			Stop:          ctx.Done(),
		}
		code, stopped, runErr := scrcpy.RunOnce(scOpts, con)
		if runErr != nil {
			return fail("启动 scrcpy 失败：" + runErr.Error())
		}
		if stopped {
			return 0
		}
		// 退出码 2 = 设备连接断开（adb 掉线 / 设备端 adbd 重启）。
		// 小米 HyperOS 等系统在锁屏 / 解锁时会重启 adbd，导致一次短暂断开；这里等设备回来后自动重启采音。
		if code == 2 && opts.ReconnectSec > 0 {
			clipRunner.stop()
			con.Warn("与手机的连接已断开（scrcpy 退出码 2）。")
			con.Plain("  小米 HyperOS 等系统在锁屏 / 解锁时会重启 adbd，ADB 会短暂断开一下；不是麦克风异常。")
			waitStopHint := "按 Ctrl+C 停止"
			if con.IsDesktopMode() {
				waitStopHint = "可从托盘退出停止"
			}
			con.Color(fmt.Sprintf("  正在等待设备重连并自动恢复采音（最多 %d 秒，%s）……", opts.ReconnectSec, waitStopHint), console.AttrYellow)
			reconnected, reconnectedInfo := adb.WaitDeviceReconnect(ctx, paths.Adb, *device, info, opts.ReconnectSec, cfg, con, func(rctx context.Context) bool {
				if serverGuard == nil {
					return false
				}
				return serverGuard.restart(rctx, paths, con)
			})
			if ctx.Err() != nil {
				return 0
			}
			if reconnected != nil {
				device = reconnected
				info = reconnectedInfo
				if err := saveConnectedDevice(cfg, device, info, save); err != nil {
					return fail(err.Error())
				}
				if info.SDK < 30 || info.SDK == 0 {
					return fail(fmt.Sprintf("重连后的设备 Android SDK=%d（Android %s）；scrcpy 麦克风采集需要 Android 11（SDK 30）及以上。", info.SDK, info.Release))
				}
				if info.SDK == 30 {
					con.Warn("Android 11 启动 scrcpy 时手机必须保持解锁；建议升级到 Android 12+。")
				}
				con.Ok(fmt.Sprintf("设备已重新连接：%s，继续采音。", device.Serial))
				clipRunner.start(ctx, device.Serial)
				continue
			}
			con.Bad(fmt.Sprintf("等待 %d 秒后设备仍未重新连接。", opts.ReconnectSec))
			con.Plain("  • 无线：确认手机“无线调试”仍开启、手机与电脑在同一 Wi-Fi；端口变化时可在设置页「连接」重新填写连接地址，或运行 .\\BorrowMic.exe -Pair 只填新的连接端口（通常无需重新配对）。")
			con.Plain("  • 有线：确认数据线仍连接，手机已解锁并允许 USB 调试。")
			con.Plain("  • 不需要自动重连可加参数 -ReconnectSec 0。")
			code = 2
		} else if code != 0 {
			// 保留退出码用于错误提示
		}
		if code != 0 {
			con.Bad(fmt.Sprintf("scrcpy 退出码：%d", code))
			con.Plain("常见原因：")
			con.Plain("  • 手机未解锁（Android 11 必须在启动时解锁）")
			con.Plain("  • 手机上其他应用占用了麦克风（通话、录音、语音助手等）")
			con.Plain("  • 部分厂商系统（如小米）拦截了后台/ADB 采音（尝试 -Source mic-voice-communication，或在开发者选项里允许“USB 调试（安全设置）”）")
			con.Plain("  • 无线/有线 ADB 掉线：默认会自动等待重连（-ReconnectSec），也可重新运行脚本")
			return code
		}
		return 0
	}
}
