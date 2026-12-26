package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"borrowmic/internal/adb"
	"borrowmic/internal/config"
	"borrowmic/internal/uibridge"
)

// runDeviceJob 是设备会话层的唯一入口：只处理设备连接、落档、SDK 校验与统一重连，
// 不直接启动或停止任何具体功能。
func (m *desktopSessionManager) runDeviceJob(ctx context.Context, job *sessionJob, serverGuard *adbServerJob) uibridge.SessionState {
	if job.kind == "disconnect" {
		if m.rt != nil {
			wctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = m.rt.WaitAllCleanup(wctx)
			cancel()
		}
		// 启动时两项功能都关闭不会初始化专用 ADB server。没有现成的 15037 server 时
		// 不能为一次 adb disconnect 临时拉起无人纳管的 server；直接视为已断开。
		if serverGuard == nil && len(adb.GetAdbServerProcesses(m.paths.Adb, adb.ServerPort)) == 0 {
			if m.con != nil {
				m.con.Info("当前未运行专用 ADB 服务，无需断开无线 ADB 连接。")
			}
			return uibridge.SessionState{State: sessionDisconnected, Message: "已断开所有连接"}
		}
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := adb.DisconnectAll(dctx, m.paths.Adb); err != nil {
			if ctx.Err() == nil {
				m.con.Warn("断开无线 ADB 连接失败：" + err.Error())
			}
		} else if ctx.Err() == nil {
			m.con.Info("已执行 adb disconnect，断开所有无线连接（USB 设备不会因此从 ADB 中消失）。")
		}
		return uibridge.SessionState{State: sessionDisconnected, Message: "已断开所有连接"}
	}

	manual := job.kind == "connect"
	resume := job.kind == "resume"
	hadTarget := false
	defer func() {
		// 手动断开/切换设备，或设备会话自然失败时：先等待功能清理（有界），
		// 再执行用户式的 adb disconnect。自动重连路径不会走到这里。
		if job.disconnectOnCleanup.Load() || (hadTarget && ctx.Err() == nil) {
			if m.rt != nil {
				wctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = m.rt.WaitAllCleanup(wctx)
				cancel()
			}
			dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := adb.DisconnectAll(dctx, m.paths.Adb); err != nil {
				m.con.Warn("断开无线 ADB 连接失败：" + err.Error())
			}
		}
	}()

	failIdle := func(msg string) uibridge.SessionState {
		if m.con != nil {
			m.con.Bad(msg)
		}
		return uibridge.SessionState{State: sessionIdle, Message: msg}
	}
	canceledState := func() uibridge.SessionState {
		return uibridge.SessionState{State: sessionIdle, Message: "已停止"}
	}

	var (
		device        *adb.Device
		info          adb.DeviceInfo
		connectedAddr string
	)
	if manual || resume {
		req := job.req
		if req == nil {
			return failIdle("缺少当前设备信息，无法恢复连接。")
		}
		targetName := requestDisplayName(req)
		if manual {
			m.con.Info(fmt.Sprintf("正在断开所有无线连接并连接：%s……", targetName))
			if err := adb.DisconnectAll(ctx, m.paths.Adb); err != nil {
				if ctx.Err() != nil {
					return canceledState()
				}
				m.con.Warn("清理旧无线连接失败（继续尝试连接目标）：" + err.Error())
			}
		} else {
			m.con.Info(fmt.Sprintf("正在按新功能设置恢复当前设备：%s……", targetName))
		}
		switch req.Connection {
		case "wireless":
			latest := m.loadLatestConfig()
			rec, ok := findSavedWireless(latest, req.DeviceID, req.Address)
			if !ok && resume {
				rec = config.PairedDevice{ID: req.DeviceID, Name: req.DeviceName, Address: req.Address}
				ok = rec.ID != "" || rec.Address != ""
			}
			if !ok {
				return failIdle("未找到已保存的无线设备，请刷新连接页后重试。")
			}
			var err error
			device, info, connectedAddr, err = adb.ConnectSavedWireless(ctx, m.paths.Adb, rec, m.opts.WaitSec, m.con)
			if err != nil {
				if ctx.Err() != nil {
					return canceledState()
				}
				return failIdle("连接失败：" + err.Error())
			}
		case "usb":
			serial := req.Serial
			if serial == "" {
				serial = req.Address
			}
			var err error
			device, info, err = adb.ResolveUSBTarget(ctx, m.paths.Adb, req.DeviceID, serial)
			if err != nil {
				if ctx.Err() != nil {
					return canceledState()
				}
				return failIdle("连接失败：" + err.Error())
			}
		default:
			return failIdle("不支持的连接类型")
		}
	} else {
		workCfg := m.loadLatestConfig()
		var err error
		device, err = adb.ResolveDevice(ctx, m.paths.Adb, m.opts.Mode, m.opts.Serial, m.opts.Address, m.opts.WaitSec, workCfg, m.con)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return canceledState()
			}
			m.con.Warn("未找到可连接的设备：" + err.Error())
			return uibridge.SessionState{State: sessionIdle, Message: err.Error()}
		}
		info = adb.GetDeviceInfo(m.paths.Adb, *device)
		if device.Wireless {
			if adb.IsIPPortSerial(device.Serial) {
				connectedAddr = device.Serial
			} else if adb.IsIPPortSerial(workCfg.LastWirelessAddress) {
				connectedAddr = workCfg.LastWirelessAddress
			}
		}
	}
	if device == nil {
		return failIdle("未获取到设备")
	}
	hadTarget = true
	if ctx.Err() != nil {
		return canceledState()
	}
	if info.Serial == "" {
		info.Serial = device.Serial
		info.Wireless = device.Wireless
	}
	connType := "USB"
	if device.Wireless {
		connType = "无线"
	}
	m.con.Ok(fmt.Sprintf("设备：%s（Android %s，SDK %d）  %s %s", info.Model, info.Release, info.SDK, connType, device.Serial))

	// 先落档再做 SDK 检查：连接一旦成功就必须保存，避免“连接过却没有保存”。
	if err := m.persistDevice(device, info, connectedAddr); err != nil {
		return failIdle("保存已连接设备信息失败：" + err.Error())
	}
	if info.SDK < 30 || info.SDK == 0 {
		return failIdle(fmt.Sprintf("手机 Android SDK=%d（Android %s）；麦克风采集、剪贴板同步与文件互传需要 Android 11（SDK 30）及以上。", info.SDK, info.Release))
	}
	if info.SDK == 30 {
		m.con.Warn("Android 11 启动 scrcpy 时手机必须保持解锁；建议升级到 Android 12+。")
	}

	target := deviceTarget{Device: *device, Info: info, ConnectedAddr: connectedAddr}
	m.emitEvent(sessionEvent{gen: job.gen, kind: "ready", target: &target, req: job.req})

	for {
		select {
		case <-ctx.Done():
			return canceledState()
		case <-job.reconnectCh:
			if serverGuard != nil {
				serverGuard.verify(m.paths, m.con)
			}
			rcfg := m.reconnectConfig(device, connectedAddr)
			reconnected, reconnectedInfo := adb.WaitDeviceReconnect(ctx, m.paths.Adb, *device, info, m.opts.ReconnectSec, rcfg, m.con, func(rctx context.Context) bool {
				if serverGuard == nil {
					return false
				}
				return serverGuard.restart(rctx, m.paths, m.con)
			})
			if ctx.Err() != nil {
				return canceledState()
			}
			if reconnected == nil {
				msg := fmt.Sprintf("等待 %d 秒后设备仍未重新连接。", m.opts.ReconnectSec)
				m.con.Bad(msg)
				m.con.Plain("  • 无线：确认手机“无线调试”仍开启、手机与电脑在同一 Wi-Fi；端口变化时可在设置页「连接」重新填写连接地址，或运行 .\\BorrowMic.exe -Pair 只填新的连接端口（通常无需重新配对）。")
				m.con.Plain("  • 有线：确认数据线仍连接，手机已解锁并允许 USB 调试。")
				return uibridge.SessionState{State: sessionIdle, Message: msg}
			}
			device = reconnected
			info = reconnectedInfo
			if device.Wireless && adb.IsIPPortSerial(rcfg.LastWirelessAddress) {
				connectedAddr = rcfg.LastWirelessAddress
			}
			if err := m.persistDevice(device, info, connectedAddr); err != nil {
				return failIdle("保存重连后的设备信息失败：" + err.Error())
			}
			if info.SDK < 30 || info.SDK == 0 {
				return failIdle(fmt.Sprintf("重连后的设备 Android SDK=%d（Android %s）；麦克风采集、剪贴板同步与文件互传需要 Android 11（SDK 30）及以上。", info.SDK, info.Release))
			}
			if info.SDK == 30 {
				m.con.Warn("Android 11 启动 scrcpy 时手机必须保持解锁；建议升级到 Android 12+。")
			}
			m.con.Ok(fmt.Sprintf("设备已重新连接：%s，继续运行。", device.Serial))
			target = deviceTarget{Device: *device, Info: info, ConnectedAddr: connectedAddr}
			m.emitEvent(sessionEvent{gen: job.gen, kind: "ready", target: &target, req: job.req})
		}
	}
}
