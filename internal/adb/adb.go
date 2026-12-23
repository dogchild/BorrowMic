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
	ServerPort             = 15037
	discoveryInterval      = 3 * time.Second
	addressRetryInterval   = 2 * time.Second
	reconnectPollInterval  = 700 * time.Millisecond
	adbConnectTimeout      = 5 * time.Second
	adbGetpropTimeout      = 3 * time.Second
	targetProbeInterval    = time.Second
	otherProbeInterval     = 5 * time.Second
	maxMdnsConnectAttempts = 4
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
	out, _, _ := Run(adbPath, "devices", "-l")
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
	out, _, err := Run(adbPath, "mdns", "services")
	if err != nil {
		return nil
	}
	return ParseMdnsCandidates(out)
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
	if addr == "" || !reIPPort.MatchString(addr) {
		return false, false
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, adbConnectTimeout)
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
	deadline := time.Now().Add(time.Duration(waitSec) * time.Second)
	triedSaved := false
	var lastAddressAttempt time.Time
	var lastDiscovery time.Time
	notice := ""

	for {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if mode != "Usb" && address != "" && (lastAddressAttempt.IsZero() || time.Since(lastAddressAttempt) >= addressRetryInterval) {
			lastAddressAttempt = time.Now()
			_ = tryConnectWirelessContext(ctx, adbPath, address, cfg)
		}
		devices := GetDevices(adbPath)
		if mode != "Usb" && address == "" && requestedSerial == "" {
			onlineWireless := onlineWirelessCount(devices)
			if onlineWireless == 0 {
				connectedSaved := false
				if !triedSaved && cfg.LastWirelessAddress != "" {
					triedSaved = true
					if tryConnectWirelessContext(ctx, adbPath, cfg.LastWirelessAddress, cfg) {
						connectedSaved = true
						lastDiscovery = time.Now()
						devices = GetDevices(adbPath)
						onlineWireless = onlineWirelessCount(devices)
					}
				}
				if !connectedSaved && onlineWireless == 0 && time.Since(lastDiscovery) >= discoveryInterval {
					lastDiscovery = time.Now()
					for _, cand := range FindMdnsCandidates(adbPath) {
						if cand != cfg.LastWirelessAddress {
							_ = tryConnectWirelessContext(ctx, adbPath, cand, cfg)
						}
					}
					devices = GetDevices(adbPath)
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
			if mode != "Usb" && cfg.LastWirelessAddress != "" {
				var preferred []Device
				for _, d := range ready {
					if d.Serial == cfg.LastWirelessAddress {
						preferred = append(preferred, d)
					}
				}
				if len(preferred) == 1 {
					d := preferred[0]
					return &d, nil
				}
			}
			if cfg.LastSerial != "" {
				var preferred []Device
				for _, d := range ready {
					if d.Serial == cfg.LastSerial {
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
		case <-ctxDone(ctx):
			return nil, context.Canceled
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

type reconnectMatch struct {
	dev  Device
	info DeviceInfo
}

// WaitDeviceReconnect 只等待断开前的同一台手机恢复，不会遍历已保存设备列表。
// 保存的无线地址按 addressRetryInterval 周期重试，mDNS 每 discoveryInterval 发现一次；
// 所有候选必须通过带超时的实时 getprop 响应与身份校验后才返回，并同时返回已校验的 DeviceInfo。
func WaitDeviceReconnect(ctx context.Context, adbPath string, old Device, oldInfo DeviceInfo, waitSec int, cfg *config.Config, con *console.Console) (*Device, DeviceInfo) {
	wantWireless := old.Wireless
	if ctx == nil {
		ctx = context.Background()
	}
	if oldInfo.Serial == "" {
		oldInfo.Serial = old.Serial
	}
	deadline := time.Now().Add(time.Duration(waitSec) * time.Second)
	var lastSavedAttempt time.Time
	var lastDiscovery time.Time
	lastProbe := map[string]time.Time{}
	lastMdnsTry := map[string]time.Time{}
	notice := ""
	warnOnce := func(msg string) {
		if con == nil || notice == msg {
			return
		}
		notice = msg
		con.Warn(msg)
	}
	for {
		if ctx.Err() != nil {
			return nil, DeviceInfo{}
		}
		var ready []Device
		for _, d := range GetDevices(adbPath) {
			if d.State == "device" && d.Wireless == wantWireless {
				ready = append(ready, d)
			}
		}
		now := time.Now()
		var matched []reconnectMatch
		otherMismatch := false
		for _, d := range ready {
			probeInterval := otherProbeInterval
			if d.Serial == old.Serial {
				probeInterval = targetProbeInterval
			}
			if last, ok := lastProbe[d.Serial]; ok && now.Sub(last) < probeInterval {
				continue
			}
			lastProbe[d.Serial] = now
			info := getDeviceInfoContext(ctx, adbPath, d)
			if ctx.Err() != nil {
				return nil, DeviceInfo{}
			}
			if info.SDK <= 0 {
				// 刚断线时 ADB 可能仍列着旧 transport，但 getprop 无响应；继续等待，不能直接接受。
				continue
			}
			if deviceInfoMatchesIdentity(oldInfo, info) {
				matched = append(matched, reconnectMatch{dev: d, info: info})
			} else {
				otherMismatch = true
			}
		}
		if len(matched) == 1 {
			d := matched[0].dev
			return &d, matched[0].info
		}
		if len(matched) > 1 {
			warnOnce("发现多台候选设备，暂不自动选择，继续等待原手机重连……")
		} else if otherMismatch {
			warnOnce("发现其他在线设备，但其身份信息与断开前的手机不一致；已跳过，不会自动绑定到其他手机。")
		}
		connected := false
		if wantWireless {
			savedAddr := ""
			if cfg != nil {
				savedAddr = strings.TrimSpace(cfg.LastWirelessAddress)
			}
			if savedAddr != "" && (lastSavedAttempt.IsZero() || time.Since(lastSavedAttempt) >= addressRetryInterval) {
				lastSavedAttempt = time.Now()
				fresh, _ := connectWirelessOutcome(ctx, adbPath, savedAddr)
				// 若旧 transport 仍在 ADB 列表中，adb connect 会返回 already connected；
				// 这不算恢复成功，也不能跳过下面的 mDNS 新端口发现。
				if fresh {
					if cfg != nil {
						cfg.LastWirelessAddress = savedAddr
					}
					connected = true
				}
			}
			if !connected && time.Since(lastDiscovery) >= discoveryInterval {
				lastDiscovery = time.Now()
				refAddr := savedAddr
				if !IsIPPortSerial(refAddr) {
					refAddr = old.Serial
				}
				mdnsCtx, cancel := context.WithTimeout(ctx, adbGetpropTimeout)
				candidates := prioritizeMdnsCandidates(findMdnsCandidatesContext(mdnsCtx, adbPath), refAddr)
				cancel()
				attempts := 0
				for _, cand := range candidates {
					if attempts >= maxMdnsConnectAttempts {
						break
					}
					if savedAddr != "" && cand == savedAddr {
						// 保存地址已由上面的周期重试负责，避免同一地址重复 connect。
						continue
					}
					if last, ok := lastMdnsTry[cand]; ok && time.Since(last) < discoveryInterval {
						continue
					}
					lastMdnsTry[cand] = time.Now()
					attempts++
					if tryConnectWirelessContext(ctx, adbPath, cand, cfg) {
						connected = true
						break
					}
				}
			}
		}
		if connected {
			// 下一轮立即刷新设备并做 getprop 健康校验，不额外等待一个轮询周期。
			continue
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
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, adbGetpropTimeout)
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
