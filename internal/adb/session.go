package adb

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"borrowmic/internal/config"
	"borrowmic/internal/console"
)

// DisconnectAll 在专用 ADB server 上执行无参数 adb disconnect，断开所有无线连接（不影响 USB）。
func DisconnectAll(ctx context.Context, adbPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	c, cancel := context.WithTimeout(ctx, adbConnectTimeout)
	defer cancel()
	out, code, err := RunContext(c, adbPath, "disconnect")
	if err != nil {
		return fmt.Errorf("执行 adb disconnect 失败：%w", err)
	}
	if code != 0 {
		return fmt.Errorf("adb disconnect 失败（退出码 %d）：%s", code, strings.TrimSpace(out))
	}
	low := strings.ToLower(out)
	if strings.Contains(low, "error:") && !strings.Contains(low, "disconnected") {
		return fmt.Errorf("adb disconnect 失败：%s", strings.TrimSpace(out))
	}
	return nil
}

// SavedDeviceMatches 用实时 getprop 身份信息判断在线设备是否就是某条已保存无线记录。
// 已保存硬件序列号（非 IP:端口）的记录必须与 getprop 硬件序列号一致；只有旧式仅地址/地址型 ID
// 的记录才允许按当前连接地址或型号兼容匹配，避免旧地址被另一台手机占用时误判为同一台。
func SavedDeviceMatches(rec config.PairedDevice, dev Device, info DeviceInfo) bool {
	if !dev.Wireless || info.SDK <= 0 {
		return false
	}
	id := strings.TrimSpace(rec.ID)
	addr := strings.TrimSpace(rec.Address)
	sn := strings.TrimSpace(info.SerialNo)
	devSerial := strings.TrimSpace(dev.Serial)
	if id != "" && !IsIPPortSerial(id) {
		if sn != "" {
			return strings.EqualFold(sn, id)
		}
		return devSerial != "" && strings.EqualFold(devSerial, id)
	}
	if addr != "" && strings.EqualFold(devSerial, addr) {
		return true
	}
	if id != "" {
		if sn != "" && strings.EqualFold(sn, id) {
			return true
		}
		if strings.EqualFold(devSerial, id) {
			return true
		}
		// 仅兼容旧的“地址作为 ID”记录：端口变化后允许以型号辅助匹配。
		if IsIPPortSerial(id) && strings.TrimSpace(rec.Model) != "" && info.Model != "" &&
			strings.EqualFold(strings.TrimSpace(rec.Model), strings.TrimSpace(info.Model)) {
			return true
		}
	}
	return false
}

func wirelessCandidates(devices []Device) []Device {
	var out []Device
	for _, d := range devices {
		if d.Wireless && d.State == "device" {
			out = append(out, d)
		}
	}
	return out
}

