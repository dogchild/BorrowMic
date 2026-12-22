package win

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestStartChildProcessSuspendedJobAndResume(t *testing.T) {
	comspec := os.Getenv("COMSPEC")
	if comspec == "" {
		t.Skip("COMSPEC not set")
	}
	child, err := StartChildProcess(comspec, t.TempDir(), []string{"/d", "/c", "exit", "7"})
	if err != nil {
		t.Fatalf("StartChildProcess: %v", err)
	}
	defer child.Close()
	if err := child.JobError(); err != nil {
		t.Fatalf("child should be assigned to kill-on-close job: %v", err)
	}
	if !child.WaitForExit(5 * time.Second) {
		t.Fatal("suspended child was not resumed or did not exit")
	}
	if code := child.ExitCode(); code != 7 {
		t.Fatalf("exit code=%d want 7", code)
	}
}

func TestLineWriterHandlesLongAndSplitLines(t *testing.T) {
	lines := make(chan string, 8)
	w := &lineWriter{lines: lines, closing: make(chan struct{})}
	longLine := strings.Repeat("x", 2*1024*1024)
	payload := "first\r\n" + longLine + "\nlast-without-newline"
	for start := 0; start < len(payload); start += 4096 {
		end := start + 4096
		if end > len(payload) {
			end = len(payload)
		}
		chunk := []byte(payload[start:end])
		n, err := w.Write(chunk)
		if err != nil || n != len(chunk) {
			t.Fatalf("Write chunk: n=%d err=%v", n, err)
		}
	}
	w.Flush()
	close(lines)
	var got []string
	for line := range lines {
		got = append(got, line)
	}
	want := []string{"first", longLine, "last-without-newline"}
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line[%d] mismatch (len got=%d want=%d)", i, len(got[i]), len(want[i]))
		}
	}
}

// TestChildWaitDelayWhenDescendantHoldsPipe 验证子进程退出后，即使孙进程仍占用输出管道，
// ChildProcess 也会在 WaitDelay 内结束等待，并且 Close 能通过 Job 结束孙进程。
func TestChildWaitDelayWhenDescendantHoldsPipe(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	t.Setenv("GO_WANT_PIPE_HOLDER", "1")
	t.Setenv("GO_WANT_PIPE_PID_FILE", pidFile)
	child, err := StartChildProcess(exe, t.TempDir(), []string{"-test.run=^TestChildPipeHolderHelper$"})
	if err != nil {
		t.Fatalf("StartChildProcess: %v", err)
	}
	defer child.Close()
	if err := child.JobError(); err != nil {
		t.Fatalf("child should be in job: %v", err)
	}
	started := time.Now()
	if !child.WaitForExit(5 * time.Second) {
		t.Fatal("child exit wait hung while descendant held output pipe")
	}
	elapsed := time.Since(started)
	if elapsed < childWaitDelay-100*time.Millisecond {
		t.Fatalf("expected WaitDelay to bound pipe wait, exited after %v", elapsed)
	}
	if code := child.ExitCode(); code != 0 {
		t.Fatalf("exit code=%d want 0 (waitErr handled)", code)
	}
	var grandPID int
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			grandPID, _ = strconv.Atoi(strings.TrimSpace(string(data)))
			if grandPID > 0 {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if grandPID <= 0 {
		t.Fatal("grandchild pid file was not written")
	}
	child.Close()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && IsProcessAlive(uint32(grandPID)) {
		time.Sleep(25 * time.Millisecond)
	}
	if IsProcessAlive(uint32(grandPID)) {
		t.Fatalf("grandchild PID %d still alive after ChildProcess.Close", grandPID)
	}
}

func TestChildPipeHolderHelper(t *testing.T) {
	if os.Getenv("GO_WANT_PIPE_HOLDER") != "1" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		os.Exit(3)
	}
	grand := exec.Command(exe, "-test.run=^TestChildPipeGrandchildHelper$")
	grand.Env = append(os.Environ(), "GO_WANT_PIPE_GRANDCHILD=1")
	grand.Stdout = os.Stdout
	grand.Stderr = os.Stderr
	if err := grand.Start(); err != nil {
		os.Exit(4)
	}
	time.Sleep(300 * time.Millisecond)
	os.Exit(0)
}

func TestChildPipeGrandchildHelper(t *testing.T) {
	if os.Getenv("GO_WANT_PIPE_GRANDCHILD") != "1" {
		return
	}
	if pidFile := os.Getenv("GO_WANT_PIPE_PID_FILE"); pidFile != "" {
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o644)
	}
	time.Sleep(30 * time.Second)
}

func TestListAndQuerySelf(t *testing.T) {
	pid := uint32(os.Getpid())
	procs, err := ListProcesses()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range procs {
		if p.PID == pid {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("current process not found in ListProcesses")
	}
	path, err := FullPath(pid)
	if err != nil || path == "" {
		t.Fatalf("FullPath: %q err=%v", path, err)
	}
	if !SamePath(path, os.Args[0]) {
		// os.Args[0] may be relative; compare base at least
		if !strings.EqualFold(filepath.Base(path), filepath.Base(os.Args[0])) {
			t.Errorf("FullPath=%q args0=%q", path, os.Args[0])
		}
	}
	if !IsProcessAlive(pid) {
		t.Error("current process should be alive")
	}
	ticks, err := ProcessStartTicks(pid)
	if err != nil || ticks <= 0 {
		t.Errorf("ProcessStartTicks=%d err=%v", ticks, err)
	}
	cmd, err := ProcessCommandLine(pid)
	if err != nil {
		t.Fatalf("ProcessCommandLine: %v", err)
	}
	if !strings.Contains(strings.ToLower(cmd), strings.ToLower(filepath.Base(os.Args[0]))) {
		t.Errorf("command line does not contain test exe: %q", cmd)
	}
}

func TestSamePathCaseInsensitive(t *testing.T) {
	if !SamePath(`C:\Foo\Bar.exe`, `c:\foo\bar.exe`) {
		t.Error("Windows paths should compare case-insensitively")
	}
	if SamePath(`C:\Foo\Bar.exe`, `C:\Foo\Baz.exe`) {
		t.Error("different paths should not match")
	}
	if SamePath("", "x") {
		t.Error("empty path should not match")
	}
}

func TestFindListeningPID(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skipf("cannot listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	pid, err := FindListeningPID(uint16(port))
	if err != nil {
		t.Fatalf("FindListeningPID(%d): %v", port, err)
	}
	if pid != uint32(os.Getpid()) {
		t.Fatalf("pid=%d want %d", pid, os.Getpid())
	}
}
