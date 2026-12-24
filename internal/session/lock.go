package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"

	"borrowmic/internal/console"
	"borrowmic/internal/win"
)

const sessionGuardMutexName = `Local\BorrowMicSessionLockGuard`

// withSessionGuard 用会话级命名互斥量串行化“检查/删除失效锁/写入新锁”的临界区，
// 避免两个进程同时清理旧锁时误删对方刚写入的新锁。命名互斥量属于 OS 线程，必须锁定线程。
func withSessionGuard(fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name, err := windows.UTF16PtrFromString(sessionGuardMutexName)
	if err != nil {
		return err
	}
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		return fmt.Errorf("创建会话锁互斥量失败：%w", err)
	}
	defer windows.CloseHandle(h)
	wait, err := windows.WaitForSingleObject(h, 5000)
	if err != nil {
		return fmt.Errorf("等待会话锁互斥量失败：%w", err)
	}
	if wait != 0x00000000 && wait != 0x00000080 {
		return errors.New("等待会话锁互斥量超时，请稍后重试。")
	}
	defer windows.ReleaseMutex(h)
	return fn()
}

var sessionProcessNames = map[string]bool{
	"borrowmic.exe": true,
}

func IsSessionProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	path, err := win.FullPath(uint32(pid))
	if err != nil || path == "" {
		return false
	}
	base := strings.ToLower(filepath.Base(path))
	return sessionProcessNames[base]
}

func readLockPID(lockPath string) int {
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

type Lock struct {
	Path string
	PID  int
}

func acquireLock(lockPath string, active func(int) bool) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		return nil, err
	}
	pid := os.Getpid()
	tmp := filepath.Join(filepath.Dir(lockPath), fmt.Sprintf("session.lock.%d.tmp", pid))
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(pid)), 0o644); err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	var lock *Lock
	err := withSessionGuard(func() error {
		for attempt := 0; attempt < 3; attempt++ {
			err := win.MoveFileNoReplace(tmp, lockPath)
			if err == nil {
				lock = &Lock{Path: lockPath, PID: pid}
				return nil
			}
			if _, statErr := os.Stat(lockPath); statErr != nil {
				if errors.Is(statErr, os.ErrNotExist) {
					return err
				}
			}
			existing := readLockPID(lockPath)
			if existing > 0 && active(existing) {
				return fmt.Errorf("借麦已经在另一个窗口运行（PID %d）。请先关闭那个窗口，或按 Ctrl+C 停止它。", existing)
			}
			// 失效的旧锁：删掉后重试抢占
			_ = os.Remove(lockPath)
			// tmp 可能被移动成功后又失败？若 tmp 已不存在，重新写
			if _, e := os.Stat(tmp); errors.Is(e, os.ErrNotExist) {
				if e := os.WriteFile(tmp, []byte(strconv.Itoa(pid)), 0o644); e != nil {
					return e
				}
			}
		}
		return errors.New("无法获取会话锁，请稍后重试。")
	})
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return nil, errors.New("无法获取会话锁，请稍后重试。")
	}
	return lock, nil
}

func EnterLock(lockPath string) (*Lock, error) {
	return acquireLock(lockPath, IsSessionProcessAlive)
}

func Release(lock *Lock) {
	if lock == nil {
		return
	}
	_ = withSessionGuard(func() error {
		data, err := os.ReadFile(lock.Path)
		if err != nil {
			return nil
		}
		if strings.TrimSpace(string(data)) == strconv.Itoa(lock.PID) {
			_ = os.Remove(lock.Path)
		}
		return nil
	})
}

func RemoveStaleLock(lockPath string, con *console.Console) {
	_ = withSessionGuard(func() error {
		if _, err := os.Stat(lockPath); err != nil {
			return nil
		}
		if pid := readLockPID(lockPath); pid > 0 && IsSessionProcessAlive(pid) {
			return nil
		}
		raw1, err := os.ReadFile(lockPath)
		if err != nil {
			return nil
		}
		raw2, err := os.ReadFile(lockPath)
		if err != nil {
			return nil
		}
		if string(raw1) == string(raw2) {
			_ = os.Remove(lockPath)
		}
		return nil
	})
}

type LockStatus struct {
	Exists bool
	PID    int
	Active bool
	Detail string
}

func InspectLock(lockPath string) LockStatus {
	if _, err := os.Stat(lockPath); err != nil {
		return LockStatus{}
	}
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return LockStatus{Exists: true, Detail: err.Error()}
	}
	raw := strings.TrimSpace(string(data))
	pid, err := strconv.Atoi(raw)
	if err == nil && pid > 0 && IsSessionProcessAlive(pid) {
		return LockStatus{Exists: true, PID: pid, Active: true, Detail: fmt.Sprintf("PID %d", pid)}
	}
	return LockStatus{Exists: true, Detail: raw}
}
