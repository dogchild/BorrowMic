package filetransfer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("GO_WANT_FAKE_ADB") == "1" {
		fakeADBMain()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeADBMain 模拟 adb 命令行：记录参数并按环境变量输出进度/失败/延时，用于跨进程测试真实命令执行与取消。
func fakeADBMain() {
	args := os.Args[1:]
	if logPath := os.Getenv("FAKE_ADB_LOG"); logPath != "" {
		if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			b, _ := json.Marshal(args)
			_, _ = f.Write(append(b, '\n'))
			_ = f.Close()
		}
	}
	if sleep := os.Getenv("FAKE_ADB_SLEEP_MS"); sleep != "" {
		var ms int
		_, _ = fmt.Sscanf(sleep, "%d", &ms)
		if ms > 0 {
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
	}
	if os.Getenv("FAKE_ADB_FAIL") == "1" && (containsArg(args, "push") || containsArg(args, "pull")) {
		fmt.Fprint(os.Stderr, "adb: error: failed to copy: remote Permission denied\n")
		os.Exit(1)
	}
	if containsArg(args, "shell") {
		if os.Getenv("FAKE_ADB_MKDIR_FAIL") == "1" {
			fmt.Fprint(os.Stderr, "mkdir failed: Read-only file system\n")
			os.Exit(1)
		}
		return
	}
	if containsArg(args, "push") {
		fmt.Fprint(os.Stdout, "upload.bin: 25%\r")
		fmt.Fprint(os.Stdout, "upload.bin: 50%\r")
		fmt.Fprint(os.Stdout, "upload.bin: 1 file pushed, 0 skipped. 12.5 MB/s (1024 bytes in 0.082s)\n")
		return
	}
	if containsArg(args, "pull") {
		fmt.Fprint(os.Stdout, "remote.bin: 40%\r")
		fmt.Fprint(os.Stdout, "remote.bin: 80%\r")
		fmt.Fprint(os.Stdout, "remote.bin: 1 file pulled, 0 skipped. 8.0 MB/s (2048 bytes in 0.256s)\n")
		return
	}
}

func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func TestNormalizeRemotePath(t *testing.T) {
	ok := map[string]string{
		"/sdcard":                      "/sdcard",
		"/sdcard/":                     "/sdcard",
		"/sdcard/Download":             "/sdcard/Download",
		"/sdcard/Download/":            "/sdcard/Download",
		"/storage/emulated/0":          "/sdcard",
		"/storage/emulated/0/Pictures": "/sdcard/Pictures",
		"/sdcard/My Files/a b/c.jpg":   "/sdcard/My Files/a b/c.jpg",
		"  /sdcard/Download  ":         "/sdcard/Download",
		`\sdcard\Download`:             "/sdcard/Download",
	}
	for in, want := range ok {
		got, err := NormalizeRemotePath(in)
		if err != nil || got != want {
			t.Errorf("NormalizeRemotePath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{"", "Download", "/", "/etc", "/sdcard/../etc", "/sdcard/Movies/../Download", "/storage/emulated/0/../etc", "/sdcard/a/../../etc", "/sdcard/a\x00b"}
	for _, in := range bad {
		if got, err := NormalizeRemotePath(in); err == nil {
			t.Errorf("NormalizeRemotePath(%q) = %q; want error", in, got)
		}
	}
}

func TestBuildArgs(t *testing.T) {
	push := BuildPushArgs("SERIAL", []string{`C:\a\b.txt`, `D:\c`}, "/sdcard/Download")
	wantPush := []string{"-s", "SERIAL", "push", "-Z", `C:\a\b.txt`, `D:\c`, "/sdcard/Download/"}
	if strings.Join(push, "|") != strings.Join(wantPush, "|") {
		t.Fatalf("push args = %v, want %v", push, wantPush)
	}
	for _, a := range push {
		if a == "-q" || a == "--sync" || a == "-a" || a == "-z" {
			t.Fatalf("push args unexpectedly contains %s: %v", a, push)
		}
	}
	pull := BuildPullArgs("SERIAL", []string{"/sdcard/Download/a b.jpg"}, `C:\out`)
	wantPull := []string{"-s", "SERIAL", "pull", "-a", "-Z", "/sdcard/Download/a b.jpg", `C:\out`}
	if strings.Join(pull, "|") != strings.Join(wantPull, "|") {
		t.Fatalf("pull args = %v, want %v", pull, wantPull)
	}
	mkdir := BuildMkdirArgs("SERIAL", "/sdcard/My Files")
	if mkdir[len(mkdir)-1] != "mkdir -p '/sdcard/My Files'" {
		t.Fatalf("mkdir args = %v", mkdir)
	}
	q := shellQuote("/sdcard/a'b")
	if q != `'/sdcard/a'\''b'` {
		t.Fatalf("shellQuote = %q", q)
	}
}

func TestValidateRequest(t *testing.T) {
	dir := t.TempDir()
	local := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(local, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	req, err := ValidateRequest(Request{Kind: "push", Serial: "S", LocalPaths: []string{local, local}, RemoteDir: "/storage/emulated/0/Download"})
	if err != nil {
		t.Fatal(err)
	}
	if len(req.LocalPaths) != 1 || req.RemoteDir != "/sdcard/Download" {
		t.Fatalf("normalized = %+v", req)
	}
	if _, err := ValidateRequest(Request{Kind: "push", Serial: "S", LocalPaths: []string{"relative.txt"}, RemoteDir: "/sdcard/Download"}); err == nil {
		t.Fatal("relative local path should fail")
	}
	if _, err := ValidateRequest(Request{Kind: "push", Serial: "S", LocalPaths: []string{filepath.Join(dir, "missing")}, RemoteDir: "/sdcard/Download"}); err == nil {
		t.Fatal("missing local path should fail")
	}
	if _, err := ValidateRequest(Request{Kind: "push", Serial: "", LocalPaths: []string{local}, RemoteDir: "/sdcard/Download"}); err == nil {
		t.Fatal("missing serial should fail")
	}
	pull, err := ValidateRequest(Request{Kind: "pull", Serial: "S", RemotePaths: []string{"/storage/emulated/0/DCIM/a.jpg", "/sdcard/DCIM/a.jpg"}, LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(pull.RemotePaths) != 1 || pull.RemotePaths[0] != "/sdcard/DCIM/a.jpg" || pull.LocalDir != dir {
		t.Fatalf("pull normalized = %+v", pull)
	}
	if _, err := ValidateRequest(Request{Kind: "pull", Serial: "S", RemotePaths: []string{"/sdcard/a"}, LocalDir: "relative"}); err == nil {
		t.Fatal("relative local dir should fail")
	}
	if _, err := ValidateRequest(Request{Kind: "pull", Serial: "S", RemotePaths: []string{"/sdcard/a"}, LocalDir: local}); err == nil {
		t.Fatal("local dir pointing to file should fail")
	}
}

func readFakeLog(t *testing.T, logPath string) [][]string {
	t.Helper()
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			t.Fatalf("bad log line %q: %v", line, err)
		}
		out = append(out, args)
	}
	return out
}

func waitPhase(t *testing.T, m *Manager, want string, timeout time.Duration) State {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		st := m.State()
		if st.Phase == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for phase %q, last=%+v", want, st)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestManagerPushSuccessAndArgs(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "adb.log")
	t.Setenv("GO_WANT_FAKE_ADB", "1")
	t.Setenv("FAKE_ADB_LOG", logPath)
	dir := t.TempDir()
	local := filepath.Join(dir, "upload.bin")
	if err := os.WriteFile(local, make([]byte, 1024), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPush, Serial: "SER-1", LocalPaths: []string{local}, RemoteDir: "/sdcard/My Files"}); err != nil {
		t.Fatal(err)
	}
	st := waitPhase(t, m, PhaseSuccess, 10*time.Second)
	if st.Percent != 100 || st.BytesTotal != 1024 || st.Summary == "" || !strings.Contains(st.Summary, "1 file pushed") {
		t.Fatalf("state = %+v", st)
	}
	if st.SpeedBps <= 0 || st.Kind != KindPush || st.Serial != "SER-1" || st.TaskID != 1 {
		t.Fatalf("state = %+v", st)
	}
	calls := readFakeLog(t, logPath)
	if len(calls) != 2 {
		t.Fatalf("adb calls = %v", calls)
	}
	if !strings.Contains(strings.Join(calls[0], " "), "mkdir -p '/sdcard/My Files'") {
		t.Fatalf("mkdir call = %v", calls[0])
	}
	push := calls[1]
	joined := strings.Join(push, "|")
	for _, want := range []string{"-s|SER-1|push|-Z|", local, "|/sdcard/My Files/"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("push call missing %q: %v", want, push)
		}
	}
	if containsArg(push, "-q") || containsArg(push, "--sync") || containsArg(push, "-a") {
		t.Fatalf("unexpected push flags: %v", push)
	}
}

func TestManagerPullSuccessAndArgs(t *testing.T) {
	exe, _ := os.Executable()
	logPath := filepath.Join(t.TempDir(), "adb.log")
	t.Setenv("GO_WANT_FAKE_ADB", "1")
	t.Setenv("FAKE_ADB_LOG", logPath)
	localDir := filepath.Join(t.TempDir(), "out")
	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPull, Serial: "SER-2", RemotePaths: []string{"/sdcard/Download/remote.bin"}, LocalDir: localDir}); err != nil {
		t.Fatal(err)
	}
	st := waitPhase(t, m, PhaseSuccess, 10*time.Second)
	if st.BytesDone != 2048 || st.BytesTotal != 2048 || st.SpeedBps <= 0 || st.Percent != 100 || !strings.Contains(st.Summary, "1 file pulled") {
		t.Fatalf("state = %+v", st)
	}
	if _, err := os.Stat(localDir); err != nil {
		t.Fatalf("local dir should be created: %v", err)
	}
	calls := readFakeLog(t, logPath)
	if len(calls) != 1 {
		t.Fatalf("adb calls = %v", calls)
	}
	pull := calls[0]
	for _, want := range []string{"-s", "SER-2", "pull", "-a", "-Z", "/sdcard/Download/remote.bin", localDir} {
		found := false
		for _, a := range pull {
			if a == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("pull call %v missing %q", pull, want)
		}
	}
	if containsArg(pull, "-q") {
		t.Fatalf("pull should not use -q: %v", pull)
	}
}

func TestManagerRejectsSecondAndCancel(t *testing.T) {
	exe, _ := os.Executable()
	localDir := t.TempDir()
	local := filepath.Join(localDir, "slow.bin")
	if err := os.WriteFile(local, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO_WANT_FAKE_ADB", "1")
	t.Setenv("FAKE_ADB_SLEEP_MS", "15000")
	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPush, Serial: "S", LocalPaths: []string{local}, RemoteDir: "/sdcard/Download"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(Request{Kind: KindPull, Serial: "S", RemotePaths: []string{"/sdcard/Download/a"}, LocalDir: localDir}); err == nil {
		t.Fatal("second concurrent task should be rejected")
	}
	start := time.Now()
	_ = m.Cancel()
	st := waitPhase(t, m, PhaseCancelled, 4*time.Second)
	if time.Since(start) > 4*time.Second || st.Phase != PhaseCancelled {
		t.Fatalf("cancel took too long: %+v", st)
	}
	// 取消后允许开始新任务。
	t.Setenv("FAKE_ADB_SLEEP_MS", "0")
	if err := m.Start(Request{Kind: KindPull, Serial: "S", RemotePaths: []string{"/sdcard/Download/a"}, LocalDir: localDir}); err != nil {
		t.Fatalf("start after cancel failed: %v", err)
	}
	st2 := waitPhase(t, m, PhaseSuccess, 10*time.Second)
	if st2.TaskID != 2 || st2.Kind != KindPull {
		t.Fatalf("second task = %+v", st2)
	}
}

func TestManagerFailure(t *testing.T) {
	exe, _ := os.Executable()
	localDir := t.TempDir()
	t.Setenv("GO_WANT_FAKE_ADB", "1")
	t.Setenv("FAKE_ADB_FAIL", "1")
	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPull, Serial: "S", RemotePaths: []string{"/sdcard/Download/a"}, LocalDir: localDir}); err != nil {
		t.Fatal(err)
	}
	st := waitPhase(t, m, PhaseFailed, 10*time.Second)
	if !strings.Contains(st.Error, "Permission denied") {
		t.Fatalf("error = %q", st.Error)
	}
	if st.Summary != "" || st.Percent == 100 {
		t.Fatalf("failed state should not look complete: %+v", st)
	}
}

func TestProgressParserMultiFileAndSummary(t *testing.T) {
	items := []localItem{{path: `C:\x\a.bin`, size: 100}, {path: `C:\x\b.bin`, size: 300}}
	var updates []ProgressUpdate
	p := newProgressParser(KindPush, items, 400, func(up ProgressUpdate) { updates = append(updates, up) })
	p.handleLine(`a.bin: 50%`)
	p.handleLine(`b.bin: 50%`)
	p.handleLine(`b.bin: 2 files pushed, 0 skipped. 10.0 MB/s (400 bytes in 0.040s)`)
	if len(updates) < 3 {
		t.Fatalf("updates = %+v", updates)
	}
	if updates[0].Percent != 12 || updates[0].CurrentPercent != 50 {
		t.Fatalf("first update = %+v", updates[0])
	}
	if updates[1].Percent != 62 || updates[1].BytesDone != 250 {
		t.Fatalf("second update = %+v", updates[1])
	}
	last := updates[len(updates)-1]
	if last.Summary == "" || last.Percent != 100 || last.SpeedBps != 10*1024*1024 {
		t.Fatalf("last update = %+v", last)
	}
}
