package adb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"borrowmic/internal/win"
)

func TestLiveInitializeAdbServer(t *testing.T) {
	if os.Getenv("BORROWMIC_LIVE_ADB_TEST") == "" {
		t.Skip("set BORROWMIC_LIVE_ADB_TEST=1 to run live adb server tests")
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	adbPath := filepath.Clean(filepath.Join(wd, "..", "..", "scrcpy", "adb.exe"))
	if _, err := os.Stat(adbPath); err != nil {
		t.Skipf("project adb.exe not found at %s: %v", adbPath, err)
	}
	SetEnv(ServerPort)

	// 记录 5037 server PID（如果存在），确认测试没有重启其他 ADB 工具的 server
	pid5037Before := 0
	allProcs, _ := win.ListProcesses()
	for _, p := range allProcs {
		if !strings.EqualFold(p.Name, "adb.exe") {
			continue
		}
		cmd, err := win.ProcessCommandLine(p.PID)
		if err == nil && strings.Contains(cmd, "tcp:5037") {
			pid5037Before = int(p.PID)
		}
	}

	marker := filepath.Join(t.TempDir(), "adb-server.json")
	InitializeAdbServerMdnsOff(adbPath, marker, ServerPort, nil)
	if !TestAdbServerMdnsOff(adbPath, marker, ServerPort) {
		t.Fatal("marker should validate after initialization")
	}
	m, err := ReadServerMarker(marker)
	if err != nil || m.Port != ServerPort || m.PID <= 0 {
		t.Fatalf("marker=%+v err=%v", m, err)
	}
	procs := GetAdbServerProcesses(adbPath, ServerPort)
	if len(procs) == 0 {
		t.Fatal("dedicated adb server process not found")
	}
	cmd, err := win.ProcessCommandLine(uint32(procs[0].ID))
	if err != nil || !strings.Contains(cmd, "tcp:15037") {
		t.Errorf("server process command line unexpected: %q err=%v", cmd, err)
	}
	// 第二次初始化不应重启（同 PID）
	restarted := InitializeAdbServerMdnsOff(adbPath, marker, ServerPort, nil)
	if restarted {
		t.Error("second init should reuse matching server without restart")
	}
	m2, _ := ReadServerMarker(marker)
	if m2.PID != m.PID {
		t.Errorf("server PID changed unexpectedly: %d -> %d", m.PID, m2.PID)
	}

	// 独立 KILL_ON_JOB_CLOSE Job 纳入真实 server，关闭 Job 应结束该 server 并让 marker 失效
	job, err := win.NewKillOnCloseJob()
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	if err := job.Assign(uint32(m.PID)); err != nil {
		t.Fatalf("assign server %d to job: %v", m.PID, err)
	}
	job.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && win.IsProcessAlive(uint32(m.PID)) {
		time.Sleep(25 * time.Millisecond)
	}
	if win.IsProcessAlive(uint32(m.PID)) {
		t.Errorf("dedicated adb server PID %d still alive after closing job", m.PID)
	}
	if TestAdbServerMdnsOff(adbPath, marker, ServerPort) {
		t.Error("marker should become invalid after server is terminated")
	}

	if pid5037Before != 0 {
		alive := win.IsProcessAlive(uint32(pid5037Before))
		if !alive {
			t.Errorf("default 5037 adb server PID %d was killed!", pid5037Before)
		}
	}
}
