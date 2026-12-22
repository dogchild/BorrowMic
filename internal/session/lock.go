package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"phonemic/internal/console"
	"phonemic/internal/win"
)

var sessionProcessNames = map[string]bool{
	"phonemic.exe":  true,
	"phone-mic.exe": true,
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
	for attempt := 0; attempt < 3; attempt++ {
		err := win.MoveFileNoReplace(tmp, lockPath)
		if err == nil {
			return &Lock{Path: lockPath, PID: pid}, nil
		}
		if _, statErr := os.Stat(lockPath); statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return nil, err
			}
		}
		existing := readLockPID(lockPath)
		if existing > 0 && active(existing) {
			return nil, fmt.Errorf("手机话筒已经在另一个窗口运行（PID %d）。请先关闭那个窗口，或按 Ctrl+C 停止它。", existing)
		}
		// 失效的旧锁：删掉后重试抢占
		_ = os.Remove(lockPath)
		// tmp 可能被移动成功后又失败？若 tmp 已不存在，重新写
		if _, e := os.Stat(tmp); errors.Is(e, os.ErrNotExist) {
			if e := os.WriteFile(tmp, []byte(strconv.Itoa(pid)), 0o644); e != nil {
				return nil, e
			}
		}
	}
	return nil, errors.New("无法获取会话锁，请稍后重试。")
}

func EnterLock(lockPath string) (*Lock, error) {
	return acquireLock(lockPath, IsSessionProcessAlive)
}

func Release(lock *Lock) {
	if lock == nil {
		return
	}
	data, err := os.ReadFile(lock.Path)
	if err != nil {
		return
	}
	if strings.TrimSpace(string(data)) == strconv.Itoa(lock.PID) {
		_ = os.Remove(lock.Path)
	}
}

func RemoveStaleLock(lockPath string, con *console.Console) {
	if _, err := os.Stat(lockPath); err != nil {
		return
	}
	if pid := readLockPID(lockPath); pid > 0 && IsSessionProcessAlive(pid) {
		return
	}
	raw1, err := os.ReadFile(lockPath)
	if err != nil {
		return
	}
	raw2, err := os.ReadFile(lockPath)
	if err != nil {
		return
	}
	if string(raw1) == string(raw2) {
		_ = os.Remove(lockPath)
	}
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
