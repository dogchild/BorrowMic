package audio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"borrowmic/internal/config"
	"borrowmic/internal/console"
)

var (
	winmm         = windows.NewLazySystemDLL("winmm.dll")
	procPlaySound = winmm.NewProc("PlaySoundW")
	reAnalyzeMax  = regexp.MustCompile(`max_volume:\s*(-?[\d.]+)\s*dB`)
	reAnalyzeMean = regexp.MustCompile(`mean_volume:\s*(-?[\d.]+)\s*dB`)
)

type ProbeResult struct {
	Passed bool
	Detail string
	Mean   *float64
	Max    *float64
}

func FindFfmpegPath() string {
	// 只从全局 PATH 查找 ffmpeg，不保留任何机器相关的绝对路径或项目内路径。
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return ""
}

func playWAV(path string) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	const sndFilename = 0x00020000
	const sndSync = 0x0000
	procPlaySound.Call(uintptr(unsafe.Pointer(p)), 0, sndFilename|sndSync)
}

func hiddenCmd(exe string, args ...string) *exec.Cmd {
	c := exec.Command(exe, args...)
	c.WaitDelay = time.Second
	c.SysProcAttr = &windows.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	return c
}

func hiddenCmdContext(ctx context.Context, exe string, args ...string) *exec.Cmd {
	if ctx == nil {
		ctx = context.Background()
	}
	c := exec.CommandContext(ctx, exe, args...)
	c.WaitDelay = time.Second
	c.SysProcAttr = &windows.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	return c
}

func probeCtxDone(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	return ctx.Done()
}

func contextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if ctx == nil {
		time.Sleep(d)
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func TestVirtualPairLoopback(ctx context.Context, pair Pair) ProbeResult {
	if ctx != nil && ctx.Err() != nil {
		return ProbeResult{Passed: false, Detail: "已取消"}
	}
	ffmpeg := FindFfmpegPath()
	if ffmpeg == "" {
		return ProbeResult{Passed: false, Detail: "未找到 ffmpeg，无法做回环探测"}
	}
	tmp, err := os.MkdirTemp("", "borrowmic-probe-*")
	if err != nil {
		return ProbeResult{Passed: false, Detail: err.Error()}
	}
	defer os.RemoveAll(tmp)
	tone := filepath.Join(tmp, "tone.wav")
	rec := filepath.Join(tmp, "rec.wav")
	errLog := filepath.Join(tmp, "rec-err.txt")

	genCtx, genCancel := context.WithTimeout(contextOrBackground(ctx), 10*time.Second)
	gen := hiddenCmdContext(genCtx, ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "sine=frequency=1000:duration=1.2", "-ar", "48000", "-ac", "2", tone)
	out, genErr := gen.CombinedOutput()
	genCancel()
	if genErr != nil {
		return ProbeResult{Passed: false, Detail: "生成测试音失败：" + strings.TrimSpace(string(out))}
	}
	if _, err := os.Stat(tone); err != nil {
		return ProbeResult{Passed: false, Detail: "生成测试音失败"}
	}

	logFile, err := os.Create(errLog)
	if err != nil {
		return ProbeResult{Passed: false, Detail: err.Error()}
	}
	recArgs := []string{
		"-hide_banner", "-loglevel", "warning", "-y",
		"-f", "dshow", "-i", "audio=" + pair.Dshow,
		"-t", "4", "-ac", "1", "-ar", "48000", rec,
	}
	proc := hiddenCmd(ffmpeg, recArgs...)
	proc.Stderr = logFile
	if err := proc.Start(); err != nil {
		logFile.Close()
		return ProbeResult{Passed: false, Detail: "启动录音进程失败：" + err.Error()}
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- proc.Wait() }()
	waited := false
	var stopOnce sync.Once
	stopProc := func() {
		stopOnce.Do(func() {
			if !waited {
				_ = proc.Process.Kill()
				select {
				case <-waitCh:
				case <-time.After(2 * time.Second):
				}
				waited = true
			}
			_ = logFile.Close()
		})
	}
	defer stopProc()

	select {
	case <-waitCh:
		waited = true
		data, _ := os.ReadFile(errLog)
		return ProbeResult{Passed: false, Detail: "录音进程提前退出：" + strings.TrimSpace(string(data))}
	case <-time.After(1300 * time.Millisecond):
	case <-probeCtxDone(ctx):
		return ProbeResult{Passed: false, Detail: "已取消"}
	}

	oldRender0, err := GetDefaultRenderID(0)
	if err != nil || oldRender0 == "" {
		if err != nil {
			return ProbeResult{Passed: false, Detail: "无法读取当前默认播放设备（Console）：" + err.Error()}
		}
		return ProbeResult{Passed: false, Detail: "无法读取当前默认播放设备（Console）：返回空设备 ID"}
	}
	oldRender1, err := GetDefaultRenderID(1)
	if err != nil || oldRender1 == "" {
		if err != nil {
			return ProbeResult{Passed: false, Detail: "无法读取当前默认播放设备（Multimedia）：" + err.Error()}
		}
		return ProbeResult{Passed: false, Detail: "无法读取当前默认播放设备（Multimedia）：返回空设备 ID"}
	}

	var restoreErrs []string
	restore := func() {
		if hr := SetDefaultRenderID(oldRender0, 0); hr != 0 {
			restoreErrs = append(restoreErrs, fmt.Sprintf("Render[0] HRESULT=0x%08X", uint32(hr)))
		}
		if hr := SetDefaultRenderID(oldRender1, 1); hr != 0 {
			restoreErrs = append(restoreErrs, fmt.Sprintf("Render[1] HRESULT=0x%08X", uint32(hr)))
		}
	}
	switchErr := ""
	canceled := false
	func() {
		defer restore()
		if hr := SetDefaultRenderID(pair.Render.ID, 0); hr != 0 {
			switchErr = fmt.Sprintf("切换测试播放设备失败（Render[0] HRESULT=0x%08X）", uint32(hr))
			return
		}
		if hr := SetDefaultRenderID(pair.Render.ID, 1); hr != 0 {
			switchErr = fmt.Sprintf("切换测试播放设备失败（Render[1] HRESULT=0x%08X）", uint32(hr))
			return
		}
		if !sleepWithContext(ctx, 600*time.Millisecond) {
			canceled = true
			return
		}
		playWAV(tone)
		if !sleepWithContext(ctx, 700*time.Millisecond) {
			canceled = true
			return
		}
	}()
	restoreFailure := ""
	if len(restoreErrs) > 0 {
		restoreFailure = "测试后恢复默认播放设备失败（" + strings.Join(restoreErrs, "; ") + "）；请手动检查系统默认播放设备"
	}
	if switchErr != "" {
		if restoreFailure != "" {
			switchErr += "；" + restoreFailure
		}
		return ProbeResult{Passed: false, Detail: switchErr}
	}
	if restoreFailure != "" {
		return ProbeResult{Passed: false, Detail: restoreFailure}
	}
	if canceled {
		return ProbeResult{Passed: false, Detail: "已取消"}
	}

	select {
	case <-waitCh:
		waited = true
	case <-time.After(8 * time.Second):
		stopProc()
	case <-probeCtxDone(ctx):
		return ProbeResult{Passed: false, Detail: "已取消"}
	}
	if ctx != nil && ctx.Err() != nil {
		return ProbeResult{Passed: false, Detail: "已取消"}
	}
	if _, err := os.Stat(rec); err != nil {
		return ProbeResult{Passed: false, Detail: "没有生成录音文件"}
	}
	analyzeCtx, analyzeCancel := context.WithTimeout(contextOrBackground(ctx), 10*time.Second)
	analyze := hiddenCmdContext(analyzeCtx, ffmpeg, "-hide_banner", "-i", rec, "-af", "volumedetect", "-f", "null", "-")
	out, _ = analyze.CombinedOutput()
	analyzeCancel()
	text := string(out)
	var maxDb, meanDb *float64
	if m := reAnalyzeMax.FindStringSubmatch(text); len(m) == 2 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			maxDb = &v
		}
	}
	if m := reAnalyzeMean.FindStringSubmatch(text); len(m) == 2 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			meanDb = &v
		}
	}
	passed := maxDb != nil && *maxDb > -45.0
	detail := "录到的信号过低或为静音"
	if passed {
		detail = "有信号"
	}
	return ProbeResult{Passed: passed, Detail: detail, Mean: meanDb, Max: maxDb}
}

