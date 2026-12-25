package filetransfer

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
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

func mapRemotePath(remoteFS, remotePath string) string {
	s := strings.ReplaceAll(remotePath, "\\", "/")
	s = path.Clean(s)
	if s == remoteAliasPrefix || strings.HasPrefix(s, remoteAliasPrefix+"/") {
		s = remoteRoot + strings.TrimPrefix(s, remoteAliasPrefix)
	}
	if s == remoteRoot {
		return remoteFS
	}
	return filepath.Join(remoteFS, filepath.FromSlash(strings.TrimPrefix(s, remoteRoot+"/")))
}

func parseShellTokens(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		var b strings.Builder
		if s[i] == '\'' {
			i++
			for i < len(s) {
				if strings.HasPrefix(s[i:], `'\''`) {
					b.WriteByte('\'')
					i += 4
					continue
				}
				if s[i] == '\'' {
					i++
					break
				}
				b.WriteByte(s[i])
				i++
			}
		} else {
			for i < len(s) && s[i] != ' ' && s[i] != '\t' {
				b.WriteByte(s[i])
				i++
			}
		}
		out = append(out, b.String())
	}
	return out
}

// fakeADBMain 模拟 Windows adb：支持 shell 目录判断/列目录/mkdir、逐文件 push/pull 与 .sdcard 映射的假文件系统，
// 用于跨进程测试完整命令参数、真实文件复制、取消与失败路径。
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
	remoteFS := os.Getenv("FAKE_ADB_REMOTE_FS")

	if containsArg(args, "shell") {
		idx := indexArg(args, "shell")
		script := strings.Join(args[idx+1:], " ")
		switch {
		case strings.HasPrefix(script, "mkdir -p "):
			if os.Getenv("FAKE_ADB_MKDIR_FAIL") == "1" {
				fmt.Fprint(os.Stderr, "mkdir failed: Read-only file system\r\n")
				os.Exit(1)
			}
			if remoteFS != "" {
				for _, dir := range parseShellTokens(strings.TrimPrefix(script, "mkdir -p ")) {
					_ = os.MkdirAll(mapRemotePath(remoteFS, dir), 0o755)
				}
			}
		case strings.HasPrefix(script, "if [ -d "):
			rest := strings.TrimPrefix(script, "if [ -d ")
			end := strings.Index(rest, " ]; then")
			remotePath := ""
			if end >= 0 {
				tokens := parseShellTokens(rest[:end])
				if len(tokens) > 0 {
					remotePath = tokens[0]
				}
			}
			kind := "N"
			if remoteFS != "" && remotePath != "" {
				if st, err := os.Lstat(mapRemotePath(remoteFS, remotePath)); err == nil {
					if st.IsDir() {
						kind = "D"
					} else {
						kind = "F"
					}
				}
			}
			fmt.Fprintf(os.Stdout, "%s\r\n", kind)
		case strings.HasPrefix(script, "ls -1p "):
			tokens := parseShellTokens(strings.TrimPrefix(script, "ls -1p "))
			if len(tokens) == 0 || remoteFS == "" {
				return
			}
			entries, err := os.ReadDir(mapRemotePath(remoteFS, tokens[0]))
			if err != nil {
				fmt.Fprintf(os.Stderr, "ls: %v\r\n", err)
				os.Exit(1)
			}
			for _, e := range entries {
				name := e.Name()
				if e.IsDir() {
					name += "/"
				}
				fmt.Fprintf(os.Stdout, "%s\r\n", name)
			}
		}
		return
	}

	if containsArg(args, "push") {
		idx := indexArg(args, "push")
		if idx+3 >= len(args) {
			fmt.Fprint(os.Stderr, "adb: invalid push args\r\n")
			os.Exit(1)
		}
		localFile := args[idx+2]
		remoteFile := args[idx+3]
		if shouldFailFakeTransfer(remoteFile) {
			fmt.Fprint(os.Stderr, "adb: error: failed to copy: remote Permission denied\r\n")
			os.Exit(1)
		}
		data, err := os.ReadFile(localFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "adb: error: cannot open %s: %v\r\n", localFile, err)
			os.Exit(1)
		}
		if remoteFS != "" {
			dst := mapRemotePath(remoteFS, remoteFile)
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				fmt.Fprintf(os.Stderr, "adb: error: %v\r\n", err)
				os.Exit(1)
			}
			if err := os.WriteFile(dst, data, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "adb: error: %v\r\n", err)
				os.Exit(1)
			}
		}
		name := filepath.Base(localFile)
		fmt.Fprintf(os.Stdout, "%s: 25%%\r", name)
		fmt.Fprintf(os.Stdout, "%s: 50%%\r", name)
		fmt.Fprintf(os.Stdout, "%s: 1 file pushed, 0 skipped. 12.5 MB/s (%d bytes in 0.082s)\n", name, len(data))
		return
	}
	if containsArg(args, "pull") {
		idx := indexArg(args, "pull")
		if idx+4 >= len(args) {
			fmt.Fprint(os.Stderr, "adb: invalid pull args\r\n")
			os.Exit(1)
		}
		remoteFile := args[idx+3]
		localFile := args[idx+4]
		if shouldFailFakeTransfer(remoteFile) {
			fmt.Fprint(os.Stderr, "adb: error: failed to copy: remote Permission denied\r\n")
			os.Exit(1)
		}
		if remoteFS == "" {
			fmt.Fprint(os.Stderr, "adb: error: no fake remote fs\r\n")
			os.Exit(1)
		}
		data, err := os.ReadFile(mapRemotePath(remoteFS, remoteFile))
		if err != nil {
			fmt.Fprintf(os.Stderr, "adb: error: failed to stat remote object '%s': %v\r\n", remoteFile, err)
			os.Exit(1)
		}
		if err := os.MkdirAll(filepath.Dir(localFile), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "adb: error: %v\r\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(localFile, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "adb: error: %v\r\n", err)
			os.Exit(1)
		}
		name := path.Base(remoteFile)
		fmt.Fprintf(os.Stdout, "%s: 40%%\r", name)
		fmt.Fprintf(os.Stdout, "%s: 80%%\r", name)
		fmt.Fprintf(os.Stdout, "%s: 1 file pulled, 0 skipped. 8.0 MB/s (%d bytes in 0.256s)\n", name, len(data))
		return
	}
}

