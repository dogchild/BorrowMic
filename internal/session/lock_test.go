package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAcquireAndReleaseLock(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "session.lock")
	lock, err := acquireLock(lockPath, func(int) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if lock.Path != lockPath || lock.PID != os.Getpid() {
		t.Fatalf("unexpected lock: %+v", lock)
	}
	data, err := os.ReadFile(lockPath)
	if err != nil || strings.TrimSpace(string(data)) != itoa(lock.PID) {
		t.Fatalf("lock content=%q err=%v", string(data), err)
	}
	if _, err := os.Stat(lockPath + ".tmp"); err == nil {
		t.Fatal("unexpected tmp file")
	}
	Release(lock)
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("lock should be removed, stat err=%v", err)
	}
	// Release 不会删除内容不是自己的锁
	if err := os.WriteFile(lockPath, []byte("999999"), 0o644); err != nil {
		t.Fatal(err)
	}
	Release(lock)
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatal("Release removed another owner's lock")
	}
}

func TestAcquireRejectsActiveLock(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "session.lock")
	if err := os.WriteFile(lockPath, []byte("1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := acquireLock(lockPath, func(pid int) bool { return pid == 1234 })
	if err == nil || !strings.Contains(err.Error(), "1234") {
		t.Fatalf("expected active lock error, got %v", err)
	}
	data, _ := os.ReadFile(lockPath)
	if strings.TrimSpace(string(data)) != "1234" {
		t.Fatal("active lock must not be removed")
	}
}

func TestAcquireReplacesStaleLock(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "session.lock")
	if err := os.WriteFile(lockPath, []byte("not-a-pid"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireLock(lockPath, func(int) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if lock.PID != os.Getpid() {
		t.Fatalf("pid=%d", lock.PID)
	}
	Release(lock)
}

func TestRemoveStaleLockAndInspect(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "session.lock")
	if st := InspectLock(lockPath); st.Exists {
		t.Fatal("nonexistent lock should not exist")
	}
	if err := os.WriteFile(lockPath, []byte("999999"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := InspectLock(lockPath)
	if !st.Exists || st.Active || st.PID != 0 || st.Detail != "999999" {
		t.Fatalf("unexpected stale status: %+v", st)
	}
	RemoveStaleLock(lockPath, nil)
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatal("stale lock should be removed")
	}
}

func TestUnrelatedProcessIsNotSessionProcess(t *testing.T) {
	if IsSessionProcessAlive(os.Getpid()) {
		t.Fatalf("unrelated process PID %d must not be treated as an active session", os.Getpid())
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
