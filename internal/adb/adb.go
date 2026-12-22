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
	ServerPort           = 15037
	discoveryInterval    = 3 * time.Second
	addressRetryInterval = 2 * time.Second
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
	if addr == "" || !reIPPort.MatchString(addr) {
		return false
	}
	out, _, _ := Run(adbPath, "connect", addr)
	if reConnected.MatchString(out) {
		if cfg != nil {
			cfg.LastWirelessAddress = addr
		}
		return true
	}
	return false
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
			_ = TryConnectWireless(adbPath, address, cfg)
		}
		devices := GetDevices(adbPath)
		if mode != "Usb" && address == "" && requestedSerial == "" {
			onlineWireless := onlineWirelessCount(devices)
			if onlineWireless == 0 {
				connectedSaved := false
				if !triedSaved && cfg.LastWirelessAddress != "" {
					triedSaved = true
					if TryConnectWireless(adbPath, cfg.LastWirelessAddress, cfg) {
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
							_ = TryConnectWireless(adbPath, cand, cfg)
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

// deviceMatchesIdentity 判断重连候选是否仍是断开前的那台手机。
// 序列号（IP:端口 / mDNS 名）可能变化，优先比较 getprop 的 ro.serialno（回退 ro.boot.serialno）；
// 两者都拿不到时仅在型号一致时接受，避免现场只有另一台在线手机时误绑。
func deviceMatchesIdentity(adbPath string, oldInfo DeviceInfo, cand Device) bool {
	if cand.Serial == oldInfo.Serial {
		return true
	}
	info := GetDeviceInfo(adbPath, cand)
	oldSerialNo := strings.TrimSpace(oldInfo.SerialNo)
	newSerialNo := strings.TrimSpace(info.SerialNo)
	if oldSerialNo != "" {
		// 断开前能拿到硬件序列号时要求重连设备也必须拿到且一致，避免拿不到序列号的另一台设备借型号混入。
		return newSerialNo != "" && strings.EqualFold(oldSerialNo, newSerialNo)
	}
	oldModel := strings.TrimSpace(oldInfo.Model)
	newModel := strings.TrimSpace(info.Model)
	return oldModel != "" && newModel != "" && strings.EqualFold(oldModel, newModel)
}

func WaitDeviceReconnect(ctx context.Context, adbPath string, old Device, oldInfo DeviceInfo, waitSec int, cfg *config.Config, con *console.Console) *Device {
	wantWireless := old.Wireless
	if oldInfo.Serial == "" {
		oldInfo.Serial = old.Serial
	}
	deadline := time.Now().Add(time.Duration(waitSec) * time.Second)
	triedSaved := false
	var lastDiscovery time.Time
	notice := ""
	warnOnce := func(msg string) {
		if con == nil || notice == msg {
			return
		}
		notice = msg
		con.Warn(msg)
	}
	for {
		if ctx != nil && ctx.Err() != nil {
			return nil
		}
		var ready []Device
		for _, d := range GetDevices(adbPath) {
			if d.State == "device" && d.Wireless == wantWireless {
				ready = append(ready, d)
			}
		}
		var same []Device
		for _, d := range ready {
			if d.Serial == old.Serial {
				same = append(same, d)
			}
		}
		if len(same) == 1 {
			return &same[0]
		}
		var matched []Device
		for _, d := range ready {
			if d.Serial == old.Serial {
				continue
			}
			if deviceMatchesIdentity(adbPath, oldInfo, d) {
				matched = append(matched, d)
			}
		}
		if len(matched) == 1 {
			return &matched[0]
		}
		if len(matched) > 1 || len(same) > 1 {
			warnOnce("发现多台候选设备，暂不自动选择，继续等待原手机重连……")
		} else if len(ready) > 0 {
			warnOnce("发现其他在线设备，但其身份信息与断开前的手机不一致；已跳过，不会自动绑定到其他手机。")
		}
		if wantWireless {
			connectedSaved := false
			if !triedSaved && cfg.LastWirelessAddress != "" {
				triedSaved = true
				if TryConnectWireless(adbPath, cfg.LastWirelessAddress, cfg) {
					connectedSaved = true
					lastDiscovery = time.Now()
				}
			}
			if connectedSaved {
				continue
			}
			if time.Since(lastDiscovery) >= discoveryInterval {
				lastDiscovery = time.Now()
				for _, cand := range FindMdnsCandidates(adbPath) {
					_ = TryConnectWireless(adbPath, cand, cfg)
				}
			}
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		select {
		case <-time.After(700 * time.Millisecond):
		case <-ctxDone(ctx):
			return nil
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
	out, _, _ := Run(adbPath, "-s", d.Serial, "shell", "getprop")
	info := parseGetpropInfo(out)
	info.Serial = d.Serial
	info.Wireless = d.Wireless
	return info
}
