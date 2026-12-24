package adb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"borrowmic/internal/config"
	"borrowmic/internal/console"
)

const (
	ServerPort                      = 15037
	discoveryInterval               = 3 * time.Second
	addressRetryInterval            = 2 * time.Second
	reconnectPollInterval           = 700 * time.Millisecond
	reconnectMdnsInterval           = 2 * time.Second
	reconnectSavedFallbackDelay     = 5 * time.Second
	reconnectSavedFallbackInterval  = 8 * time.Second
	reconnectMdnsConnectTimeout     = 2 * time.Second
	reconnectSavedConnectTimeout    = 2 * time.Second
	reconnectCandidateVerifyTimeout = 1500 * time.Millisecond
	reconnectPendingWait            = 2 * time.Second
	reconnectServerRestartInterval  = 6 * time.Second
	reconnectServerRestartTimeout   = 5 * time.Second
	reconnectServerRestartMinLeft   = 5 * time.Second
	adbConnectTimeout               = 5 * time.Second
	adbGetpropTimeout               = 3 * time.Second
	adbDevicesTimeout               = 3 * time.Second
	adbMdnsTimeout                  = 3 * time.Second
	targetProbeInterval             = time.Second
	maxMdnsConnectAttempts          = 4
)

type Device struct {
	Serial   string
	State    string
	Info     string
	Wireless bool
}

type DeviceInfo struct {
	Serial   string
	SDK      int
	Release  string
	Model    string
	SerialNo string
	Wireless bool
}

var (
	reDeviceLine   = regexp.MustCompile(`^(\S+)\s+(\S+)(?:\s+(.*))?$`)
	reWirelessPort = regexp.MustCompile(`:\d+$`)
	reIPPort       = regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){3}:\d+$`)
	reConnected    = regexp.MustCompile(`(?i)connected to|already connected`)
	reAlreadyConn  = regexp.MustCompile(`(?i)already connected`)
	reMdnsAddr     = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}:\d{1,5}`)
	reSdk          = regexp.MustCompile(`^\[ro\.build\.version\.sdk\]:\s*\[(.*)\]$`)
	reRelease      = regexp.MustCompile(`^\[ro\.build\.version\.release\]:\s*\[(.*)\]$`)
	reModel        = regexp.MustCompile(`^\[ro\.product\.model\]:\s*\[(.*)\]$`)
	reSerialNo     = regexp.MustCompile(`^\[ro\.serialno\]:\s*\[(.*)\]$`)
	reBootSerialNo = regexp.MustCompile(`^\[ro\.boot\.serialno\]:\s*\[(.*)\]$`)
)

var deviceStates = map[string]bool{
	"device": true, "offline": true, "unauthorized": true,
	"recovery": true, "sideload": true, "bootloader": true,
}

func SetEnv(port int) {
	_ = os.Setenv("ANDROID_ADB_SERVER_PORT", strconv.Itoa(port))
	_ = os.Setenv("ADB_MDNS_AUTO_CONNECT", "0")
}

func Run(adbPath string, args ...string) (string, int, error) {
	return RunContext(context.Background(), adbPath, args...)
}

// RunContext 与 Run 相同，但支持通过 ctx 取消正在执行的 adb 命令。
func RunContext(ctx context.Context, adbPath string, args ...string) (string, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, adbPath, args...)
	cmd.SysProcAttr = &windows.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0, nil
	}
	if ctx.Err() != nil {
		return string(out), -1, ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return string(out), ee.ExitCode(), nil
	}
	return string(out), -1, err
}

func IsWirelessSerial(serial string) bool {
	return reWirelessPort.MatchString(serial) || strings.Contains(serial, "_adb-tls-connect._tcp")
}

func IsIPPortSerial(serial string) bool {
	return reIPPort.MatchString(serial)
}

func ParseDevicesOutput(out string) []Device {
	var devices []Device
	for _, raw := range strings.Split(out, "\n") {
		s := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if s == "" || strings.HasPrefix(s, "List of devices") || strings.HasPrefix(s, "*") {
			continue
		}
		m := reDeviceLine.FindStringSubmatch(s)
		if len(m) == 0 {
			continue
		}
		serial, state, info := m[1], m[2], m[3]
		if !deviceStates[state] {
			continue
		}
		devices = append(devices, Device{
			Serial:   serial,
			State:    state,
			Info:     info,
			Wireless: IsWirelessSerial(serial),
		})
	}
	return devices
}

