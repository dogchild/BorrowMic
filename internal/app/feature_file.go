package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"borrowmic/internal/adb"
	"borrowmic/internal/config"
)

// featureFile 是文件互传功能在设备会话中的控制器：真正的 adb push/pull 子进程只在实际发起传输时按需创建。
// 麦克风或剪贴板任一开启时由 scrcpy/clipbridge 的连接感知断线，worker 只阻塞等待取消；两者都关闭（仅文件互传）时
// 没有可感知断线的连接，才用低频 adb devices 心跳确认手机仍在线，丢失后返回 outcomeDeviceLost 走统一重连。
const featureFile featureID = "file"

const (
	fileHeartbeatInterval  = 2 * time.Second
	fileHeartbeatMaxMisses = 2
)

func validateFileTransferFeature(paths Paths) func(*config.Config) error {
	return func(*config.Config) error {
		if _, err := os.Stat(paths.Adb); err != nil {
			return fmt.Errorf("缺少 %s，无法开启文件互传", paths.Adb)
		}
		return nil
	}
}

type fileTransferWorker struct {
	env *featureEnv
}

func newFileTransferWorker(env *featureEnv) featureWorker { return &fileTransferWorker{env: env} }

func (w *fileTransferWorker) Run(ctx context.Context, target deviceTarget) featureOutcome {
	serial := target.Device.Serial
	misses := 0
	ticker := time.NewTicker(fileHeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return featureOutcome{Kind: outcomeStopped}
		case <-ticker.C:
		}
		// 每轮检查最新开关状态：麦克风/剪贴板开启时不重复执行 adb 心跳，
		// 热关闭它们后自动接管，热开启后立即停掉子进程调用。
		if w.env == nil || w.env.micOrClipboardActive == nil || w.env.micOrClipboardActive() {
			misses = 0
			continue
		}
		if w.env.verifyServer != nil {
			w.env.verifyServer()
		}
		devices := adb.GetDevicesContext(ctx, w.env.paths.Adb)
		if ctx.Err() != nil {
			return featureOutcome{Kind: outcomeStopped}
		}
		online := false
		for _, d := range devices {
			if d.Serial == serial && d.State == "device" {
				online = true
				break
			}
		}
		if online {
			misses = 0
			continue
		}
		misses++
		if misses >= fileHeartbeatMaxMisses {
			return featureOutcome{Kind: outcomeDeviceLost, Err: errors.New("手机连接已断开。")}
		}
	}
}
