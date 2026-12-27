package audio

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"

	"borrowmic/internal/console"
	"borrowmic/internal/win"
)

const (
	propsNameFriendly = "{a45c254e-df1c-4efd-8020-67d146a850e0},14"
	propsInterface    = "{b3f8fa53-0004-438e-9003-51a46e139bfc},6"
	propsDeviceDesc   = "{a45c254e-df1c-4efd-8020-67d146a850e0},2"
)

// 部分 Windows 版本不在注册表中保存合成后的 FriendlyName。VB-CABLE 各端点
// 共用同一个接口名，只有 DeviceDesc 能区分 Input、Output 和 In 16ch。
func endpointName(friendly, iface, desc string) string {
	name := strings.TrimSpace(friendly)
	if name == "" {
		name = strings.TrimSpace(iface)
	}
	desc = strings.TrimSpace(desc)
	if name == "" {
		return desc
	}
	if strings.EqualFold(name, "VB-Audio Virtual Cable") && desc != "" && !strings.EqualFold(name, desc) {
		return desc + " (" + name + ")"
	}
	return name
}

func GetAudioEndpoints(flow string) []Endpoint {
	var prefix, sub string
	switch flow {
	case "Render":
		prefix = "{0.0.0.00000000}"
		sub = `SOFTWARE\Microsoft\Windows\CurrentVersion\MMDevices\Audio\Render`
	case "Capture":
		prefix = "{0.0.1.00000000}"
		sub = `SOFTWARE\Microsoft\Windows\CurrentVersion\MMDevices\Audio\Capture`
	default:
		return nil
	}
	root, err := registry.OpenKey(registry.LOCAL_MACHINE, sub, registry.READ)
	if err != nil {
		return nil
	}
	defer root.Close()
	names, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	sort.Strings(names)
	var out []Endpoint
	for _, leaf := range names {
		k, err := registry.OpenKey(root, leaf, registry.READ)
		if err != nil {
			continue
		}
		state, _, err := k.GetIntegerValue("DeviceState")
		if err != nil || state != 1 {
			k.Close()
			continue
		}
		pk, err := registry.OpenKey(k, "Properties", registry.READ)
		k.Close()
		if err != nil {
			continue
		}
		read := func(key string) string {
			v, _, err := pk.GetStringValue(key)
			if err != nil {
				return "" // 属性缺失或不是字符串时，允许回退到其他名称。
			}
			return v
		}
		name := endpointName(read(propsNameFriendly), read(propsInterface), read(propsDeviceDesc))
		pk.Close()
		if name == "" {
			continue
		}
		out = append(out, Endpoint{
			Name:  name,
			ID:    prefix + "." + leaf,
			Flow:  flow,
			State: int(state),
		})
	}
	return out
}

func GetVirtualPairs() []Pair {
	renders := GetAudioEndpoints("Render")
	captures := GetAudioEndpoints("Capture")
	var out []Pair
	for _, def := range PairDefs {
		var r, c *Endpoint
		for i := range renders {
			if MatchPattern(def.RenderPattern, renders[i].Name) {
				r = &renders[i]
				break
			}
		}
		for i := range captures {
			if MatchPattern(def.CapturePattern, captures[i].Name) {
				c = &captures[i]
				break
			}
		}
		if r != nil && c != nil {
			out = append(out, Pair{
				Key:     def.Key,
				Label:   def.Label,
				Render:  *r,
				Capture: *c,
				Dshow:   def.Dshow,
			})
		}
	}
	return out
}

func FindVirtualPair(preferKey string) *Pair {
	return findVirtualPair(GetVirtualPairs(), preferKey)
}

func findVirtualPair(pairs []Pair, preferKey string) *Pair {
	if len(pairs) == 0 {
		return nil
	}
	if preferKey != "" {
		for i := range pairs {
			if pairs[i].Key == preferKey {
				return &pairs[i]
			}
		}
	}
	return &pairs[0]
}

// writeAudioStateFile 通过同目录临时文件 + 覆盖 Move 原子写入，避免强杀/断电时留下半截 JSON 备份。
func writeAudioStateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".audio-state.json.*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return win.MoveFileReplace(tmp, path)
}

const (
	flowRender  = 0
	flowCapture = 1

	audioReadbackTimeout  = 2 * time.Second
	audioReadbackInterval = 50 * time.Millisecond
)

type expectedDefault struct {
	flow int
	role int
	want string
}