func candidateDisplayName(rec config.PairedDevice) string {
	for _, v := range []string{rec.Name, rec.Model, rec.Address, rec.ID} {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return "已保存无线设备"
}

// ConnectSavedWireless 只按一条已保存无线记录定向连接，不遍历已保存列表。
// 先尝试保存地址，失败后仅尝试与保存地址同 IP 的 mDNS 候选（每轮最多 4 个），
// 并必须通过实时 getprop 身份校验。不匹配的候选会被清理。
func ConnectSavedWireless(ctx context.Context, adbPath string, rec config.PairedDevice, waitSec int, con *console.Console) (*Device, DeviceInfo, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	savedAddr := strings.TrimSpace(rec.Address)
	if savedAddr == "" && IsIPPortSerial(strings.TrimSpace(rec.ID)) {
		savedAddr = strings.TrimSpace(rec.ID)
	}
	if savedAddr != "" && !IsIPPortSerial(savedAddr) {
		savedAddr = ""
	}
	if savedAddr == "" && !IsIPPortSerial(strings.TrimSpace(rec.ID)) && strings.TrimSpace(rec.ID) == "" {
		return nil, DeviceInfo{}, "", fmt.Errorf("无线设备记录缺少地址和身份信息")
	}
	if waitSec < 0 {
		waitSec = 0
	}
	deadline := time.Now().Add(time.Duration(waitSec) * time.Second)

	var (
		lastSavedAttempt   time.Time
		lastDiscovery      time.Time
		activeCandidate    string
		activeSince        time.Time
		activeCandidateBad bool
		savedAddrBad       bool
		lastProbe          = map[string]time.Time{}
		lastMdnsTry        = map[string]time.Time{}
	)

	for {
		if err := ctx.Err(); err != nil {
			return nil, DeviceInfo{}, "", err
		}
		devices := GetDevicesContext(ctx, adbPath)
		wireless := wirelessCandidates(devices)
		mismatch := false
		for _, d := range wireless {
			if err := ctx.Err(); err != nil {
				return nil, DeviceInfo{}, "", err
			}
			if t, ok := lastProbe[d.Serial]; ok && time.Since(t) < reconnectPollInterval {
				continue
			}
			lastProbe[d.Serial] = time.Now()
			info := getDeviceInfoWithTimeout(ctx, adbPath, d, reconnectCandidateVerifyTimeout)
			if ctx.Err() != nil {
				return nil, DeviceInfo{}, "", ctx.Err()
			}
			if info.SDK <= 0 {
				// 身份读取失败/超时：视为半开或残留 transport，继续等待或换候选；不能仅凭 device 状态返回。
				if d.Serial == activeCandidate {
					activeCandidateBad = true
				}
				continue
			}
			if SavedDeviceMatches(rec, d, info) {
				addr := activeCandidate
				if addr == "" {
					if IsIPPortSerial(d.Serial) {
						addr = d.Serial
					} else {
						addr = savedAddr
					}
				}
				return &d, info, addr, nil
			}
			mismatch = true
		}
		if mismatch {
			if con != nil {
				con.Warn("发现与目标身份不匹配的无线设备，正在清理候选连接。")
			}
			if activeCandidate != "" && activeCandidate == savedAddr {
				// 保存地址当前对应另一台设备，本次连接不再反复重试它，转而寻找同 IP 的 mDNS 候选。
				savedAddrBad = true
			}
			_ = DisconnectAll(ctx, adbPath)
			activeCandidate = ""
			activeCandidateBad = false
			lastProbe = map[string]time.Time{}
			if time.Now().After(deadline) {
				break
			}
			if !waitContext(ctx, 200*time.Millisecond) {
				return nil, DeviceInfo{}, "", ctx.Err()
			}
			continue
		}
		if activeCandidate != "" && (time.Since(activeSince) > 2*time.Second || (activeCandidateBad && time.Since(activeSince) >= 700*time.Millisecond)) {
			// 连接命令成功但设备迟迟没有以可用身份出现（半开 transport/旧地址 already connected），
			// 清理候选并放弃该保存地址，随后继续尝试 mDNS，避免被旧地址无限拖住。
			_ = DisconnectAll(ctx, adbPath)
			if activeCandidate == savedAddr {
				savedAddrBad = true
			}
			activeCandidate = ""
			activeCandidateBad = false
			lastProbe = map[string]time.Time{}
		}
		if activeCandidate == "" {
			if savedAddr != "" && !savedAddrBad && (lastSavedAttempt.IsZero() || time.Since(lastSavedAttempt) >= addressRetryInterval) {
				lastSavedAttempt = time.Now()
				fresh, already := connectWirelessOutcomeWithTimeout(ctx, adbPath, savedAddr, wirelessCandidateConnectTimeout)
				if ctx.Err() != nil {
					return nil, DeviceInfo{}, "", ctx.Err()
				}
				if fresh || already {
					activeCandidate = savedAddr
					activeCandidateBad = false
					activeSince = time.Now()
					if !waitContext(ctx, 150*time.Millisecond) {
						return nil, DeviceInfo{}, "", ctx.Err()
					}
					continue
				}
			}
			if lastDiscovery.IsZero() || time.Since(lastDiscovery) >= discoveryInterval {
				lastDiscovery = time.Now()
				mdnsCtx, cancel := context.WithTimeout(ctx, adbMdnsTimeout)
				candidates := findMdnsCandidatesContext(mdnsCtx, adbPath)
				cancel()
				candidates = prioritizeMdnsCandidates(candidates, savedAddr)
				if len(candidates) > maxMdnsConnectAttempts {
					candidates = candidates[:maxMdnsConnectAttempts]
				}
				attempted := 0
				for _, addr := range candidates {
					if addr == "" || addr == savedAddr || attempted >= maxMdnsConnectAttempts {
						continue
					}
					if t, ok := lastMdnsTry[addr]; ok && time.Since(t) < discoveryInterval {
						continue
					}
					lastMdnsTry[addr] = time.Now()
					attempted++
					fresh, already := connectWirelessOutcomeWithTimeout(ctx, adbPath, addr, wirelessCandidateConnectTimeout)
					if ctx.Err() != nil {
						return nil, DeviceInfo{}, "", ctx.Err()
					}
					if fresh || already {
						activeCandidate = addr
						activeCandidateBad = false
						activeSince = time.Now()
						break
					}
				}
				if activeCandidate != "" {
					if !waitContext(ctx, 150*time.Millisecond) {
						return nil, DeviceInfo{}, "", ctx.Err()
					}
					continue
				}
			}
		}
		if time.Now().After(deadline) {
			break
		}
		wait := reconnectPollInterval
		if activeCandidate != "" {
			wait = 300 * time.Millisecond
		}
		if !waitContext(ctx, wait) {
			return nil, DeviceInfo{}, "", ctx.Err()
		}
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), adbConnectTimeout)
	_ = DisconnectAll(cleanupCtx, adbPath)
	cancel()
	return nil, DeviceInfo{}, "", fmt.Errorf("未能在 %d 秒内连接设备“%s”（身份校验未通过或设备不在线）", waitSec, candidateDisplayName(rec))
}

