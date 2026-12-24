package app

import (
	"context"
	"errors"
	"fmt"
	"os"

	"borrowmic/internal/audio"
	"borrowmic/internal/config"
	"borrowmic/internal/console"
	"borrowmic/internal/scrcpy"
)

// micWorker 负责一个设备代次内的全部麦克风资源：虚拟声卡默认录音切换、
// scrcpy.exe 启停、按应用输出路由，以及停止/失败时的默认录音恢复。
type micWorker struct {
	env *featureEnv
}

func newMicWorker(env *featureEnv) featureWorker {
	return &micWorker{env: env}
}

func (w *micWorker) Run(ctx context.Context, target deviceTarget) featureOutcome {
	env := w.env
	opts := env.opts
	con := env.con
	fatal := func(err error) featureOutcome {
		return featureOutcome{Kind: outcomeFatal, Err: err}
	}

	cfg := env.loadConfig()
	if cfg == nil {
		cfg = config.Default()
	}
	pair := audio.FindVirtualPair(cfg.VirtualPair)
	if pair == nil {
		return fatal(errors.New(audio.VirtualPairMissingMessage))
	}

	routeID := ""
	defer func() {
		// 只要还留有本进程写入的音频备份，就说明默认录音可能被切到了虚拟声卡：
		// 无论正常停止、失败还是切换中途回滚未完成，都再尝试恢复一次（无备份时为无操作）。
		if _, err := os.Stat(env.paths.AudioState); err != nil {
			return
		}
		if _, err := audio.RestoreAudioDefaults(env.paths.AudioState, false, con); err != nil {
			con.Bad("恢复默认录音失败：" + err.Error() + "；已保留备份 " + env.paths.AudioState + "，可运行“恢复默认音频设备.cmd”。")
		}
	}()

	con.Ok(fmt.Sprintf("虚拟声卡：%s（输出端 '%s' / 录音端 '%s'）", pair.Label, pair.Render.Name, pair.Capture.Name))
	if !opts.NoSwitchDefault {
		if err := audio.SwitchAudioToVirtual(*pair, env.paths.AudioState); err != nil {
			return fatal(err)
		}
		routeID = pair.Render.ID
		con.Ok("已临时把系统默认录音（麦克风）切到虚拟声卡（默认播放/扬声器保持不变，断开或退出时自动恢复）。")
	} else {
		con.Warn("已指定 -NoSwitchDefault：不修改默认录音设备，也不自动设置 scrcpy.exe 的按应用输出路由。")
	}

	for {
		if ctx.Err() != nil {
			return featureOutcome{Kind: outcomeStopped}
		}
		if env.verifyServer != nil {
			env.verifyServer()
		}
		scOpts := scrcpy.Options{
			ScrcpyPath:    env.paths.Scrcpy,
			ScrcpyDir:     env.paths.ScrcpyDir,
			Serial:        target.Device.Serial,
			Source:        opts.Source,
			Codec:         opts.Codec,
			BitRate:       opts.BitRate,
			BufferMs:      opts.BufferMs,
			ScreenOff:     opts.ScreenOff,
			KeepAwake:     opts.KeepAwake,
			RouteRenderID: routeID,
			Stop:          ctx.Done(),
		}
		code, stopped, runErr := scrcpy.RunOnce(scOpts, con)
		if runErr != nil {
			return fatal(fmt.Errorf("启动 scrcpy 失败：%w", runErr))
		}
		if stopped || ctx.Err() != nil {
			return featureOutcome{Kind: outcomeStopped}
		}
		if code == 2 && opts.ReconnectSec > 0 {
			return featureOutcome{
				Kind: outcomeDeviceLost,
				Err:  errors.New("与手机的连接已断开（scrcpy 退出码 2）"),
			}
		}
		if code != 0 {
			logScrcpyExitHints(con)
			return fatal(fmt.Errorf("scrcpy 退出码：%d", code))
		}
		return fatal(errors.New("scrcpy 已退出。"))
	}
}

func logScrcpyExitHints(con *console.Console) {
	if con == nil {
		return
	}
	con.Plain("常见原因：")
	con.Plain("  • 手机未解锁（Android 11 必须在启动时解锁）")
	con.Plain("  • 手机上其他应用占用了麦克风（通话、录音、语音助手等）")
	con.Plain("  • 部分厂商系统（如小米）拦截了后台/ADB 采音（尝试 -Source mic-voice-communication，或在开发者选项里允许“USB 调试（安全设置）”）")
}
