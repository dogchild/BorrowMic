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
// 仅开启文件互传时没有 scrcpy 连接可感知断线，因此 worker 用低频 adb devices 心跳确认手机仍在线，
// 丢失后返回 outcomeDeviceLost，让会话回到统一的等待重连流程。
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
		if w.env != nil && w.env.verifyServer != nil {
			w.env.verifyServer()
		}
		var devices []adb.Device
		if w.env != nil {
			devices = adb.GetDevicesContext(ctx, w.env.paths.Adb)
		}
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