// waitForDefaultIDs 轮询回读指定默认设备，直到全部匹配或超时，避免只切完就假定成功。
func waitForDefaultIDs(timeout, interval time.Duration, expected []expectedDefault, get func(flow, role int) (string, error)) error {
	if len(expected) == 0 {
		return nil
	}
	flowName := func(flow int) string {
		if flow == flowRender {
			return "Render"
		}
		return "Capture"
	}
	deadline := time.Now().Add(timeout)
	var details []string
	for {
		details = details[:0]
		for _, item := range expected {
			got, err := get(item.flow, item.role)
			if err != nil {
				details = append(details, fmt.Sprintf("%s[%d] 读取失败：%v", flowName(item.flow), item.role, err))
				continue
			}
			if !strings.EqualFold(strings.TrimSpace(got), strings.TrimSpace(item.want)) {
				details = append(details, fmt.Sprintf("%s[%d] 当前=%q 预期=%q", flowName(item.flow), item.role, got, item.want))
			}
		}
		if len(details) == 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errors.New(strings.Join(details, "；"))
		}
		time.Sleep(interval)
	}
}

func SwitchAudioToVirtual(pair Pair, statePath string) error {
	state := AudioState{
		SwitchedAt:       time.Now().Format(time.RFC3339Nano),
		ProcessID:        os.Getpid(),
		VirtualCaptureID: pair.Capture.ID,
	}
	for role := 0; role <= 2; role++ {
		id, err := GetDefaultCaptureID(role)
		if err != nil {
			return err
		}
		state.Capture = append(state.Capture, RoleEndpoint{Role: role, ID: id})
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := writeAudioStateFile(statePath, data); err != nil {
		return err
	}
	// 备份写入后任何失败都自动回滚到原默认录音；若回滚也失败则保留备份并返回组合错误，
	// 让上层退出清理/用户通过“恢复默认音频设备.cmd”仍能恢复。
	rollback := func(cause error) error {
		if _, restoreErr := RestoreAudioDefaults(statePath, true, nil); restoreErr != nil {
			return fmt.Errorf("%w；自动回滚默认录音设备失败：%v", cause, restoreErr)
		}
		return cause
	}
	for role := 0; role <= 2; role++ {
		hr := SetDefaultCaptureID(pair.Capture.ID, role)
		if hr != 0 {
			return rollback(fmt.Errorf("切换默认录音设备失败，HRESULT=0x%08X", uint32(hr)))
		}
	}
	expected := make([]expectedDefault, 0, 3)
	for role := 0; role <= 2; role++ {
		expected = append(expected, expectedDefault{flow: flowCapture, role: role, want: pair.Capture.ID})
	}
	if err := waitForDefaultIDs(audioReadbackTimeout, audioReadbackInterval, expected, getDefaultID); err != nil {
		return rollback(fmt.Errorf("切换后的默认录音设备与预期不一致（%s）。", err))
	}
	return nil
}

func RestoreAudioDefaults(statePath string, quiet bool, con *console.Console) (bool, error) {
	if _, err := os.Stat(statePath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		return true, err
	}
	var state AudioState
	if err := json.Unmarshal(data, &state); err != nil {
		return true, err
	}
	hadRender := len(state.Render) > 0
	var failures []string
	renderExpected := map[int]string{}
	captureExpected := map[int]string{}
	for _, item := range state.Render {
		if item.ID == "" {
			continue
		}
		hr := SetDefaultRenderID(item.ID, item.Role)
		if hr != 0 {
			failures = append(failures, fmt.Sprintf("Render[%d] HRESULT=0x%08X", item.Role, uint32(hr)))
		} else {
			renderExpected[item.Role] = item.ID
		}
	}
	for _, item := range state.Capture {
		if item.ID == "" {
			continue
		}
		hr := SetDefaultCaptureID(item.ID, item.Role)
		if hr != 0 {
			failures = append(failures, fmt.Sprintf("Capture[%d] HRESULT=0x%08X", item.Role, uint32(hr)))
		} else {
			captureExpected[item.Role] = item.ID
		}
	}
	if len(failures) > 0 {
		return true, fmt.Errorf("恢复默认音频设备失败（%s）；已保留备份 %s，修复后可重新运行 -RestoreAudio。", strings.Join(failures, "; "), statePath)
	}
	var expected []expectedDefault
	appendExpected := func(flow int, items map[int]string) {
		roles := make([]int, 0, len(items))
		for role := range items {
			roles = append(roles, role)
		}
		sort.Ints(roles)
		for _, role := range roles {
			expected = append(expected, expectedDefault{flow: flow, role: role, want: items[role]})
		}
	}
	appendExpected(flowRender, renderExpected)
	appendExpected(flowCapture, captureExpected)
	if err := waitForDefaultIDs(audioReadbackTimeout, audioReadbackInterval, expected, getDefaultID); err != nil {
		return true, fmt.Errorf("恢复默认音频设备后回读校验未通过（%s）；已保留备份 %s，修复后可重新运行 -RestoreAudio。", err, statePath)
	}
	if !quiet && con != nil {
		if hadRender {
			con.Color("已恢复默认播放/录音设备。", console.AttrDarkGray)
		} else {
			con.Color("已恢复默认录音（麦克风）设备。", console.AttrDarkGray)
		}
	}
	if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return true, fmt.Errorf("默认设备已恢复，但删除备份文件失败（%v）；请手动删除 %s", err, statePath)
	}
	return true, nil
}