func GetDevices(adbPath string) []Device {
	return GetDevicesContext(context.Background(), adbPath)
}

// GetDevicesContext 执行带超时的 adb devices，避免半开的 ADB server/transport 让调用方无限等待。
func GetDevicesContext(parent context.Context, adbPath string) []Device {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, adbDevicesTimeout)
	defer cancel()
	out, _, _ := RunContext(ctx, adbPath, "devices", "-l")
	return ParseDevicesOutput(out)
}

func ParseMdnsCandidates(out string) []string {
	var found []string
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "_adb-tls-connect") && !strings.Contains(line, "_adb._tcp") {
			continue
		}
		addr := reMdnsAddr.FindString(line)
		if addr != "" && !seen[addr] {
			seen[addr] = true
			found = append(found, addr)
		}
	}
	return found
}

func FindMdnsCandidates(adbPath string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), adbMdnsTimeout)
	defer cancel()
	return findMdnsCandidatesContext(ctx, adbPath)
}

func findMdnsCandidatesContext(ctx context.Context, adbPath string) []string {
	out, _, err := RunContext(ctx, adbPath, "mdns", "services")
	if err != nil {
		return nil
	}
	return ParseMdnsCandidates(out)
}

func TryConnectWireless(adbPath, addr string, cfg *config.Config) bool {
	return tryConnectWirelessContext(context.Background(), adbPath, addr, cfg)
}

// connectWirelessOutcome 区分“本次新建了连接”和“ADB 已存在同地址 transport”。
// 后者可能是锁屏/重启 adbd 后残留的半开旧 transport；不能当作新连接成功，
// 否则重连循环会跳过 mDNS 发现，新端口永远找不到。
func connectWirelessOutcome(parent context.Context, adbPath, addr string) (fresh, already bool) {
	return connectWirelessOutcomeWithTimeout(parent, adbPath, addr, adbConnectTimeout)
}

