package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"borrowmic/internal/clipbridge"
	"borrowmic/internal/winclip"
)

// clipboardWorker 负责一个设备代次内的剪贴板同步实例。
// 传输级错误返回 outcomeDeviceLost 交给设备会话统一重连；本地错误在内部重试。
type clipboardWorker struct {
	env *featureEnv
}

func newClipboardWorker(env *featureEnv) featureWorker {
	return &clipboardWorker{env: env}
}

func (w *clipboardWorker) Run(ctx context.Context, target deviceTarget) featureOutcome {
	env := w.env
	con := env.con
	serial := target.Device.Serial
	serverPath := clipboardServerPath(env.paths)

	if _, err := os.Stat(serverPath); err != nil {
		return featureOutcome{Kind: outcomeFatal, Err: fmt.Errorf("剪贴板同步未启动：缺少 %s", serverPath)}
	}

	fastFailures := 0
	for {
		if ctx.Err() != nil {
			return featureOutcome{Kind: outcomeStopped}
		}
		if env.verifyServer != nil {
			env.verifyServer()
		}
		rep := clipboardReporter(con, func() bool {
			return clipboardToPhoneReady(env.paths.Adb, serial)
		})
		started := time.Now()
		err := clipbridge.Run(ctx, clipbridge.Options{
			AdbPath:    env.paths.Adb,
			AdbDir:     env.paths.ScrcpyDir,
			ScrcpyPath: env.paths.Scrcpy,
			Serial:     serial,
			ServerPath: serverPath,
		}, winclip.System{}, rep)
		if ctx.Err() != nil {
			return featureOutcome{Kind: outcomeStopped}
		}
		if err == nil {
			return featureOutcome{Kind: outcomeFatal, Err: errors.New("剪贴板同步已结束。")}
		}
		if clipbridge.IsDeviceLost(err) {
			return featureOutcome{
				Kind: outcomeDeviceLost,
				Err:  fmt.Errorf("剪贴板同步已中断：%w", err),
			}
		}
		if con != nil {
			con.Warn("剪贴板同步已停止：" + err.Error() + "（不影响其他功能，稍后自动重试）")
		}
		if time.Since(started) < 5*time.Second {
			fastFailures++
		} else {
			fastFailures = 0
		}
		if fastFailures >= 3 {
			return featureOutcome{
				Kind: outcomeFatal,
				Err:  errors.New("剪贴板同步连续多次启动失败，本功能已停止（不影响其他功能；可重新开关或重启借麦）。"),
			}
		}
		timer := time.NewTimer(3 * time.Second)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return featureOutcome{Kind: outcomeStopped}
		}
	}
}
