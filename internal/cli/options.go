package cli

import (
	"fmt"
	"strconv"
	"strings"
)

type Options struct {
	Mode            string
	Serial          string
	Address         string
	Source          string
	Codec           string
	BitRate         int
	BufferMs        int
	WaitSec         int
	ReconnectSec    int
	Pair            bool
	Probe           bool
	Status          bool
	RestoreAudio    bool
	Tray            bool
	Clipboard       bool
	NoClipboard     bool
	ScreenOff       bool
	KeepAwake       bool
	NoSwitchDefault bool
	PauseOnError    bool
	Help            bool
}

func DefaultOptions() Options {
	return Options{
		Mode:         "Auto",
		Source:       "mic",
		Codec:        "opus",
		BitRate:      128,
		BufferMs:     50,
		WaitSec:      25,
		ReconnectSec: 60,
		PauseOnError: true,
	}
}

// IsDesktop 判断本次启动是否走无窗口桌面模式（常驻托盘 + 设置页）。
// 无参数默认进入桌面模式；-Tray 强制桌面模式且不自动显示设置页。
// 任何显式模式/运行参数都保留原有命令行行为，以兼容脚本与集成测试。
func IsDesktop(o *Options) bool {
	if o == nil {
		return false
	}
	if o.Tray {
		return true
	}
	if o.Pair || o.Probe || o.Status || o.RestoreAudio || o.Clipboard || o.NoClipboard ||
		o.ScreenOff || o.KeepAwake || o.NoSwitchDefault {
		return false
	}
	d := DefaultOptions()
	return o.Mode == d.Mode &&
		o.Serial == "" && o.Address == "" &&
		o.Source == d.Source && o.Codec == d.Codec &&
		o.BitRate == d.BitRate && o.BufferMs == d.BufferMs &&
		o.WaitSec == d.WaitSec && o.ReconnectSec == d.ReconnectSec
}

func Usage() string {
	return strings.TrimSpace(`用法：BorrowMic.exe [参数]

常用参数：
  -Mode Auto|Usb|Wireless   连接模式，默认 Auto
  -Serial <序列号>           指定 ADB 设备
  -Address <IP:端口>         指定无线 ADB 地址
  -Source <来源>             mic（默认）、mic-unprocessed、mic-camcorder、
                             mic-voice-recognition、mic-voice-communication
  -Codec opus|aac|flac|raw   音频编码，默认 opus
  -BitRate <32-256>          音频码率（Kbps），默认 128
  -BufferMs <10-300>         音频缓冲（毫秒），默认 50
  -WaitSec <0-180>           等待设备出现的秒数，默认 25
  -ReconnectSec <0-300>      断线后等待重连的秒数，默认 60；0 表示关闭
  -Pair                      无线 ADB 配对向导
  -Probe                     虚拟声卡回环探测
  -Status                    查看运行状态
  -RestoreAudio              恢复默认录音设备
  -Clipboard                 仅运行剪贴板双向同步（仅在手机亮屏并解锁时可用，不采集麦克风，可单独常驻）
  -Tray                      桌面模式但不自动打开设置页（仅驻留托盘；无参数启动默认显示设置页）
  -NoClipboard               本次不启动剪贴板同步（默认随借麦自动启动，仅手机亮屏并解锁时双向同步；也可在 config.json 设置 ClipboardSync=false）
  -NoSwitchDefault           不自动切换默认录音，也不设置按应用输出路由
  -ScreenOff                 实验性：启动后让手机熄屏
  -KeepAwake                 实验性：模拟用户活动防止自动锁屏
  -PauseOnError              出错退出时等待按 Enter（默认开启；-PauseOnError=false 关闭）
  -Version                   显示版本
  -Help                      显示本帮助`)
}

