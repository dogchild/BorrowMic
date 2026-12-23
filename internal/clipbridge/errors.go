package clipbridge

import (
	"errors"
	"fmt"
)

// deviceLostError 标记由 ADB 传输、控制连接或设备端服务端进程异常导致的失败。
// 参数、文件、监听等本地错误保持普通 error，由调用方按本地重试处理。
type deviceLostError struct {
	err error
}

func (e *deviceLostError) Error() string { return e.err.Error() }
func (e *deviceLostError) Unwrap() error { return e.err }

func markDeviceLost(format string, args ...any) error {
	return &deviceLostError{err: fmt.Errorf(format, args...)}
}

// IsDeviceLost 判断错误是否应触发设备重连。
func IsDeviceLost(err error) bool {
	var target *deviceLostError
	return errors.As(err, &target)
}
