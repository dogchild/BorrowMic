package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"borrowmic/internal/adb"
	"borrowmic/internal/audio"
	"borrowmic/internal/config"
	"borrowmic/internal/console"
	"borrowmic/internal/session"
	"borrowmic/internal/win"
)

func firstLineOutput(exe string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

func snapshotAdbServerProcs(adbPath string) map[string]bool {
	out := map[string]bool{}
	for _, s := range adb.GetAdbServerProcesses(adbPath, adb.ServerPort) {
		out[fmt.Sprintf("%d:%d", s.ID, s.StartTimeUtcTicks)] = true
	}
	return out
}

// cleanupStatusTempAdbServer 只清理 -Status 查询过程中新拉起的 15037 专用 ADB server。
// 原本已有 server 或原本就有活动会话时不碰，避免影响正在运行的 BorrowMic / 其他使用该专用端口的工具。
func cleanupStatusTempAdbServer(p Paths, lockWasActive bool, before map[string]bool, con *console.Console) {
	if lockWasActive || len(before) > 0 {
		return
	}
	// 查询期间若有主实例启动，不结束它正在使用的 server。
	if session.InspectLock(p.Lock).Active {
		return
	}
	var killed, failed []string
	for _, s := range adb.GetAdbServerProcesses(p.Adb, adb.ServerPort) {
		key := fmt.Sprintf("%d:%d", s.ID, s.StartTimeUtcTicks)
		if before[key] {
			continue
		}
		if !win.IsProcessAlive(uint32(s.ID)) {
			continue
		}
		if err := win.TerminatePID(uint32(s.ID)); err != nil {
			failed = append(failed, fmt.Sprintf("PID %d：%v", s.ID, err))
			continue
		}
		if !waitProcessExit(uint32(s.ID), time.Second) {
			failed = append(failed, fmt.Sprintf("PID %d：等待退出超时", s.ID))
			continue
		}
		killed = append(killed, fmt.Sprintf("%d", s.ID))
	}
	if len(killed) > 0 && con != nil {
		con.Color(fmt.Sprintf("  已清理本次 -Status 查询临时拉起的专用 ADB server（PID %s）。", strings.Join(killed, ", ")), console.AttrDarkGray)
	}
	if len(failed) > 0 && con != nil {
		con.Warn(fmt.Sprintf("  未能清理本次 -Status 查询临时拉起的专用 ADB server（%s）；它可能继续驻留。", strings.Join(failed, "；")))
	}
}

func showStatus(p Paths, con *console.Console) int {
	con.Title("借麦运行状态")
	exitCode := 0
	cfg, cfgErr := config.LoadReadOnly(p.Config, con)
	if cfgErr != nil {
		exitCode = 1
	}
	con.Plain("项目目录：" + p.Root)
	if _, err := os.Stat(p.Scrcpy); err == nil {
		con.Plain("scrcpy：" + firstLineOutput(p.Scrcpy, "--version"))
	} else {
		con.Bad("未找到 " + p.Scrcpy)
		exitCode = 1
	}
	adbOK := false
	lockWasActive := session.InspectLock(p.Lock).Active
	var serversBefore map[string]bool
	if _, err := os.Stat(p.Adb); err == nil {
		adbOK = true
		serversBefore = snapshotAdbServerProcs(p.Adb)
		con.Plain("adb：" + firstLineOutput(p.Adb, "version"))
	} else {
		con.Bad("未找到 " + p.Adb)
		exitCode = 1
	}

	con.Plain("")
	con.Plain("【音频设备（在线）】")
	renders := audio.GetAudioEndpoints("Render")
	captures := audio.GetAudioEndpoints("Capture")
	for _, ep := range renders {
		con.Plain(fmt.Sprintf("  %-7s %s", "Render", ep.Name))
		con.Color(fmt.Sprintf("          %s", ep.ID), console.AttrDarkGray)
	}
	for _, ep := range captures {
		con.Plain(fmt.Sprintf("  %-7s %s", "Capture", ep.Name))
		con.Color(fmt.Sprintf("          %s", ep.ID), console.AttrDarkGray)
	}
	pairs := audio.GetVirtualPairs()
	con.Plain("")
	var preferred *audio.Pair
	if len(pairs) > 0 {
		for _, pair := range pairs {
			con.Plain(fmt.Sprintf("可用虚拟声卡：%s（%s） 播放端='%s' 录音端='%s'", pair.Key, pair.Label, pair.Render.Name, pair.Capture.Name))
		}
		preferred = audio.FindVirtualPair(cfg.VirtualPair)
		if preferred != nil {
			con.Color(fmt.Sprintf("当前优先：%s", preferred.Label), console.AttrGreen)
		}
	} else {
		con.Bad(audio.VirtualPairMissingMessage)
		exitCode = 1
	}
	if cfg.ProbePassed {
		con.Plain(fmt.Sprintf("回环探测：已通过（%s）", cfg.ProbeAt))
	} else {
		con.Plain(`回环探测：未做（运行 .\BorrowMic.exe -Probe）`)
	}

	rid, _ := audio.GetDefaultRenderID(0)
	cid, _ := audio.GetDefaultCaptureID(0)
	rName := ""
	for _, ep := range renders {
		if ep.ID == rid {
			rName = ep.Name
			break
		}
	}
	cName := ""
	for _, ep := range captures {
		if ep.ID == cid {
			cName = ep.Name
			break
		}
	}
	con.Plain("")
	con.Plain("【当前默认音频设备】")
	con.Plain(fmt.Sprintf("  默认播放：%s  (%s)", rName, rid))
	con.Plain(fmt.Sprintf("  默认录音：%s  (%s)", cName, cid))
	if _, err := os.Stat(p.AudioState); err == nil {
		if session.InspectLock(p.Lock).Active {
			con.Color("  系统默认录音已切到虚拟声卡（会话运行中，退出时会自动恢复；备份：bin\\audio-state.json）", console.AttrDarkGray)
		} else {
			con.Warn(`存在上次运行留下的音频设备备份（上次可能异常退出）；运行 .\BorrowMic.exe -RestoreAudio 可恢复。`)
		}
	}

	con.Plain("")
	con.Plain("【ADB 设备】")
	if !adbOK {
		con.Bad("未找到 " + p.Adb)
	} else {
		devices := adb.GetDevices(p.Adb)
		if len(devices) == 0 {
			con.Plain("  无（USB 未连接或手机未开启 USB 调试 / 无线调试未连接）")
		} else {
			for _, d := range devices {
				con.Plain(fmt.Sprintf("  %s  %s  %s", d.Serial, d.State, d.Info))
			}
		}
	}

	con.Plain("")
	con.Plain("【运行诊断】")
	con.Plain(fmt.Sprintf("  ADB 专用端口：%d（ANDROID_ADB_SERVER_PORT，仅本工具使用，不影响其他 ADB 工具）", adb.ServerPort))
	lock := session.InspectLock(p.Lock)
	if !lock.Exists {
		con.Plain("  会话锁：无（当前没有运行中的借麦）")
	} else if lock.Active {
		con.Color(fmt.Sprintf("  会话锁：运行中（PID %d）", lock.PID), console.AttrGreen)
	} else {
		detail := lock.Detail
		if detail == "" {
			detail = "内容无效"
		} else if lock.PID > 0 {
			detail = fmt.Sprintf("PID %d 已退出", lock.PID)
		}
		con.Color(fmt.Sprintf("  会话锁：存在失效锁文件（%s）；下次启动或 -RestoreAudio/-Probe 会清理", detail), console.AttrYellow)
	}
	if !adbOK {
		con.Color("  ADB server 标记：未检查（未找到 adb.exe）", console.AttrYellow)
		con.Color("  mDNS 候选：未检查（未找到 adb.exe）", console.AttrYellow)
	} else {
		_, markerErr := os.Stat(p.Marker)
		markerExists := markerErr == nil
		markerPid := 0
		if markerExists {
			if m, err := adb.ReadServerMarker(p.Marker); err == nil {
				markerPid = m.PID
			}
		}
		serverProcs := adb.GetAdbServerProcesses(p.Adb, adb.ServerPort)
		serverPid := 0
		if len(serverProcs) > 0 {
			serverPid = serverProcs[0].ID
		}
		tempServerSpawned := !lockWasActive && !lock.Active && len(serversBefore) == 0 && serverPid > 0
		if tempServerSpawned {
			con.Color(fmt.Sprintf("  ADB server 标记：本次 -Status 查询临时启动（PID %d；未写标记，退出前会自动清理）", serverPid), console.AttrYellow)
		} else if adb.TestAdbServerMdnsOff(p.Adb, p.Marker, adb.ServerPort) {
			con.Color(fmt.Sprintf("  ADB server 标记：匹配（PID %d，端口 %d，mDNS 自动连接已禁用）", markerPid, adb.ServerPort), console.AttrGreen)
		} else if !markerExists {
			con.Color(fmt.Sprintf("  ADB server 标记：未建立（主流程启动时会自动启动端口 %d 的专用 ADB 服务并写入标记）", adb.ServerPort), console.AttrYellow)
		} else if markerPid > 0 {
			serverText := fmt.Sprintf("未发现端口 %d 上的本工具 adb server", adb.ServerPort)
			if serverPid > 0 {
				serverText = fmt.Sprintf("端口 %d 上的专用 server PID %d", adb.ServerPort, serverPid)
			}
			con.Color(fmt.Sprintf("  ADB server 标记：不匹配（标记 PID %d，%s；主流程启动时会自动重启本工具专用 ADB）", markerPid, serverText), console.AttrYellow)
		} else {
			con.Color(fmt.Sprintf("  ADB server 标记：无效（主流程启动时会自动重启本工具专用 ADB（端口 %d）并重写标记）", adb.ServerPort), console.AttrYellow)
		}
		cands := adb.FindMdnsCandidates(p.Adb)
		if len(cands) > 0 {
			con.Plain("  mDNS 候选：" + strings.Join(cands, ", "))
		} else {
			con.Color("  mDNS 候选：无（adb mdns services 未列出无线设备）", console.AttrYellow)
		}
		cleanupStatusTempAdbServer(p, lockWasActive, serversBefore, con)
	}

	var scrcpyPids []int
	seen := map[int]bool{}
	procs, err := win.ListProcesses()
	if err == nil {
		for _, proc := range procs {
			if !strings.EqualFold(proc.Name, "scrcpy.exe") {
				continue
			}
			path, err := win.FullPath(proc.PID)
			if err != nil || !win.SamePath(path, p.Scrcpy) {
				continue
			}
			id := int(proc.PID)
			if !seen[id] {
				seen[id] = true
				scrcpyPids = append(scrcpyPids, id)
			}
		}
	}
	sort.Ints(scrcpyPids)
	if len(scrcpyPids) == 0 {
		routeTarget := "虚拟输出端"
		if preferred != nil {
			routeTarget = preferred.Render.Name
		}
		con.Plain(fmt.Sprintf("  当前路由：未运行 scrcpy（运行时会按应用路由到 %s）", routeTarget))
	} else {
		for _, pid := range scrcpyPids {
			ep1 := audio.GetAppEndpoint(pid, 0, 1)
			ep0 := audio.GetAppEndpoint(pid, 0, 0)
			nameOf := func(id string) string {
				if id == "" {
					return "未设置"
				}
				for _, ep := range renders {
					if ep.ID == id {
						return ep.Name
					}
				}
				return id
			}
			isVirtual := preferred != nil && ep1 == preferred.Render.ID && ep0 == preferred.Render.ID
			suffix := ""
			if isVirtual {
				suffix = "（已路由到虚拟输出端）"
			} else if ep1 == "" && ep0 == "" {
				suffix = "（未设置按应用路由，输出跟随系统默认扬声器）"
			}
			attr := console.AttrYellow
			if isVirtual {
				attr = console.AttrGreen
			}
			con.Color(fmt.Sprintf("  当前路由：scrcpy PID %d  Multimedia=%s  Console=%s%s", pid, nameOf(ep1), nameOf(ep0), suffix), attr)
		}
	}

	con.Plain("")
	con.Plain(fmt.Sprintf("【配置】VirtualPair='%s'  LastWirelessAddress='%s'  LastSerial='%s'  ClipboardSync=%t  MicEnabled=%t  FileTransfer=%t  PairedDevices=%d", cfg.VirtualPair, cfg.LastWirelessAddress, cfg.LastSerial, cfg.ClipboardSync, cfg.MicEnabled, cfg.FileTransfer, len(cfg.PairedDevices)))
	return exitCode
}