func Parse(args []string) (Options, error) {
	opts := DefaultOptions()

	boolFlags := map[string]*bool{
		"pair":            &opts.Pair,
		"probe":           &opts.Probe,
		"status":          &opts.Status,
		"restoreaudio":    &opts.RestoreAudio,
		"tray":            &opts.Tray,
		"clipboard":       &opts.Clipboard,
		"noclipboard":     &opts.NoClipboard,
		"screenoff":       &opts.ScreenOff,
		"keepawake":       &opts.KeepAwake,
		"noswitchdefault": &opts.NoSwitchDefault,
		"pauseonerror":    &opts.PauseOnError,
		"help":            &opts.Help,
		"h":               &opts.Help,
		"?":               &opts.Help,
	}
	stringFlags := map[string]*string{
		"mode":    &opts.Mode,
		"serial":  &opts.Serial,
		"address": &opts.Address,
		"source":  &opts.Source,
		"codec":   &opts.Codec,
	}
	intFlags := map[string]*int{
		"bitrate":      &opts.BitRate,
		"bufferms":     &opts.BufferMs,
		"waitsec":      &opts.WaitSec,
		"reconnectsec": &opts.ReconnectSec,
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "" {
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			return opts, fmt.Errorf("无法识别的参数：%s", arg)
		}
		name := strings.TrimLeft(arg, "-")
		inlineValue := ""
		hasInline := false
		if idx := strings.IndexByte(name, '='); idx >= 0 {
			inlineValue = name[idx+1:]
			name = name[:idx]
			hasInline = true
		} else if idx := strings.IndexByte(name, ':'); idx >= 0 {
			// 兼容 -Flag:$false 写法
			inlineValue = name[idx+1:]
			name = name[:idx]
			hasInline = true
		}
		key := strings.ToLower(name)

		if ptr, ok := boolFlags[key]; ok {
			val := true
			if hasInline {
				b, err := parseBool(inlineValue)
				if err != nil {
					return opts, fmt.Errorf("参数 -%s 的值无效：%s", name, inlineValue)
				}
				val = b
			} else if i+1 < len(args) && isBoolLiteral(args[i+1]) {
				b, _ := parseBool(args[i+1])
				val = b
				i++
			}
			*ptr = val
			continue
		}
		if ptr, ok := stringFlags[key]; ok {
			val := inlineValue
			if !hasInline {
				i++
				if i >= len(args) {
					return opts, fmt.Errorf("参数 -%s 缺少值", name)
				}
				val = args[i]
			}
			*ptr = val
			continue
		}
		if ptr, ok := intFlags[key]; ok {
			val := inlineValue
			if !hasInline {
				i++
				if i >= len(args) {
					return opts, fmt.Errorf("参数 -%s 缺少值", name)
				}
				val = args[i]
			}
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				return opts, fmt.Errorf("参数 -%s 的值不是整数：%s", name, val)
			}
			*ptr = n
			continue
		}
		return opts, fmt.Errorf("未知参数：%s", arg)
	}

	if err := opts.Validate(); err != nil {
		return opts, err
	}
	return opts, nil
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("invalid bool")
	}
}

func isBoolLiteral(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "false":
		return true
	default:
		return false
	}
}

func (o *Options) Validate() error {
	modes := map[string]bool{"auto": true, "usb": true, "wireless": true}
	if !modes[strings.ToLower(o.Mode)] {
		return fmt.Errorf("Mode 必须是 Auto、Usb 或 Wireless")
	}
	o.Mode = strings.ToLower(o.Mode)
	if o.Mode == "auto" {
		o.Mode = "Auto"
	} else if o.Mode == "usb" {
		o.Mode = "Usb"
	} else if o.Mode == "wireless" {
		o.Mode = "Wireless"
	}

	sources := map[string]bool{
		"mic": true, "mic-unprocessed": true, "mic-camcorder": true,
		"mic-voice-recognition": true, "mic-voice-communication": true,
	}
	if !sources[strings.ToLower(o.Source)] {
		return fmt.Errorf("Source 必须是 mic、mic-unprocessed、mic-camcorder、mic-voice-recognition 或 mic-voice-communication")
	}
	o.Source = strings.ToLower(o.Source)

	codecs := map[string]bool{"opus": true, "aac": true, "flac": true, "raw": true}
	if !codecs[strings.ToLower(o.Codec)] {
		return fmt.Errorf("Codec 必须是 opus、aac、flac 或 raw")
	}
	o.Codec = strings.ToLower(o.Codec)

	if o.BitRate < 32 || o.BitRate > 256 {
		return fmt.Errorf("BitRate 范围为 32-256")
	}
	if o.BufferMs < 10 || o.BufferMs > 300 {
		return fmt.Errorf("BufferMs 范围为 10-300")
	}
	if o.WaitSec < 0 || o.WaitSec > 180 {
		return fmt.Errorf("WaitSec 范围为 0-180")
	}
	if o.ReconnectSec < 0 || o.ReconnectSec > 300 {
		return fmt.Errorf("ReconnectSec 范围为 0-300")
	}
	if o.ScreenOff && o.KeepAwake {
		return fmt.Errorf("不能同时使用 -ScreenOff 和 -KeepAwake：前者熄屏，后者保持屏幕点亮。")
	}
	if o.Clipboard && o.NoClipboard {
		return fmt.Errorf("不能同时使用 -Clipboard 和 -NoClipboard：前者仅运行剪贴板同步，后者关闭剪贴板同步。")
	}
	if o.Tray && (o.Pair || o.Probe || o.Status || o.RestoreAudio || o.Clipboard || o.NoClipboard || o.ScreenOff || o.KeepAwake || o.NoSwitchDefault || o.Address != "" || o.Serial != "") {
		return fmt.Errorf("-Tray 不能与其他运行模式参数同时使用。")
	}
	return nil
}