// ResolveUSBTarget 在当前在线 USB 设备中查找指定目标，并用实时 getprop 校验身份。
func ResolveUSBTarget(ctx context.Context, adbPath, deviceID, serial string) (*Device, DeviceInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	deviceID = strings.TrimSpace(deviceID)
	serial = strings.TrimSpace(serial)
	devices := GetDevicesContext(ctx, adbPath)
	var candidates []Device
	for _, d := range devices {
		if d.Wireless || d.State != "device" {
			continue
		}
		if serial != "" && d.Serial != serial {
			continue
		}
		candidates = append(candidates, d)
	}
	if len(candidates) == 0 {
		return nil, DeviceInfo{}, errors.New("目标 USB 设备当前未连接或已拔出")
	}
	for i := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, DeviceInfo{}, err
		}
		d := candidates[i]
		info := getDeviceInfoContext(ctx, adbPath, d)
		if ctx.Err() != nil {
			return nil, DeviceInfo{}, ctx.Err()
		}
		if info.SDK <= 0 {
			continue
		}
		if serial != "" && d.Serial != serial {
			continue
		}
		if deviceID != "" {
			matched := strings.EqualFold(strings.TrimSpace(info.SerialNo), deviceID) ||
				strings.EqualFold(strings.TrimSpace(d.Serial), deviceID)
			if !matched && strings.TrimSpace(info.SerialNo) != "" {
				continue
			}
			if !matched && strings.TrimSpace(info.SerialNo) == "" {
				continue
			}
		}
		return &d, info, nil
	}
	return nil, DeviceInfo{}, fmt.Errorf("目标 USB 设备身份校验失败（%s）", deviceID)
}

func waitContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