func shouldFailFakeTransfer(remoteFile string) bool {
	if os.Getenv("FAKE_ADB_FAIL") == "1" {
		return true
	}
	if victim := os.Getenv("FAKE_ADB_FAIL_NAME"); victim != "" && strings.Contains(remoteFile, victim) {
		return true
	}
	return false
}

func indexArg(args []string, want string) int {
	for i, a := range args {
		if a == want {
			return i
		}
	}
	return -1
}

func containsArg(args []string, want string) bool {
	return indexArg(args, want) >= 0
}

func writeTestFile(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func setupFakeADB(t *testing.T, remoteFS string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "adb.log")
	t.Setenv("GO_WANT_FAKE_ADB", "1")
	t.Setenv("FAKE_ADB_LOG", logPath)
	t.Setenv("FAKE_ADB_REMOTE_FS", remoteFS)
	return exe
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

// fakeLogPath 从测试环境读取 fake adb 日志路径（setupFakeADB 生成）。
func fakeLogPath(t *testing.T) string {
	t.Helper()
	p := os.Getenv("FAKE_ADB_LOG")
	if p == "" {
		t.Fatal("FAKE_ADB_LOG not set")
	}
	return p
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
	push := BuildPushFileArgs("SERIAL", `C:\a\中文 文件.txt`, "/sdcard/Download/目录/中文 文件.txt")
	wantPush := []string{"-s", "SERIAL", "push", "-Z", `C:\a\中文 文件.txt`, "/sdcard/Download/目录/中文 文件.txt"}
	if strings.Join(push, "|") != strings.Join(wantPush, "|") {
		t.Fatalf("push args = %v, want %v", push, wantPush)
	}
	for _, a := range push {
		if a == "-q" || a == "--sync" || a == "-a" || a == "-z" {
			t.Fatalf("push args unexpectedly contains %s: %v", a, push)
		}
	}
	pull := BuildPullFileArgs("SERIAL", "/sdcard/Download/中文 文件.txt", `C:\out\目录\中文 文件.txt`)
	wantPull := []string{"-s", "SERIAL", "pull", "-a", "-Z", "/sdcard/Download/中文 文件.txt", `C:\out\目录\中文 文件.txt`}
	if strings.Join(pull, "|") != strings.Join(wantPull, "|") {
		t.Fatalf("pull args = %v, want %v", pull, wantPull)
	}
	mkdir := BuildMkdirArgs("SERIAL", "/sdcard/My Files", "/sdcard/a'b")
	wantLast := `mkdir -p '/sdcard/My Files' '/sdcard/a'\''b'`
	if mkdir[len(mkdir)-1] != wantLast {
		t.Fatalf("mkdir args = %v, want last %q", mkdir, wantLast)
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

func TestValidateWindowsName(t *testing.T) {
	good := []string{"中文 文件.txt", "a.tar.gz", ".env", "a (1).txt", "emoji😀.jpg"}
	for _, name := range good {
		if err := ValidateWindowsName(name); err != nil {
			t.Errorf("ValidateWindowsName(%q) unexpected error: %v", name, err)
		}
	}
	bad := []string{"", ".", "..", "a/b", `a\b`, "a:b", "a*b", "a?b", `a"b`, "a<b", "a>b", "a|b", "trail.", "trail ", "CON", "con.txt", "COM1", "LPT9.log", "a\x01b"}
	for _, name := range bad {
		if err := ValidateWindowsName(name); err == nil {
			t.Errorf("ValidateWindowsName(%q) should fail", name)
		}
	}
}

func TestRenamePullTargets(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a.txt"), []byte("old"))
	writeTestFile(t, filepath.Join(dir, "a (1).txt"), []byte("old1"))
	writeTestFile(t, filepath.Join(dir, "a.tar.gz"), []byte("old"))
	writeTestFile(t, filepath.Join(dir, ".env"), []byte("old"))
	writeTestFile(t, filepath.Join(dir, "README"), []byte("old"))
	if err := os.Mkdir(filepath.Join(dir, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}

	mk := func(name string) fileOp {
		p := filepath.Join(dir, name)
		return fileOp{LocalPath: p, OriginalLocal: p, RemotePath: "/sdcard/" + name, Name: name}
	}
	plan := &transferPlan{Kind: KindPull, Files: []fileOp{
		mk("a.txt"),
		mk("a.tar.gz"),
		mk(".env"),
		mk("README"),
		mk("folder"),
		mk("fresh.txt"),
		mk("fresh.txt"), // 批内重名
		mk("a (2).txt"), // 另一个文件的原始目标应被避开
	}}
	renamePullTargets(plan)
	want := []struct {
		local   string
		renamed bool
	}{
		{"a (3).txt", true},
		{"a.tar (1).gz", true},
		{".env (1)", true},
		{"README (1)", true},
		{"folder (1)", true},
		{"fresh.txt", false},
		{"fresh (1).txt", true},
		{"a (2).txt", false},
	}
	if plan.RenamedCount != 6 {
		t.Fatalf("RenamedCount=%d", plan.RenamedCount)
	}
	for i, w := range want {
		got := filepath.Base(plan.Files[i].LocalPath)
		if got != w.local || plan.Files[i].Renamed != w.renamed {
			t.Errorf("file[%d] = %q renamed=%v; want %q renamed=%v", i, got, plan.Files[i].Renamed, w.local, w.renamed)
		}
	}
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

func TestManagerPushSingleFileCreatesRemoteDir(t *testing.T) {
	remoteFS := t.TempDir()
	exe := setupFakeADB(t, remoteFS)
	local := filepath.Join(t.TempDir(), "只有文件.txt")
	writeTestFile(t, local, []byte("solo"))

	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPush, Serial: "SER-1", LocalPaths: []string{local}, RemoteDir: "/sdcard/新建 目录"}); err != nil {
		t.Fatal(err)
	}
	if st := waitPhase(t, m, PhaseSuccess, 10*time.Second); st.BytesTotal != int64(len("solo")) || st.BytesDone != st.BytesTotal {
		t.Fatalf("state = %+v", st)
	}
	calls := readFakeLog(t, fakeLogPath(t))
	mkdirFound := false
	for _, c := range calls {
		if !containsArg(c, "shell") {
			continue
		}
		script := c[len(c)-1]
		if strings.Contains(script, "mkdir -p ") && strings.Contains(script, shellQuote("/sdcard/新建 目录")) {
			mkdirFound = true
			break
		}
	}
	if !mkdirFound {
		t.Fatalf("仅推送单文件时也应先创建手机目标目录：%v", calls)
	}
}

func TestManagerPushSuccessAndArgs(t *testing.T) {
	remoteFS := t.TempDir()
	exe := setupFakeADB(t, remoteFS)
	dir := t.TempDir()
	rootDir := filepath.Join(dir, "本地 目录")
	writeTestFile(t, filepath.Join(rootDir, "中文 文件.txt"), []byte("hello 中文"))
	writeTestFile(t, filepath.Join(rootDir, "子目录 一", "第二个.mp4"), make([]byte, 1024))
	if err := os.Mkdir(filepath.Join(rootDir, "空目录"), 0o755); err != nil {
		t.Fatal(err)
	}
	single := filepath.Join(dir, "单文件.txt")
	writeTestFile(t, single, []byte("single"))

	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPush, Serial: "SER-1", LocalPaths: []string{rootDir, single}, RemoteDir: "/sdcard/推送 目标"}); err != nil {
		t.Fatal(err)
	}
	st := waitPhase(t, m, PhaseSuccess, 10*time.Second)
	if st.Percent != 100 || st.BytesTotal != int64(len("hello 中文")+1024+len("single")) || st.BytesDone != st.BytesTotal {
		t.Fatalf("state = %+v", st)
	}
	if !strings.HasPrefix(st.Summary, "已推送 3 个文件（共 ") || !strings.HasSuffix(st.Summary, "）") {
		t.Fatalf("summary = %q", st.Summary)
	}
	if st.CurrentFile != "单文件.txt" || st.SpeedBps <= 0 || st.Kind != KindPush || st.Serial != "SER-1" || st.TaskID != 1 {
		t.Fatalf("state = %+v", st)
	}
	calls := readFakeLog(t, fakeLogPath(t))
	var pushCalls [][]string
	var mkdirScripts []string
	for _, c := range calls {
		if containsArg(c, "shell") {
			script := c[len(c)-1]
			if strings.Contains(script, "mkdir -p ") {
				mkdirScripts = append(mkdirScripts, script)
			}
			continue
		}
		if containsArg(c, "push") {
			pushCalls = append(pushCalls, c)
		}
	}
	if len(pushCalls) != 3 {
		t.Fatalf("push calls = %v", pushCalls)
	}
	if len(mkdirScripts) != 1 {
		t.Fatalf("mkdir scripts = %v", mkdirScripts)
	}
	for _, wantDir := range []string{"/sdcard/推送 目标", "/sdcard/推送 目标/本地 目录", "/sdcard/推送 目标/本地 目录/子目录 一", "/sdcard/推送 目标/本地 目录/空目录"} {
		if !strings.Contains(mkdirScripts[0], shellQuote(wantDir)) {
			t.Errorf("mkdir script missing %q: %s", wantDir, mkdirScripts[0])
		}
	}
	if ifs, err := os.Stat(mapRemotePath(remoteFS, "/sdcard/推送 目标/本地 目录/空目录")); err != nil || !ifs.IsDir() {
		t.Fatalf("empty remote dir not created: %v", err)
	}
	wantTargets := map[string]string{
		filepath.Join(rootDir, "中文 文件.txt"):        "/sdcard/推送 目标/本地 目录/中文 文件.txt",
		filepath.Join(rootDir, "子目录 一", "第二个.mp4"): "/sdcard/推送 目标/本地 目录/子目录 一/第二个.mp4",
		single: "/sdcard/推送 目标/单文件.txt",
	}
	for _, c := range pushCalls {
		if len(c) != 6 || c[2] != "push" || c[3] != "-Z" {
			t.Fatalf("push call = %v", c)
		}
		local, remote := c[4], c[5]
		wantRemote, ok := wantTargets[local]
		if !ok || remote != wantRemote {
			t.Errorf("push call local=%q remote=%q not expected", local, remote)
		}
		if strings.HasSuffix(remote, "/") {
			t.Errorf("remote target must be full file path, got %q", remote)
		}
		for _, a := range c {
			if a == "-q" || a == "--sync" || a == "-a" {
				t.Fatalf("unexpected push flag: %v", c)
			}
		}
	}
	gotData, err := os.ReadFile(mapRemotePath(remoteFS, "/sdcard/推送 目标/本地 目录/中文 文件.txt"))
	if err != nil || string(gotData) != "hello 中文" {
		t.Fatalf("remote content=%q err=%v", gotData, err)
	}
}

func TestManagerPullSuccessAndArgs(t *testing.T) {
	remoteFS := t.TempDir()
	writeTestFile(t, mapRemotePath(remoteFS, "/sdcard/下载/中文 文件.txt"), []byte("remote 中文"))
	writeTestFile(t, mapRemotePath(remoteFS, "/sdcard/下载/子目录/第二.mp4"), make([]byte, 2048))
	if err := os.MkdirAll(mapRemotePath(remoteFS, "/sdcard/下载/空目录"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := setupFakeADB(t, remoteFS)
	localOut := filepath.Join(t.TempDir(), "输出 目录")

	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPull, Serial: "SER-2", RemotePaths: []string{"/sdcard/下载"}, LocalDir: localOut}); err != nil {
		t.Fatal(err)
	}
	st := waitPhase(t, m, PhaseSuccess, 10*time.Second)
	wantBytes := int64(len("remote 中文") + 2048)
	if st.BytesDone != wantBytes || st.BytesTotal != wantBytes || st.SpeedBps < 0 || st.Percent != 100 {
		t.Fatalf("state = %+v", st)
	}
	if !strings.HasPrefix(st.Summary, "已拉取 2 个文件（共 ") || strings.Contains(st.Summary, "自动重命名") {
		t.Fatalf("summary = %q", st.Summary)
	}
	if st.CurrentFile != "中文 文件.txt" {
		t.Fatalf("currentFile = %q", st.CurrentFile)
	}
	got, err := os.ReadFile(filepath.Join(localOut, "下载", "中文 文件.txt"))
	if err != nil || string(got) != "remote 中文" {
		t.Fatalf("pulled content=%q err=%v", got, err)
	}
	if info, err := os.Stat(filepath.Join(localOut, "下载", "空目录")); err != nil || !info.IsDir() {
		t.Fatalf("empty local dir not created: %v", err)
	}
	calls := readFakeLog(t, fakeLogPath(t))
	var pullCalls [][]string
	for _, c := range calls {
		if containsArg(c, "pull") {
			pullCalls = append(pullCalls, c)
		}
	}
	if len(pullCalls) != 2 {
		t.Fatalf("pull calls = %v", pullCalls)
	}
	wantLocal := map[string]bool{
		filepath.Join(localOut, "下载", "中文 文件.txt"):     true,
		filepath.Join(localOut, "下载", "子目录", "第二.mp4"): true,
	}
	for _, c := range pullCalls {
		if len(c) != 7 || c[2] != "pull" || c[3] != "-a" || c[4] != "-Z" {
			t.Fatalf("pull call = %v", c)
		}
		if !wantLocal[c[6]] {
			t.Errorf("pull local target = %q not full expected path", c[6])
		}
		if strings.HasSuffix(c[6], string(os.PathSeparator)) {
			t.Errorf("pull local target must not be directory: %q", c[6])
		}
		if containsArg(c, "-q") {
			t.Fatalf("pull should not use -q: %v", c)
		}
	}
}

func TestManagerPullAutoRename(t *testing.T) {
	remoteFS := t.TempDir()
	writeTestFile(t, mapRemotePath(remoteFS, "/sdcard/文档/报告.txt"), []byte("new report"))
	writeTestFile(t, mapRemotePath(remoteFS, "/sdcard/文档/数据.tar.gz"), []byte("new data"))
	writeTestFile(t, mapRemotePath(remoteFS, "/sdcard/文档/.env"), []byte("new env"))
	exe := setupFakeADB(t, remoteFS)
	localOut := t.TempDir()
	docDir := filepath.Join(localOut, "文档")
	writeTestFile(t, filepath.Join(docDir, "报告.txt"), []byte("old report"))
	writeTestFile(t, filepath.Join(docDir, "报告 (1).txt"), []byte("old report 1"))
	writeTestFile(t, filepath.Join(docDir, "数据.tar.gz"), []byte("old data"))
	writeTestFile(t, filepath.Join(docDir, ".env"), []byte("old env"))

	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPull, Serial: "SER-R", RemotePaths: []string{"/sdcard/文档"}, LocalDir: localOut}); err != nil {
		t.Fatal(err)
	}
	st := waitPhase(t, m, PhaseSuccess, 10*time.Second)
	if !strings.Contains(st.Summary, "已拉取 3 个文件") || !strings.Contains(st.Summary, "其中 3 个自动重命名") {
		t.Fatalf("summary = %q", st.Summary)
	}
	check := func(rel, want string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(docDir, rel))
		if err != nil || string(b) != want {
			t.Fatalf("%s = %q, %v; want %q", rel, b, err, want)
		}
	}
	check("报告.txt", "old report")
	check("报告 (1).txt", "old report 1")
	check("报告 (2).txt", "new report")
	check("数据.tar.gz", "old data")
	check("数据.tar (1).gz", "new data")
	check(".env", "old env")
	check(".env (1)", "new env")
	if st.CurrentFile != "数据.tar (1).gz" {
		t.Fatalf("currentFile = %q", st.CurrentFile)
	}
	for _, c := range readFakeLog(t, fakeLogPath(t)) {
		if containsArg(c, "pull") && c[6] == filepath.Join(docDir, "报告.txt") {
			t.Fatalf("pull must not target original existing file: %v", c)
		}
	}
}

