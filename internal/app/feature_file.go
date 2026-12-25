package app

import (
	"context"
	"fmt"
	"os"

	"borrowmic/internal/config"
)

// featureFile 是文件互传功能在设备会话中的占位控制器：真正的 adb push/pull 子进程只在实际发起传输时按需创建，
// 这里的 worker 只阻塞等待设备代次结束，用于让“仅开启文件互传”也能维持设备连接并可被统一重连。
const featureFile featureID = "file"

func validateFileTransferFeature(paths Paths) func(*config.Config) error {
	return func(*config.Config) error {
		if _, err := os.Stat(paths.Adb); err != nil {
			return fmt.Errorf("缺少 %s，无法开启文件互传", paths.Adb)
		}
		return nil
	}
}

type fileTransferWorker struct{}

func newFileTransferWorker(_ *featureEnv) featureWorker { return &fileTransferWorker{} }

func (w *fileTransferWorker) Run(ctx context.Context, _ deviceTarget) featureOutcome {
	<-ctx.Done()
	return featureOutcome{Kind: outcomeStopped}
}