func InvokeProbe(ctx context.Context, cfg *config.Config, save func(*config.Config) error, con *console.Console) (*Pair, error) {
	con.Title("虚拟声卡回环探测")
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	pairs := GetVirtualPairs()
	if len(pairs) == 0 {
		return nil, errors.New(VirtualPairMissingMessage)
	}
	selected, err := probeVirtualPairsWith(ctx, pairs, TestVirtualPairLoopback, con)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		cfg.ProbePassed = false
		_ = save(cfg)
		return nil, err
	}
	cfg.VirtualPair = selected.Key
	cfg.ProbePassed = true
	cfg.ProbeAt = time.Now().Format("2006-01-02 15:04:05")
	if err := save(cfg); err != nil {
		return nil, err
	}
	con.Ok(fmt.Sprintf("选用虚拟声卡：%s（%s），已写入 config.json", selected.Label, selected.Key))
	return selected, nil
}

// probeVirtualPairsWith 按优先级依次测试虚拟声卡，遇到首个通过的立即返回，不再测试后面的声卡。
func probeVirtualPairsWith(ctx context.Context, pairs []Pair, test func(context.Context, Pair) ProbeResult, con *console.Console) (*Pair, error) {
	for i := range pairs {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		pair := pairs[i]
		con.PrintNoNewline(fmt.Sprintf("测试 %s：播放端 '%s' -> 录音端 '%s' ... ", pair.Key, pair.Render.Name, pair.Capture.Name))
		res := test(ctx, pair)
		if ctx != nil && ctx.Err() != nil {
			con.Plain("已取消。")
			return nil, ctx.Err()
		}
		if res.Passed {
			meanText := "nil"
			maxText := "nil"
			if res.Mean != nil {
				meanText = strconv.FormatFloat(*res.Mean, 'f', -1, 64)
			}
			if res.Max != nil {
				maxText = strconv.FormatFloat(*res.Max, 'f', -1, 64)
			}
			con.Plain(fmt.Sprintf("通过（mean %s dB / max %s dB）", meanText, maxText))
			p := pair
			return &p, nil
		}
		con.Plain(fmt.Sprintf("失败（%s）", res.Detail))
	}
	return nil, errors.New(VirtualPairProbeFailedMessage)
}
