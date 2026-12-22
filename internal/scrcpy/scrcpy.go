package scrcpy

import (
	"fmt"
	"regexp"
	"sync"
	"time"

	"borrowmic/internal/audio"
	"borrowmic/internal/console"
	"borrowmic/internal/win"
)

type Options struct {
	ScrcpyPath    string
	ScrcpyDir     string
	Serial        string
	Source        string
	Codec         string
	BitRate       int
	BufferMs      int
	ScreenOff     bool
	KeepAwake     bool
	RouteRenderID string
	Stop          <-chan struct{}
}

var reHarmlessWarn = regexp.MustCompile(`^\[server\]\s+WARN:\s+Could not get initial audio timestamp`)

func BuildArgs(o Options) []string {
	args := []string{
		"-s", o.Serial,
		"--no-video",
		// scrcpy 5.1 仅加 --no-video 仍会弹出一个标题为设备型号的小窗口；--no-window 关闭它（只隐含 --no-video-playback，不影响音频播放）
		"--no-window",
		"--audio-source=" + o.Source,
		"--audio-codec=" + o.Codec,
		fmt.Sprintf("--audio-buffer=%d", o.BufferMs),
		"--require-audio",
	}
	if o.Codec != "raw" {
		args = append(args, fmt.Sprintf("--audio-bit-rate=%dK", o.BitRate))
	}
	if o.ScreenOff || o.KeepAwake {
		// 这两个选项需要 scrcpy 的控制通道，不能与 --no-control 同用；scrcpy 窗口已由 --no-window 关闭
		if o.ScreenOff {
			args = append(args, "--turn-screen-off")
		}
		if o.KeepAwake {
			args = append(args, "--keep-active")
		}
		args = append(args, "--stay-awake")
	} else {
		args = append(args, "--no-control")
	}
	return args
}

func emit(con *console.Console, line string) {
	if reHarmlessWarn.MatchString(line) {
		return
	}
	con.Plain(line)
}

// RunOnce 启动一次 scrcpy 会话并等待它退出；返回 (退出码, 是否由用户停止, 启动错误)。
func RunOnce(o Options, con *console.Console) (int, bool, error) {
	child, err := win.StartChildProcess(o.ScrcpyPath, o.ScrcpyDir, BuildArgs(o))
	if err != nil {
		return 1, false, err
	}
	defer child.Close()
	if err := child.JobError(); err != nil {
		con.Warn(fmt.Sprintf("无法把 scrcpy.exe 纳入退出自动清理（%v）；强关窗口时可能残留 scrcpy 进程。", err))
	}

	stop := o.Stop
	if stop == nil {
		stop = make(chan struct{})
	}
	routeStop := make(chan struct{})
	var routeWG sync.WaitGroup
	if o.RouteRenderID != "" {
		routeWG.Add(1)
		go func() {
			defer routeWG.Done()
			started := time.Now()
			warned := false
			interval := 60 * time.Millisecond
			routeDone := false
			for {
				hr1 := audio.SetAppEndpoint(child.PID(), 0, 1, o.RouteRenderID)
				hr0 := audio.SetAppEndpoint(child.PID(), 0, 0, o.RouteRenderID)
				if hr1 == 0 && hr0 == 0 {
					routeDone = true
					con.Color("已把 scrcpy.exe 的音频输出单独路由到虚拟声卡（系统默认播放设备未改动）。", console.AttrDarkGray)
					break
				}
				if child.HasExited() {
					break
				}
				if !warned && time.Since(started) > 15*time.Second {
					warned = true
					interval = 2 * time.Second
					con.Warn(fmt.Sprintf("暂时未能自动把 scrcpy.exe 的输出路由到虚拟声卡（role1 HRESULT=0x%08X，role0 HRESULT=0x%08X）；继续每 2 秒重试一次，当前声音可能仍从系统默认扬声器播放。", uint32(hr1), uint32(hr0)))
				}
				timer := time.NewTimer(interval)
				select {
				case <-timer.C:
				case <-routeStop:
					timer.Stop()
					return
				case <-stop:
					timer.Stop()
					return
				}
				if routeDone || child.HasExited() {
					break
				}
			}
		}()
	}
	finishRoute := func() {
		select {
		case <-routeStop:
		default:
			close(routeStop)
		}
		routeWG.Wait()
	}

	lines := child.Lines()
	for {
		select {
		case line, ok := <-lines:
			if ok {
				emit(con, line)
				continue
			}
			// 输出管道已关闭，等进程退出结果
			select {
			case <-child.Done():
				finishRoute()
				child.Close()
				return child.ExitCode(), false, nil
			case <-stop:
				finishRoute()
				child.Close()
				return 0, true, nil
			}
		case <-child.Done():
			for line := range lines {
				emit(con, line)
			}
			finishRoute()
			child.Close()
			return child.ExitCode(), false, nil
		case <-stop:
			finishRoute()
			child.Close()
			return 0, true, nil
		}
	}
}
