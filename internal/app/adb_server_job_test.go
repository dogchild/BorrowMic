package app

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"borrowmic/internal/win"
)

func TestHelperSleepProcess(t *testing.T) {
	if os.Getenv("BORROWMIC_HELPER_SLEEP") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
}

func TestAdbServerJobCloseTerminatesUntrackedProcess(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperSleepProcess$")
	cmd.Env = append(os.Environ(), "BORROWMIC_HELPER_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !win.IsProcessAlive(uint32(pid)) {
		time.Sleep(10 * time.Millisecond)
	}
	if !win.IsProcessAlive(uint32(pid)) {
		t.Fatalf("helper process %d did not start", pid)
	}

	guard := &adbServerJob{}
	guard.track(&win.ServerProc{ID: pid, StartTimeUtcTicks: 123}, false)
	if guard.protected() {
		t.Fatal("untracked server must not report protected")
	}
	guard.close()
	if win.IsProcessAlive(uint32(pid)) {
		t.Fatalf("untracked server process %d is still alive after close", pid)
	}
}