func connectWirelessOutcomeWithTimeout(parent context.Context, adbPath, addr string, timeout time.Duration) (fresh, already bool) {
	if addr == "" || !reIPPort.MatchString(addr) {
		return false, false
	}
	if parent == nil {
		parent = context.Background()
	}
	if timeout <= 0 {
		timeout = adbConnectTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	out, _, err := RunContext(ctx, adbPath, "connect", addr)
	if err != nil || ctx.Err() != nil {
		return false, false
	}
	if reAlreadyConn.MatchString(out) {
		return false, true
	}
	if reConnected.MatchString(out) {
		return true, false
	}
	return false, false
}

func connectWirelessRaw(parent context.Context, adbPath, addr string) bool {
	fresh, already := connectWirelessOutcome(parent, adbPath, addr)
	return fresh || already
}

func tryConnectWirelessContext(parent context.Context, adbPath, addr string, cfg *config.Config) bool {
	if !connectWirelessRaw(parent, adbPath, addr) {
		return false
	}
	if cfg != nil {
		cfg.LastWirelessAddress = addr
	}
	return true
}

func onlineWirelessCount(devices []Device) int {
	onlineWireless := 0
	for _, d := range devices {
		if d.State == "device" && d.Wireless {
			onlineWireless++
		}
	}
	return onlineWireless
}

func ResolveDevice(ctx context.Context, adbPath, mode, requestedSerial, address string, waitSec int, cfg *config.Config, con *console.Console) (*Device, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	savedWireless := func() string {
		if cfg == nil {
			return ""
		}
		return strings.TrimSpace(cfg.LastWirelessAddress)
	}
	savedSerial := func() string {
		if cfg == nil {
			return ""
		}
		return strings.TrimSpace(cfg.LastSerial)
	}
	deadline := time.Now().Add(time.Duration(waitSec) * time.Second)
	triedSaved := false
	var lastAddressAttempt time.Time
	var lastDiscovery time.Time
	notice := ""

	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if mode != "Usb" && address != "" && (lastAddressAttempt.IsZero() || time.Since(lastAddressAttempt) >= addressRetryInterval) {
			lastAddressAttempt = time.Now()
			_ = tryConnectWirelessContext(ctx, adbPath, address, cfg)
		}
		devices := GetDevicesContext(ctx, adbPath)
		if mode != "Usb" && address == "" && requestedSerial == "" {
			onlineWireless := onlineWirelessCount(devices)
			if onlineWireless == 0 {
				connectedSaved := false
				if !triedSaved && savedWireless() != "" {
					triedSaved = true
					if tryConnectWirelessContext(ctx, adbPath, savedWireless(), cfg) {
						connectedSaved = true
						lastDiscovery = time.Now()
						devices = GetDevicesContext(ctx, adbPath)
						onlineWireless = onlineWirelessCount(devices)
					}
				}
				if !connectedSaved && onlineWireless == 0 && time.Since(lastDiscovery) >= discoveryInterval {
					lastDiscovery = time.Now()
					mdnsCtx, cancel := context.WithTimeout(ctx, adbMdnsTimeout)
					candidates := prioritizeMdnsCandidates(findMdnsCandidatesContext(mdnsCtx, adbPath), address)
					cancel()
					attempts := 0
					for _, cand := range candidates {
						if attempts >= maxMdnsConnectAttempts || ctx.Err() != nil {
							break
						}
						if cand != savedWireless() {
							attempts++
							_ = tryConnectWirelessContext(ctx, adbPath, cand, cfg)
						}
					}
					devices = GetDevicesContext(ctx, adbPath)
				}
			}
		}

		var ready []Device
		for _, d := range devices {
			if d.State != "device" {
				continue
			}
			if requestedSerial != "" && d.Serial != requestedSerial {
				continue
			}
			if mode == "Usb" && d.Wireless {
				continue
			}
			if mode == "Wireless" && !d.Wireless {
				continue
			}
			ready = append(ready, d)
		}
		if len(ready) == 1 {
			d := ready[0]
			return &d, nil
		}
		if len(ready) > 1 {
			var usbReady []Device
			for _, d := range ready {
				if !d.Wireless {
					usbReady = append(usbReady, d)
				}
			}
			if mode == "Auto" && len(usbReady) == 1 {
				d := usbReady[0]
				return &d, nil
			}
			if mode != "Usb" && savedWireless() != "" {
				var preferred []Device
				for _, d := range ready {
					if d.Serial == savedWireless() {
						preferred = append(preferred, d)
					}
				}
				if len(preferred) == 1 {
					d := preferred[0]
					return &d, nil
				}
			}
			if savedSerial() != "" {
				var preferred []Device
				for _, d := range ready {
					if d.Serial == savedSerial() {
						preferred = append(preferred, d)
					}
				}
				if len(preferred) == 1 {
					d := preferred[0]
					return &d, nil
				}
			}
			if mode != "Usb" && len(usbReady) == 0 {
				var mdnsReady []Device
				for _, d := range ready {
					if strings.Contains(d.Serial, "_adb-tls-connect._tcp") {
						mdnsReady = append(mdnsReady, d)
					}
				}
				if len(mdnsReady) == 1 {
					d := mdnsReady[0]
					return &d, nil
				}
			}
			var lines []string
			for _, d := range ready {
				lines = append(lines, "  "+d.Serial+"  "+d.Info)
			}
			return nil, fmt.Errorf("检测到多个 ADB 设备，请用 -Serial 指定一个：\n%s", strings.Join(lines, "\n"))
		}

		unauthorized := 0
		var offlineWireless []Device
		for _, d := range devices {
			if d.State == "unauthorized" {
				unauthorized++
			}
			if d.State == "offline" && d.Wireless {
				offlineWireless = append(offlineWireless, d)
			}
		}
		if unauthorized > 0 && notice != "unauth" {
			notice = "unauth"
			if con != nil {
				con.Plain("")
				con.Warn("手机弹出“允许 USB 调试吗？”请勾选“始终允许”，再点“确定”……")
			}
		} else if len(offlineWireless) > 0 && notice != "offline" {
			notice = "offline"
			if con != nil {
				con.Warn("发现 offline 的无线设备，继续等待重连……")
			}
		}

		if !time.Now().Before(deadline) {
			break
		}
		select {
		case <-time.After(700 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf(`未发现可用的 ADB 设备（已等待 %d 秒）。
请检查：
  • 有线：数据线连接手机 → 手机弹窗“允许 USB 调试吗？”勾“始终允许”并点确定；USB 用途选“传输文件”。
  • 无线：手机开启 开发者选项 → 无线调试；首次先双击“启动无线ADB配对.cmd”（或运行 .\BorrowMic.exe -Pair）完成配对。
  • 查看当前设备：.\scrcpy\adb.exe devices -l（手动调用前需设置 ANDROID_ADB_SERVER_PORT=15037）
  • 指定设备：.\BorrowMic.exe -Serial <序列号>`, waitSec)
}

func ctxDone(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	return ctx.Done()
}

// deviceInfoMatchesIdentity 判断已成功响应 getprop 的候选是否仍是断开前的那台手机。
// 优先比较 ro.serialno（回退 ro.boot.serialno）；旧设备没有硬件序列号时再比较型号；
// 两者都为空的旧记录才退回比较连接序列号。SDK<=0 表示 getprop 未拿到有效结果，不能视为健康设备。
func deviceInfoMatchesIdentity(oldInfo DeviceInfo, candInfo DeviceInfo) bool {
	if candInfo.SDK <= 0 {
		return false
	}
	oldSerialNo := strings.TrimSpace(oldInfo.SerialNo)
	newSerialNo := strings.TrimSpace(candInfo.SerialNo)
	if oldSerialNo != "" {
		// 断开前能拿到硬件序列号时要求重连设备也必须拿到且一致，避免拿不到序列号的另一台设备借型号混入。
		return newSerialNo != "" && strings.EqualFold(oldSerialNo, newSerialNo)
	}
	oldModel := strings.TrimSpace(oldInfo.Model)
	newModel := strings.TrimSpace(candInfo.Model)
	if oldModel != "" && newModel != "" {
		return strings.EqualFold(oldModel, newModel)
	}
	return oldInfo.Serial != "" && strings.EqualFold(strings.TrimSpace(oldInfo.Serial), strings.TrimSpace(candInfo.Serial))
}

func prioritizeMdnsCandidates(candidates []string, refAddr string) []string {
	preferred := sameHostCandidates(candidates, refAddr)
	if len(preferred) == 0 {
		return candidates
	}
	seen := make(map[string]bool, len(preferred))
	out := make([]string, 0, len(candidates))
	for _, cand := range preferred {
		if !seen[cand] {
			seen[cand] = true
			out = append(out, cand)
		}
	}
	for _, cand := range candidates {
		if !seen[cand] {
			seen[cand] = true
			out = append(out, cand)
		}
	}
	return out
}

// WaitDeviceReconnect 只等待断开前的同一台手机恢复，不会遍历已保存设备列表。
// 无线重连以 mDNS 新端口为主路径，保存的旧地址仅在 mDNS 工作数秒后低频兜底；
// 不再前置探测 ADB 列表中的旧 transport，所有候选连接后都必须通过带短超时的实时 getprop 健康与身份校验。
// 若连续 6 秒仍没有候选通过完整验收，会调用 restartServer 重启专用 ADB server 以刷新 mDNS 缓存，
// 之后继续发现，总等待时间仍不超过 waitSec。restartServer 为 nil 时禁用该自愈。
// USB 不参与 mDNS、地址重试与 server 重启，只等待原序列号重新出现在 ADB 列表并通过 getprop 校验。
func WaitDeviceReconnect(ctx context.Context, adbPath string, old Device, oldInfo DeviceInfo, waitSec int, cfg *config.Config, con *console.Console, restartServer func(context.Context) bool) (*Device, DeviceInfo) {
	wantWireless := old.Wireless
	if ctx == nil {
		ctx = context.Background()
	}
	if oldInfo.Serial == "" {
		oldInfo.Serial = old.Serial
	}
	started := time.Now()
	deadline := started.Add(time.Duration(waitSec) * time.Second)
	notice := ""
	warnOnce := func(msg string) {
		if con == nil || notice == msg {
			return
		}
		notice = msg
		con.Warn(msg)
	}

	if !wantWireless {
		var lastProbe time.Time
		for {
			if ctx.Err() != nil {
				return nil, DeviceInfo{}
			}
			now := time.Now()
			if lastProbe.IsZero() || now.Sub(lastProbe) >= targetProbeInterval {
				lastProbe = now
				for _, d := range GetDevicesContext(ctx, adbPath) {
					if d.State != "device" || d.Wireless || d.Serial != old.Serial {
						continue
					}
					info := getDeviceInfoWithTimeout(ctx, adbPath, d, reconnectCandidateVerifyTimeout)
					if ctx.Err() != nil {
						return nil, DeviceInfo{}
					}
					if info.SDK > 0 {
						if deviceInfoMatchesIdentity(oldInfo, info) {
							return &d, info
						}
						warnOnce("发现其他在线设备，但其身份信息与断开前的手机不一致；已跳过，不会自动绑定到其他手机。")
					}
					break
				}
			}
			if !time.Now().Before(deadline) {
				return nil, DeviceInfo{}
			}
			select {
			case <-time.After(reconnectPollInterval):
			case <-ctx.Done():
				return nil, DeviceInfo{}
			}
		}
	}

	savedAddr := ""
	if cfg != nil {
		savedAddr = strings.TrimSpace(cfg.LastWirelessAddress)
	}
	refAddr := savedAddr
	if !IsIPPortSerial(refAddr) {
		refAddr = old.Serial
	}

	var lastDiscovery time.Time
	var lastSavedAttempt time.Time
	var pendingAddr string
	var pendingSince time.Time
	lastMdnsTry := map[string]time.Time{}
	lastRestart := started
	restartCount := 0

	for {
		if ctx.Err() != nil {
			return nil, DeviceInfo{}
		}
		now := time.Now()

		// 只验收本轮由 mDNS 或旧地址兜底产生的候选，不主动探测 ADB 列表中的旧 transport。
		if pendingAddr != "" {
			var pendingDev *Device
			for _, d := range GetDevicesContext(ctx, adbPath) {
				if d.State == "device" && d.Wireless && d.Serial == pendingAddr {
					dev := d
					pendingDev = &dev
					break
				}
			}
			if pendingDev != nil {
				info := getDeviceInfoWithTimeout(ctx, adbPath, *pendingDev, reconnectCandidateVerifyTimeout)
				if ctx.Err() != nil {
					return nil, DeviceInfo{}
				}
				if info.SDK > 0 {
					if deviceInfoMatchesIdentity(oldInfo, info) {
						if cfg != nil {
							cfg.LastWirelessAddress = pendingAddr
						}
						return pendingDev, info
					}
					warnOnce("发现其他在线设备，但其身份信息与断开前的手机不一致；已跳过，不会自动绑定到其他手机。")
				}
				// 无法响应 getprop 的候选是残留/半开 transport，立即放弃并继续发现新端口。
				pendingAddr = ""
			} else if now.Sub(pendingSince) >= reconnectPendingWait {
				pendingAddr = ""
			}
		}

		// 连续 6 秒没有候选通过完整验收时，重启专用 ADB server 清空陈旧的 mDNS 缓存与旧 transport。
		// 当前有 pending 候选时先等它本轮有界校验结束，避免打断即将成功的连接。
		if pendingAddr == "" && restartServer != nil &&
			now.Sub(lastRestart) >= reconnectServerRestartInterval &&
			time.Until(deadline) >= reconnectServerRestartMinLeft {
			restartCount++
			if con != nil {
				con.Warn(fmt.Sprintf("重连 6 秒仍未成功，正在重启专用 ADB 服务以刷新 mDNS 缓存（第 %d 次）……", restartCount))
			}
			rctx, cancel := context.WithTimeout(ctx, reconnectServerRestartTimeout)
			ok := restartServer(rctx)
			cancel()
			lastRestart = time.Now()
			pendingAddr = ""
			lastDiscovery = time.Time{}
			lastMdnsTry = map[string]time.Time{}
			if ctx.Err() != nil {
				return nil, DeviceInfo{}
			}
			if !time.Now().Before(deadline) {
				return nil, DeviceInfo{}
			}
			if con != nil {
				if ok {
					con.Info("专用 ADB 服务已重启，继续发现设备。")
				} else {
					con.Warn("重启专用 ADB 服务失败，继续等待重连……")
				}
			}
			continue
		}

		if pendingAddr == "" {
			if lastDiscovery.IsZero() || now.Sub(lastDiscovery) >= reconnectMdnsInterval {
				lastDiscovery = now
				mdnsCtx, cancel := context.WithTimeout(ctx, adbGetpropTimeout)
				candidates := prioritizeMdnsCandidates(findMdnsCandidatesContext(mdnsCtx, adbPath), refAddr)
				cancel()
				if ctx.Err() != nil {
					return nil, DeviceInfo{}
				}
				attempts := 0
				for _, cand := range candidates {
					if attempts >= maxMdnsConnectAttempts {
						break
					}
					if savedAddr != "" && cand == savedAddr {
						// 保存地址由低频兜底负责，避免同一地址重复 connect。
						continue
					}
					if last, ok := lastMdnsTry[cand]; ok && now.Sub(last) < reconnectMdnsInterval {
						continue
					}
					lastMdnsTry[cand] = time.Now()
					attempts++
					fresh, already := connectWirelessOutcomeWithTimeout(ctx, adbPath, cand, reconnectMdnsConnectTimeout)
					if ctx.Err() != nil {
						return nil, DeviceInfo{}
					}
					if fresh || already {
						pendingAddr = cand
						pendingSince = time.Now()
						break
					}
				}
			}

			// mDNS 没有产出可验收候选时，保存的旧地址才低频兜底。
			if pendingAddr == "" && savedAddr != "" &&
				time.Since(started) >= reconnectSavedFallbackDelay &&
				(lastSavedAttempt.IsZero() || time.Since(lastSavedAttempt) >= reconnectSavedFallbackInterval) {
				lastSavedAttempt = time.Now()
				fresh, already := connectWirelessOutcomeWithTimeout(ctx, adbPath, savedAddr, reconnectSavedConnectTimeout)
				if ctx.Err() != nil {
					return nil, DeviceInfo{}
				}
				if fresh || already {
					pendingAddr = savedAddr
					pendingSince = time.Now()
				}
			}
		}

		if !time.Now().Before(deadline) {
			return nil, DeviceInfo{}
		}
		wait := reconnectPollInterval
		if pendingAddr != "" {
			wait = 150 * time.Millisecond
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, DeviceInfo{}
		}
	}
}

func parseGetpropInfo(out string) DeviceInfo {
	var info DeviceInfo
	var roSerial, bootSerial string
	for _, raw := range strings.Split(out, "\n") {
		text := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if m := reSdk.FindStringSubmatch(text); len(m) == 2 {
			info.SDK, _ = strconv.Atoi(strings.TrimSpace(m[1]))
		} else if m := reRelease.FindStringSubmatch(text); len(m) == 2 {
			info.Release = strings.TrimSpace(m[1])
		} else if m := reModel.FindStringSubmatch(text); len(m) == 2 {
			info.Model = strings.TrimSpace(m[1])
		} else if m := reSerialNo.FindStringSubmatch(text); len(m) == 2 {
			roSerial = strings.TrimSpace(m[1])
		} else if m := reBootSerialNo.FindStringSubmatch(text); len(m) == 2 {
			bootSerial = strings.TrimSpace(m[1])
		}
	}
	if roSerial != "" {
		info.SerialNo = roSerial
	} else {
		info.SerialNo = bootSerial
	}
	return info
}

func ParseGetprop(out string) (sdk int, release, model string) {
	info := parseGetpropInfo(out)
	return info.SDK, info.Release, info.Model
}

func GetDeviceInfo(adbPath string, d Device) DeviceInfo {
	return getDeviceInfoContext(context.Background(), adbPath, d)
}

// getDeviceInfoContext 读取 getprop，并给单次 adb shell 命令设置短超时，
// 避免半开无线 transport 或刚重启的 adbd 让重连/状态轮询长时间卡住。
func getDeviceInfoContext(parent context.Context, adbPath string, d Device) DeviceInfo {
	return getDeviceInfoWithTimeout(parent, adbPath, d, adbGetpropTimeout)
}

func getDeviceInfoWithTimeout(parent context.Context, adbPath string, d Device, timeout time.Duration) DeviceInfo {
	if parent == nil {
		parent = context.Background()
	}
	if timeout <= 0 {
		timeout = adbGetpropTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	out, _, err := RunContext(ctx, adbPath, "-s", d.Serial, "shell", "getprop")
	if err != nil || ctx.Err() != nil {
		out = ""
	}
	info := parseGetpropInfo(out)
	info.Serial = d.Serial
	info.Wireless = d.Wireless
	return info
}