func TestManagerPullDirectoryConflictFails(t *testing.T) {
	remoteFS := t.TempDir()
	writeTestFile(t, mapRemotePath(remoteFS, "/sdcard/冲突/文件.txt"), []byte("x"))
	exe := setupFakeADB(t, remoteFS)
	localOut := t.TempDir()
	writeTestFile(t, filepath.Join(localOut, "冲突"), []byte("i am a file"))
	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPull, Serial: "S", RemotePaths: []string{"/sdcard/冲突"}, LocalDir: localOut}); err != nil {
		t.Fatal(err)
	}
	st := waitPhase(t, m, PhaseFailed, 10*time.Second)
	if !strings.Contains(st.Error, "同名文件占用") {
		t.Fatalf("error = %q", st.Error)
	}
	b, _ := os.ReadFile(filepath.Join(localOut, "冲突"))
	if string(b) != "i am a file" {
		t.Fatalf("existing file overwritten: %q", b)
	}
	for _, c := range readFakeLog(t, fakeLogPath(t)) {
		if containsArg(c, "pull") {
			t.Fatalf("pull should not start when directory target conflicts: %v", c)
		}
	}
}

func TestManagerRejectsSecondAndCancel(t *testing.T) {
	remoteFS := t.TempDir()
	writeTestFile(t, mapRemotePath(remoteFS, "/sdcard/Download/a.bin"), []byte("ok"))
	exe := setupFakeADB(t, remoteFS)
	t.Setenv("FAKE_ADB_SLEEP_MS", "15000")
	dir := t.TempDir()
	local := filepath.Join(dir, "slow.bin")
	writeTestFile(t, local, []byte("abc"))
	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPush, Serial: "S", LocalPaths: []string{local}, RemoteDir: "/sdcard/Download"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(Request{Kind: KindPull, Serial: "S", RemotePaths: []string{"/sdcard/Download/a.bin"}, LocalDir: dir}); err == nil {
		t.Fatal("second concurrent task should be rejected")
	}
	time.Sleep(30 * time.Millisecond)
	start := time.Now()
	_ = m.Cancel()
	st := waitPhase(t, m, PhaseCancelled, 4*time.Second)
	if time.Since(start) > 4*time.Second || st.Phase != PhaseCancelled {
		t.Fatalf("cancel took too long: %+v", st)
	}
	t.Setenv("FAKE_ADB_SLEEP_MS", "0")
	outDir := filepath.Join(dir, "out")
	if err := m.Start(Request{Kind: KindPull, Serial: "S", RemotePaths: []string{"/sdcard/Download/a.bin"}, LocalDir: outDir}); err != nil {
		t.Fatalf("start after cancel failed: %v", err)
	}
	st2 := waitPhase(t, m, PhaseSuccess, 10*time.Second)
	if st2.TaskID != 2 || st2.Kind != KindPull {
		t.Fatalf("second task = %+v", st2)
	}
	if b, err := os.ReadFile(filepath.Join(outDir, "a.bin")); err != nil || string(b) != "ok" {
		t.Fatalf("second task file=%q err=%v", b, err)
	}
}

func TestManagerFailure(t *testing.T) {
	remoteFS := t.TempDir()
	writeTestFile(t, mapRemotePath(remoteFS, "/sdcard/Download/a.txt"), []byte("x"))
	exe := setupFakeADB(t, remoteFS)
	t.Setenv("FAKE_ADB_FAIL", "1")
	localDir := t.TempDir()
	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPull, Serial: "S", RemotePaths: []string{"/sdcard/Download/a.txt"}, LocalDir: localDir}); err != nil {
		t.Fatal(err)
	}
	st := waitPhase(t, m, PhaseFailed, 10*time.Second)
	if !strings.Contains(st.Error, "Permission denied") || !strings.Contains(st.Error, "拉取「a.txt」失败（已完成 0/1 个文件）") {
		t.Fatalf("error = %q", st.Error)
	}
	if st.Summary != "" || st.Percent == 100 {
		t.Fatalf("failed state should not look complete: %+v", st)
	}
}

func TestManagerPartialFailureReportsCompletedCount(t *testing.T) {
	remoteFS := t.TempDir()
	writeTestFile(t, mapRemotePath(remoteFS, "/sdcard/Download/a.txt"), []byte("aaa"))
	writeTestFile(t, mapRemotePath(remoteFS, "/sdcard/Download/b.txt"), []byte("bbb"))
	exe := setupFakeADB(t, remoteFS)
	t.Setenv("FAKE_ADB_FAIL_NAME", "b.txt")
	localDir := t.TempDir()
	m := NewManager(exe)
	if err := m.Start(Request{Kind: KindPull, Serial: "S", RemotePaths: []string{"/sdcard/Download"}, LocalDir: localDir}); err != nil {
		t.Fatal(err)
	}
	st := waitPhase(t, m, PhaseFailed, 10*time.Second)
	if !strings.Contains(st.Error, "拉取「b.txt」失败（已完成 1/2 个文件）") {
		t.Fatalf("error = %q", st.Error)
	}
	if st.BytesDone != 3 {
		t.Fatalf("bytesDone=%d", st.BytesDone)
	}
}

func TestProgressParserSingleFile(t *testing.T) {
	items := []localItem{{path: "/sdcard/Download/a.bin", size: 100}}
	var updates []ProgressUpdate
	p := newProgressParser(KindPull, items, 100, func(up ProgressUpdate) { updates = append(updates, up) })
	p.handleLine(`a.bin: 50%`)
	p.handleLine(`a.bin: 1 file pulled, 0 skipped. 10.0 MB/s (400 bytes in 0.040s)`)
	if len(updates) < 2 {
		t.Fatalf("updates = %+v", updates)
	}
	if updates[0].CurrentPercent != 50 {
		t.Fatalf("first update = %+v", updates[0])
	}
	last := updates[len(updates)-1]
	if last.CurrentPercent != 100 || last.Summary == "" || p.bytesDone != 400 {
		t.Fatalf("last=%+v bytesDone=%d", last, p.bytesDone)
	}
}
