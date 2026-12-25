// Package filetransfer 实现借麦文件互传：仅由电脑端发起 push（电脑→手机）或 pull（手机→电脑），
// 严格单任务、按需执行 adb 子进程（空闲时不驻留任何进程），默认不压缩并保留文件时间戳。
//
// Windows 版 adb 用 basename(src) 推导目标文件名时会截断多字节中文名，因此所有传输都由本包先枚举文件、
// 预建目录，再逐文件显式传入完整源路径和完整目标路径；push 同名直接覆盖，pull 遇本地同名自动重命名。
package filetransfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

const (
	KindPush = "push"
	KindPull = "pull"

	PhaseIdle      = "idle"
	PhaseRunning   = "running"
	PhaseSuccess   = "success"
	PhaseFailed    = "failed"
	PhaseCancelled = "cancelled"

	remoteRoot        = "/sdcard"
	remoteAliasPrefix = "/storage/emulated/0"
	mkdirTimeout      = 10 * time.Second
	remoteStatTimeout = 10 * time.Second
	remoteListTimeout = 15 * time.Second
	mkdirBatchSize    = 40
)

// Request 是一次传输任务的输入。Serial 由后台按当前活动会话填写。
type Request struct {
	Kind        string
	Serial      string
	LocalPaths  []string
	RemotePaths []string
	RemoteDir   string
	LocalDir    string
}

// State 是任务状态快照，供设置页轮询展示。
type State struct {
	TaskID         int64
	Kind           string
	Phase          string
	Serial         string
	CurrentFile    string
	CurrentPercent int
	Percent        int
	BytesDone      int64
	BytesTotal     int64
	SpeedBps       int64
	ElapsedMs      int64
	Summary        string
	Error          string
}

type fileOp struct {
	LocalPath     string
	OriginalLocal string
	RemotePath    string
	Size          int64
	Name          string
	Renamed       bool
}

type transferPlan struct {
	Kind         string
	LocalDirs    []string
	RemoteDirs   []string
	Files        []fileOp
	TotalBytes   int64
	RenamedCount int
}

type localItem struct {
	path string
	size int64
}

type remoteEntry struct {
	name  string
	isDir bool
}

// NormalizeRemotePath 把手机路径规范化到 /sdcard 下，并把 /storage/emulated/0 映射为 /sdcard；
// 拒绝空路径、NUL 与任何越界（..）路径。
func NormalizeRemotePath(raw string) (string, error) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if s == "" {
		return "", errors.New("手机路径不能为空")
	}
	if strings.ContainsRune(s, 0) {
		return "", errors.New("手机路径包含无效字符")
	}
	if !strings.HasPrefix(s, "/") {
		return "", errors.New("手机路径必须以 /sdcard 开头")
	}
	if s == remoteAliasPrefix || strings.HasPrefix(s, remoteAliasPrefix+"/") {
		s = remoteRoot + strings.TrimPrefix(s, remoteAliasPrefix)
	}
	if s != remoteRoot && !strings.HasPrefix(s, remoteRoot+"/") {
		return "", errors.New("只能访问手机共享存储（/sdcard）内的路径")
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return "", errors.New("手机路径不能包含 ..")
		}
	}
	cleaned := path.Clean(s)
	if cleaned != remoteRoot && !strings.HasPrefix(cleaned, remoteRoot+"/") {
		return "", errors.New("只能访问手机共享存储（/sdcard）内的路径")
	}
	return cleaned, nil
}

func isRestrictedAndroidPath(p string) bool {
	return p == "/sdcard/Android/data" || strings.HasPrefix(p, "/sdcard/Android/data/") ||
		p == "/sdcard/Android/obb" || strings.HasPrefix(p, "/sdcard/Android/obb/")
}

// ValidateRequest 规范化并校验传输请求；push 校验本地路径存在且为绝对路径，pull 校验电脑存放目录为绝对路径。
func ValidateRequest(req Request) (Request, error) {
	req.Kind = strings.ToLower(strings.TrimSpace(req.Kind))
	req.Serial = strings.TrimSpace(req.Serial)
	if req.Serial == "" {
		return req, errors.New("当前没有活动手机会话")
	}
	switch req.Kind {
	case KindPush:
		if len(req.LocalPaths) == 0 {
			return req, errors.New("请选择要推送的电脑文件或目录")
		}
		seen := map[string]bool{}
		locals := make([]string, 0, len(req.LocalPaths))
		for _, p := range req.LocalPaths {
			p = strings.TrimSpace(p)
			if p == "" || strings.ContainsRune(p, 0) {
				return req, errors.New("电脑路径无效")
			}
			if !filepath.IsAbs(p) {
				return req, fmt.Errorf("电脑路径必须是绝对路径：%s", p)
			}
			abs := filepath.Clean(p)
			key := strings.ToLower(abs)
			if seen[key] {
				continue
			}
			seen[key] = true
			if _, err := os.Stat(abs); err != nil {
				return req, fmt.Errorf("找不到要推送的文件或目录：%s", abs)
			}
			locals = append(locals, abs)
		}
		remoteDir, err := NormalizeRemotePath(req.RemoteDir)
		if err != nil {
			return req, err
		}
		req.LocalPaths = locals
		req.RemotePaths = nil
		req.RemoteDir = remoteDir
		req.LocalDir = ""
	case KindPull:
		if len(req.RemotePaths) == 0 {
			return req, errors.New("请选择要拉取的手机文件或目录")
		}
		seen := map[string]bool{}
		remotes := make([]string, 0, len(req.RemotePaths))
		for _, p := range req.RemotePaths {
			np, err := NormalizeRemotePath(p)
			if err != nil {
				return req, err
			}
			if seen[np] {
				continue
			}
			seen[np] = true
			remotes = append(remotes, np)
		}
		localDir := strings.TrimSpace(req.LocalDir)
		if localDir == "" || strings.ContainsRune(localDir, 0) {
			return req, errors.New("请选择电脑的存放目录")
		}
		if !filepath.IsAbs(localDir) {
			return req, fmt.Errorf("电脑存放目录必须是绝对路径：%s", localDir)
		}
		localDir = filepath.Clean(localDir)
		if st, err := os.Stat(localDir); err == nil && !st.IsDir() {
			return req, fmt.Errorf("电脑存放路径不是目录：%s", localDir)
		}
		req.RemotePaths = remotes
		req.RemoteDir = ""
		req.LocalPaths = nil
		req.LocalDir = localDir
	default:
		return req, errors.New("不支持的传输类型")
	}
	return req, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// BuildMkdirArgs 生成创建手机目标目录的 adb 命令参数；目录内部使用 POSIX 单引号转义。
func BuildMkdirArgs(serial string, remoteDirs ...string) []string {
	parts := make([]string, 0, len(remoteDirs))
	for _, d := range remoteDirs {
		parts = append(parts, shellQuote(d))
	}
	return []string{"-s", serial, "shell", "mkdir -p " + strings.Join(parts, " ")}
}

// BuildPushFileArgs 生成单文件 push 参数：显式传完整手机目标文件路径，避免 Windows adb 用 basename 推导时截断中文。
// 显式 -Z 关闭压缩，不传 -q、--sync 或 -a。
func BuildPushFileArgs(serial, localFile, remoteFile string) []string {
	return []string{"-s", serial, "push", "-Z", localFile, remoteFile}
}

// BuildPullFileArgs 生成单文件 pull 参数：显式传完整本地目标文件路径，-a 保留时间戳、-Z 关闭压缩。
func BuildPullFileArgs(serial, remoteFile, localFile string) []string {
	return []string{"-s", serial, "pull", "-a", "-Z", remoteFile, localFile}
}

var (
	reProgressColon = regexp.MustCompile(`^(.*?):\s*(\d{1,3})%\s*$`)
	reProgressBrack = regexp.MustCompile(`^\[\s*(\d{1,3})%\]\s*(.+?)\s*$`)
	reFinalSummary  = regexp.MustCompile(`(?i)(\d+)\s+files?\s+(pushed|pulled),\s*(\d+)\s+skipped\.\s*([0-9.]+)\s*(B|KB|MB|GB)/s\s*\((\d+)\s+bytes\s+in\s+([0-9.]+)s\)`)
)

type progressParser struct {
	items []localItem

	fileDone       []bool
	currentIdx     int
	currentRawName string
	currentFile    string
	currentPercent int
	bytesDone      int64
	totalBytes     int64
	summary        string
	errs           []string
	tail           string
	emit           func(update ProgressUpdate)
}

// ProgressUpdate 是解析器对一次进度变化的描述。
type ProgressUpdate struct {
	CurrentFile    string
	CurrentPercent int
	Percent        int
	BytesDone      int64
	BytesTotal     int64
	SpeedBps       int64
	Summary        string
}

func newProgressParser(kind string, items []localItem, totalBytes int64, emit func(ProgressUpdate)) *progressParser {
	return &progressParser{
		items:      items,
		totalBytes: totalBytes,
		currentIdx: -1,
		fileDone:   make([]bool, len(items)),
		emit:       emit,
	}
}

func normalizeName(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "\\", "/"))
}

func (p *progressParser) matchItem(name string) int {
	if len(p.items) == 0 {
		return -1
	}
	full := normalizeName(name)
	base := full
	if idx := strings.LastIndex(full, "/"); idx >= 0 {
		base = full[idx+1:]
	}
	for i, it := range p.items {
		if p.fileDone[i] {
			continue
		}
		itemFull := normalizeName(it.path)
		itemBase := filepath.Base(it.path)
		if strings.EqualFold(base, itemBase) || full == itemFull || strings.HasSuffix(itemFull, "/"+full) {
			return i
		}
	}
	return -1
}

func (p *progressParser) handleProgress(rawName string, pct int) {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	name := strings.TrimSpace(rawName)
	p.currentRawName = name
	p.currentPercent = pct
	if len(p.items) > 0 {
		idx := p.currentIdx
		if idx < 0 || p.fileDone[idx] || !nameMatchesItem(p.items[idx].path, name) {
			idx = p.matchItem(name)
			if idx >= 0 {
				p.currentIdx = idx
			}
		}
		if idx >= 0 && idx < len(p.items) {
			p.currentFile = filepath.Base(p.items[idx].path)
			if pct >= 100 {
				p.fileDone[idx] = true
				p.currentIdx = -1
				if p.totalBytes > 0 {
					var done int64
					for i := range p.items {
						if p.fileDone[i] {
							done += p.items[i].size
						}
					}
					p.bytesDone = done
				}
			}
		} else {
			p.currentFile = filepath.Base(name)
		}
	} else {
		p.currentFile = filepath.Base(name)
	}
	p.emitProgress()
}

func nameMatchesItem(itemPath string, name string) bool {
	full := normalizeName(name)
	if full == "" {
		return false
	}
	itemFull := normalizeName(itemPath)
	base := filepath.Base(itemPath)
	return full == itemFull || strings.HasSuffix(itemFull, "/"+full) || strings.EqualFold(full, strings.ToLower(base)) || strings.EqualFold(filepath.Base(full), strings.ToLower(base))
}

func (p *progressParser) emitProgress() {
	if p.emit == nil {
		return
	}
	p.emit(ProgressUpdate{
		CurrentFile:    p.currentFile,
		CurrentPercent: p.currentPercent,
		Percent:        p.currentPercent,
		BytesDone:      p.bytesDone,
		BytesTotal:     p.totalBytes,
		Summary:        p.summary,
	})
}

func parseSpeedValue(v string, unit string) int64 {
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 {
		return 0
	}
	mult := float64(1)
	switch strings.ToUpper(unit) {
	case "KB":
		mult = 1024
	case "MB":
		mult = 1024 * 1024
	case "GB":
		mult = 1024 * 1024 * 1024
	}
	return int64(f * mult)
}

func looksLikeErrorLine(line string) bool {
	low := strings.ToLower(line)
	for _, key := range []string{"error:", "failed", "no such file", "permission denied", "cannot ", "protocol fault", "device offline", "device unauthorized", "not found"} {
		if strings.Contains(low, key) {
			return true
		}
	}
	return false
}

func (p *progressParser) handleLine(raw string) {
	line := strings.TrimSpace(strings.Trim(raw, "\x00"))
	if line == "" {
		return
	}
	if len(p.tail)+len(line) > 4000 {
		p.tail = p.tail[len(p.tail)/2:]
	}
	if p.tail != "" {
		p.tail += "\n"
	}
	p.tail += line
	if len(p.tail) > 2000 {
		p.tail = p.tail[len(p.tail)-2000:]
	}

	if full := reFinalSummary.FindStringSubmatch(line); full != nil {
		p.summary = full[0]
		if n, err := strconv.ParseInt(full[6], 10, 64); err == nil && n > 0 {
			p.bytesDone = n
			if p.totalBytes < n {
				p.totalBytes = n
			}
		}
		p.currentPercent = 100
		if len(p.items) > 0 {
			for i := range p.fileDone {
				p.fileDone[i] = true
			}
		}
		p.emitProgress()
		return
	}
	if m := reProgressColon.FindStringSubmatch(line); m != nil {
		if pct, err := strconv.Atoi(m[2]); err == nil {
			p.handleProgress(m[1], pct)
		}
		return
	}
	if m := reProgressBrack.FindStringSubmatch(line); m != nil {
		if pct, err := strconv.Atoi(m[1]); err == nil {
			p.handleProgress(m[2], pct)
		}
		return
	}
	if looksLikeErrorLine(line) {
		if len(p.errs) < 6 && !strings.Contains(strings.ToLower(line), "0 skipped") {
			p.errs = append(p.errs, line)
		}
	}
	if p.emit != nil {
		p.emit(ProgressUpdate{
			CurrentFile:    p.currentFile,
			CurrentPercent: p.currentPercent,
			Percent:        p.currentPercent,
			BytesDone:      p.bytesDone,
			BytesTotal:     p.totalBytes,
			Summary:        p.summary,
		})
	}
}

// progressWriter 把 adb 以 \r 或 \n 刷新的进度分段后交给解析器。
type progressWriter struct {
	mu  sync.Mutex
	buf []byte
	p   *progressParser
}

func (w *progressWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range b {
		if c == '\r' || c == '\n' {
			if len(w.buf) > 0 {
				w.p.handleLine(string(w.buf))
				w.buf = w.buf[:0]
			}
			continue
		}
		w.buf = append(w.buf, c)
	}
	return len(b), nil
}

func (w *progressWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		w.p.handleLine(string(w.buf))
		w.buf = w.buf[:0]
	}
}

// Manager 管理单个文件传输任务；空闲时只有状态与锁，不创建 goroutine 或子进程。
type Manager struct {
	adbPath string
	logf    func(kind, text string)

	mu        sync.Mutex
	state     State
	running   bool
	cancel    context.CancelFunc
	cancelReq bool
	done      chan struct{}
	nextID    int64
	startedAt time.Time
	finished  bool
}

func NewManager(adbPath string) *Manager {
	return &Manager{adbPath: adbPath, state: State{Phase: PhaseIdle}}
}

func (m *Manager) SetLogger(fn func(kind, text string)) {
	m.mu.Lock()
	m.logf = fn
	m.mu.Unlock()
}

func (m *Manager) log(kind, text string) {
	m.mu.Lock()
	fn := m.logf
	m.mu.Unlock()
	if fn != nil {
		fn(kind, text)
	}
}

// State 返回当前或最近一次任务的状态。
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.state
	if m.running && !m.startedAt.IsZero() {
		st.ElapsedMs = time.Since(m.startedAt).Milliseconds()
	}
	if st.Kind == "" {
		st.Kind = ""
	}
	if st.Phase == "" {
		st.Phase = PhaseIdle
	}
	return st
}

// Start 校验并启动一个传输任务；已有任务运行时拒绝。调用后立即返回，进度通过 State 查询。
func (m *Manager) Start(req Request) error {
	norm, err := ValidateRequest(req)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return errors.New("当前已有传输任务正在进行，请等待完成或先取消")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.nextID++
	m.running = true
	m.finished = false
	m.cancel = cancel
	m.cancelReq = false
	m.done = make(chan struct{})
	m.startedAt = time.Now()
	m.state = State{
		TaskID:      m.nextID,
		Kind:        norm.Kind,
		Phase:       PhaseRunning,
		Serial:      norm.Serial,
		CurrentFile: "",
	}
	done := m.done
	m.mu.Unlock()
	kindText := "推送"
	if norm.Kind == KindPull {
		kindText = "拉取"
	}
	sourceCount := len(norm.LocalPaths)
	if norm.Kind == KindPull {
		sourceCount = len(norm.RemotePaths)
	}
	m.log("info", fmt.Sprintf("开始文件%s：%d 个来源路径。", kindText, sourceCount))

	go func() {
		defer close(done)
		plan, err := m.buildPlan(ctx, norm)
		if err != nil {
			m.finishEarly(ctx, err, kindText)
			return
		}
		if norm.Kind == KindPush {
			m.mu.Lock()
			if m.running {
				m.state.BytesTotal = plan.TotalBytes
			}
			m.mu.Unlock()
		}
		state, summary, errText := m.execute(ctx, cancel, norm, plan)
		m.mu.Lock()
		cancelledByUser := m.cancelReq
		if cancelledByUser || (ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) && errText == "已取消传输") {
			state.Phase = PhaseCancelled
			state.Error = ""
			state.Summary = "已取消传输"
		} else if errText != "" {
			state.Phase = PhaseFailed
			state.Error = errText
			state.Summary = ""
		} else {
			state.Phase = PhaseSuccess
			state.Error = ""
			if summary != "" {
				state.Summary = summary
			}
			if state.Summary == "" {
				state.Summary = "传输完成"
			}
			state.Percent = 100
			state.CurrentPercent = 100
		}
		state.TaskID = m.state.TaskID
		state.Kind = norm.Kind
		state.Serial = norm.Serial
		state.ElapsedMs = time.Since(m.startedAt).Milliseconds()
		m.state = state
		m.running = false
		m.cancel = nil
		m.finished = true
		finalLogKind := "ok"
		finalLogText := fmt.Sprintf("文件%s完成：%s（耗时 %.1f 秒）", kindText, state.Summary, float64(state.ElapsedMs)/1000)
		if state.Phase == PhaseCancelled {
			finalLogKind = "warn"
			finalLogText = fmt.Sprintf("已取消文件%s。", kindText)
		} else if state.Phase == PhaseFailed {
			finalLogKind = "error"
			finalLogText = fmt.Sprintf("文件%s失败：%s", kindText, state.Error)
		}
		m.mu.Unlock()
		m.log(finalLogKind, finalLogText)
	}()

	return nil
}

func (m *Manager) finishEarly(ctx context.Context, err error, kindText string) {
	m.mu.Lock()
	state := m.state
	cancelled := m.cancelReq || errors.Is(ctx.Err(), context.Canceled)
	if cancelled {
		state.Phase = PhaseCancelled
		state.Summary = "已取消传输"
	} else {
		state.Phase = PhaseFailed
		if kindText == "拉取" {
			state.Error = fmt.Sprintf("读取要拉取的手机文件失败：%v", err)
		} else {
			state.Error = fmt.Sprintf("读取要推送的电脑文件失败：%v", err)
		}
	}
	state.ElapsedMs = time.Since(m.startedAt).Milliseconds()
	m.state = state
	m.running = false
	m.cancel = nil
	m.finished = true
	errText := state.Error
	m.mu.Unlock()
	if cancelled {
		m.log("warn", fmt.Sprintf("已取消文件%s。", kindText))
	} else {
		m.log("error", errText)
	}
}

func (m *Manager) buildPlan(ctx context.Context, req Request) (*transferPlan, error) {
	if req.Kind == KindPush {
		return m.buildPushPlan(ctx, req)
	}
	return m.buildPullPlan(ctx, req)
}

func (m *Manager) buildPushPlan(ctx context.Context, req Request) (*transferPlan, error) {
	plan := &transferPlan{Kind: KindPush}
	seenRemoteDir := map[string]bool{}
	addRemoteDir := func(dir string) {
		if dir == "" || seenRemoteDir[dir] {
			return
		}
		seenRemoteDir[dir] = true
		plan.RemoteDirs = append(plan.RemoteDirs, dir)
	}
	// 即使只推送单个文件也要确保手机接收目录存在（目录可能已在手机上被删除）。
	addRemoteDir(req.RemoteDir)
	for _, root := range req.LocalPaths {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		st, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			op := fileOp{
				LocalPath:     root,
				OriginalLocal: root,
				RemotePath:    path.Join(req.RemoteDir, filepath.Base(root)),
				Size:          st.Size(),
				Name:          filepath.Base(root),
			}
			plan.Files = append(plan.Files, op)
			plan.TotalBytes += op.Size
			continue
		}
		remoteRoot := path.Join(req.RemoteDir, filepath.Base(root))
		addRemoteDir(remoteRoot)
		err = filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				return walkErr
			}
			if p == root {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(rel)
			if d.IsDir() {
				addRemoteDir(path.Join(remoteRoot, relSlash))
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			op := fileOp{
				LocalPath:     p,
				OriginalLocal: p,
				RemotePath:    path.Join(remoteRoot, relSlash),
				Size:          info.Size(),
				Name:          d.Name(),
			}
			plan.Files = append(plan.Files, op)
			plan.TotalBytes += op.Size
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func (m *Manager) runShell(ctx context.Context, serial, script string, timeout time.Duration) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, m.adbPath, "-s", serial, "shell", script)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if cctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("adb shell 超时")
		}
		msg := strings.TrimSpace(out.String())
		if msg == "" {
			msg = err.Error()
		}
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return "", errors.New(msg)
	}
	return out.String(), nil
}

func (m *Manager) remoteKind(ctx context.Context, serial, remotePath string) (isDir bool, exists bool, err error) {
	script := fmt.Sprintf("if [ -d %s ]; then echo D; elif [ -e %s ]; then echo F; else echo N; fi", shellQuote(remotePath), shellQuote(remotePath))
	out, err := m.runShell(ctx, serial, script, remoteStatTimeout)
	if err != nil {
		return false, false, err
	}
	lines := splitShellLines(out)
	if len(lines) == 0 {
		return false, false, nil
	}
	switch strings.TrimSpace(lines[len(lines)-1]) {
	case "D":
		return true, true, nil
	case "F":
		return false, true, nil
	default:
		return false, false, nil
	}
}

func splitShellLines(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}

func parseRemoteEntries(raw, current string) []remoteEntry {
	dirs := make([]remoteEntry, 0, 32)
	files := make([]remoteEntry, 0, 32)
	for _, line := range splitShellLines(raw) {
		if line == "." || line == ".." {
			continue
		}
		isDir := strings.HasSuffix(line, "/")
		name := strings.TrimSuffix(line, "/")
		if name == "" || name == "." || name == ".." {
			continue
		}
		if strings.Contains(name, "/") {
			continue
		}
		full := path.Join(current, name)
		if restricted := isRestrictedAndroidPath(full); restricted {
			continue
		}
		if current == "/sdcard/Android" && (name == "data" || name == "obb") {
			continue
		}
		e := remoteEntry{name: name, isDir: isDir}
		if isDir {
			dirs = append(dirs, e)
		} else {
			files = append(files, e)
		}
	}
	less := func(list []remoteEntry) {
		sort.SliceStable(list, func(i, j int) bool {
			li, lj := strings.ToLower(list[i].name), strings.ToLower(list[j].name)
			if li == lj {
				return list[i].name < list[j].name
			}
			return li < lj
		})
	}
	less(dirs)
	less(files)
	return append(dirs, files...)
}

func (m *Manager) listRemoteDir(ctx context.Context, serial, remoteDir string) ([]remoteEntry, error) {
	out, err := m.runShell(ctx, serial, "ls -1p "+shellQuote(remoteDir), remoteListTimeout)
	if err != nil {
		return nil, fmt.Errorf("读取手机目录失败（%s）：%v", remoteDir, err)
	}
	return parseRemoteEntries(out, remoteDir), nil
}

var reservedWindowsNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// ValidateWindowsName 校验手机文件名能否作为单个 Windows 路径段保存；拒绝非法字符、保留设备名及尾随空格/点。
func ValidateWindowsName(name string) error {
	if name == "" || name == "." || name == ".." {
		return errors.New("文件名不能为空或为 . / ..")
	}
	for _, r := range name {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return fmt.Errorf("文件名包含 Windows 不允许的字符：%s", name)
		}
	}
	if strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
		return fmt.Errorf("文件名不能以空格或点结尾：%s", name)
	}
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	if reservedWindowsNames[strings.ToUpper(base)] {
		return fmt.Errorf("文件名是 Windows 保留名称：%s", name)
	}
	return nil
}

func (m *Manager) buildPullPlan(ctx context.Context, req Request) (*transferPlan, error) {
	plan := &transferPlan{Kind: KindPull}
	seenLocalDir := map[string]bool{}
	addLocalDir := func(dir string) {
		key := canonicalLocalKey(dir)
		if dir == "" || seenLocalDir[key] {
			return
		}
		seenLocalDir[key] = true
		plan.LocalDirs = append(plan.LocalDirs, dir)
	}
	var walkDir func(remoteDir, localDir string) error
	walkDir = func(remoteDir, localDir string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if isRestrictedAndroidPath(remoteDir) {
			return errors.New("系统限制访问 Android/data 与 Android/obb 目录")
		}
		addLocalDir(localDir)
		entries, err := m.listRemoteDir(ctx, req.Serial, remoteDir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := ValidateWindowsName(e.name); err != nil {
				return fmt.Errorf("手机文件无法保存到电脑：%v", err)
			}
			childRemote := path.Join(remoteDir, e.name)
			childLocal := filepath.Join(localDir, e.name)
			if e.isDir {
				if err := walkDir(childRemote, childLocal); err != nil {
					return err
				}
				continue
			}
			plan.Files = append(plan.Files, fileOp{
				LocalPath:     childLocal,
				OriginalLocal: childLocal,
				RemotePath:    childRemote,
				Name:          e.name,
			})
		}
		return nil
	}
	for _, rootRemote := range req.RemotePaths {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if isRestrictedAndroidPath(rootRemote) {
			return nil, errors.New("系统限制访问 Android/data 与 Android/obb 目录")
		}
		isDir, exists, err := m.remoteKind(ctx, req.Serial, rootRemote)
		if err != nil {
			return nil, fmt.Errorf("读取手机路径失败（%s）：%v", rootRemote, err)
		}
		if !exists {
			return nil, fmt.Errorf("手机上找不到：%s", rootRemote)
		}
		base := path.Base(rootRemote)
		if err := ValidateWindowsName(base); err != nil {
			return nil, fmt.Errorf("手机文件无法保存到电脑：%v", err)
		}
		targetLocal := filepath.Join(req.LocalDir, base)
		if isDir {
			if err := walkDir(rootRemote, targetLocal); err != nil {
				return nil, err
			}
		} else {
			plan.Files = append(plan.Files, fileOp{
				LocalPath:     targetLocal,
				OriginalLocal: targetLocal,
				RemotePath:    rootRemote,
				Name:          base,
			})
		}
	}
	if err := checkPlannedLocalDirs(plan.LocalDirs); err != nil {
		return nil, err
	}
	renamePullTargets(plan)
	return plan, nil
}

func canonicalLocalKey(p string) string {
	return strings.ToLower(filepath.Clean(p))
}

func localPathExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func checkPlannedLocalDirs(dirs []string) error {
	for _, dir := range dirs {
		if st, err := os.Lstat(dir); err == nil {
			if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
				return fmt.Errorf("电脑路径已被同名文件占用，无法创建目录：%s", dir)
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("检查电脑目录失败（%s）：%v", dir, err)
		}
	}
	return nil
}

func splitStemExt(path string) (stem, ext string) {
	base := filepath.Base(path)
	ext = filepath.Ext(base)
	stem = strings.TrimSuffix(base, ext)
	if stem == "" {
		return base, ""
	}
	return stem, ext
}

func renamePullTargets(plan *transferPlan) {
	original := make(map[string]bool, len(plan.Files))
	for _, op := range plan.Files {
		original[canonicalLocalKey(op.OriginalLocal)] = true
	}
	assigned := make(map[string]bool, len(plan.Files))
	for i := range plan.Files {
		op := &plan.Files[i]
		origKey := canonicalLocalKey(op.OriginalLocal)
		if !assigned[origKey] && !localPathExists(op.OriginalLocal) {
			op.LocalPath = op.OriginalLocal
			op.Renamed = false
			assigned[origKey] = true
			continue
		}
		stem, ext := splitStemExt(op.OriginalLocal)
		dir := filepath.Dir(op.OriginalLocal)
		for n := 1; ; n++ {
			cand := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, n, ext))
			key := canonicalLocalKey(cand)
			if original[key] || assigned[key] || localPathExists(cand) {
				continue
			}
			op.LocalPath = cand
			op.Renamed = true
			plan.RenamedCount++
			assigned[key] = true
			break
		}
		op.Name = filepath.Base(op.LocalPath)
	}
}

func formatByteSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	v := float64(n)
	idx := -1
	for v >= 1024 && idx < len(units)-1 {
		v /= 1024
		idx++
	}
	return fmt.Sprintf("%.1f %s", v, units[idx])
}

func (m *Manager) execute(ctx context.Context, cancel context.CancelFunc, req Request, plan *transferPlan) (State, string, string) {
	defer cancel()
	if req.Kind == KindPush {
		if err := m.ensureRemoteDirs(ctx, req.Serial, plan.RemoteDirs); err != nil {
			if ctx.Err() != nil {
				return m.currentFor(req), "已取消传输", ""
			}
			return m.currentFor(req), "", err.Error()
		}
	} else {
		if err := os.MkdirAll(req.LocalDir, 0o755); err != nil {
			return m.currentFor(req), "", fmt.Sprintf("创建电脑存放目录失败：%v", err)
		}
		for _, dir := range plan.LocalDirs {
			if st, err := os.Lstat(dir); err == nil && (st.Mode()&os.ModeSymlink != 0 || !st.IsDir()) {
				return m.currentFor(req), "", fmt.Sprintf("电脑路径已被同名文件占用，无法创建目录：%s", dir)
			}
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return m.currentFor(req), "", fmt.Sprintf("创建电脑目录失败（%s）：%v", dir, err)
			}
		}
	}

	totalFiles := len(plan.Files)
	completedFiles := 0
	var completedBytes int64
	var totalBytes int64
	if req.Kind == KindPush {
		totalBytes = plan.TotalBytes
	}

	for i := range plan.Files {
		op := plan.Files[i]
		if ctx.Err() != nil {
			st := m.currentFor(req)
			st.BytesDone = completedBytes
			st.BytesTotal = totalBytes
			st.Summary = ""
			return st, "已取消传输", ""
		}
		m.updateProgress(req, op.Name, 0, completedFiles, completedBytes, totalBytes, totalFiles, op.Size)
		itemPath := op.LocalPath
		if req.Kind == KindPull {
			itemPath = op.RemotePath
		}
		parser := newProgressParser(req.Kind, []localItem{{path: itemPath, size: op.Size}}, op.Size, func(up ProgressUpdate) {
			m.updateProgress(req, op.Name, up.CurrentPercent, completedFiles, completedBytes, totalBytes, totalFiles, op.Size)
		})
		pw := &progressWriter{p: parser}
		var args []string
		if req.Kind == KindPush {
			args = BuildPushFileArgs(req.Serial, op.LocalPath, op.RemotePath)
		} else {
			args = BuildPullFileArgs(req.Serial, op.RemotePath, op.LocalPath)
		}
		cmd := exec.CommandContext(ctx, m.adbPath, args...)
		cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
		cmd.Stdout = pw
		cmd.Stderr = pw
		cmd.WaitDelay = time.Second
		runErr := cmd.Run()
		pw.Flush()

		if ctx.Err() != nil {
			st := m.currentFor(req)
			st.CurrentFile = op.Name
			st.BytesDone = completedBytes
			st.BytesTotal = totalBytes
			st.Summary = ""
			return st, "已取消传输", ""
		}
		if runErr != nil {
			msg := transferErrorMessage(parser, runErr)
			action := "推送"
			if req.Kind == KindPull {
				action = "拉取"
			}
			errText := fmt.Sprintf("%s「%s」失败（已完成 %d/%d 个文件）：%s", action, op.Name, completedFiles, totalFiles, msg)
			st := m.currentFor(req)
			st.CurrentFile = op.Name
			st.CurrentPercent = parser.currentPercent
			st.BytesDone = completedBytes
			st.BytesTotal = totalBytes
			st.Summary = ""
			return st, "", errText
		}
		completedFiles++
		fileBytes := op.Size
		if req.Kind == KindPull {
			fileBytes = 0
			if info, err := os.Stat(op.LocalPath); err == nil {
				fileBytes = info.Size()
			} else if parser.bytesDone > 0 {
				fileBytes = parser.bytesDone
			}
		}
		completedBytes += fileBytes
		if req.Kind == KindPush && completedBytes > totalBytes {
			totalBytes = completedBytes
		}
		m.setCompleted(req, op.Name, completedFiles, completedBytes, totalBytes, totalFiles)
	}

	if req.Kind == KindPull {
		totalBytes = completedBytes
	}
	st := m.currentFor(req)
	st.BytesDone = completedBytes
	st.BytesTotal = totalBytes
	st.Percent = 100
	st.CurrentPercent = 100
	if len(plan.Files) > 0 {
		st.CurrentFile = plan.Files[len(plan.Files)-1].Name
	}
	if st.ElapsedMs > 0 && completedBytes > 0 {
		st.SpeedBps = completedBytes * 1000 / st.ElapsedMs
	}
	var summary string
	if req.Kind == KindPush {
		summary = fmt.Sprintf("已推送 %d 个文件（共 %s）", completedFiles, formatByteSize(completedBytes))
	} else {
		if plan.RenamedCount > 0 {
			summary = fmt.Sprintf("已拉取 %d 个文件（共 %s，其中 %d 个自动重命名）", completedFiles, formatByteSize(completedBytes), plan.RenamedCount)
		} else {
			summary = fmt.Sprintf("已拉取 %d 个文件（共 %s）", completedFiles, formatByteSize(completedBytes))
		}
	}
	st.Summary = summary
	return st, summary, ""
}

func transferErrorMessage(parser *progressParser, runErr error) string {
	msg := ""
	if len(parser.errs) > 0 {
		msg = strings.Join(parser.errs, "；")
	}
	if msg == "" {
		msg = strings.TrimSpace(parser.tail)
	}
	if msg == "" {
		msg = runErr.Error()
	}
	if len(msg) > 500 {
		msg = msg[len(msg)-500:]
	}
	return msg
}

func (m *Manager) updateProgress(req Request, name string, currentPercent, completedFiles int, completedBytes, totalBytes int64, totalFiles int, currentSize int64) {
	if currentPercent < 0 {
		currentPercent = 0
	}
	if currentPercent > 100 {
		currentPercent = 100
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running {
		return
	}
	m.state.CurrentFile = name
	m.state.CurrentPercent = currentPercent
	elapsed := time.Since(m.startedAt).Milliseconds()
	m.state.ElapsedMs = elapsed
	if req.Kind == KindPush {
		if totalFiles == 0 || totalBytes == 0 {
			m.state.BytesDone = completedBytes
			m.state.BytesTotal = totalBytes
			m.state.Percent = 100
			return
		}
		done := completedBytes
		if completedFiles < totalFiles && currentSize > 0 {
			done += currentSize * int64(currentPercent) / 100
		}
		if done > totalBytes {
			done = totalBytes
		}
		m.state.BytesDone = done
		m.state.BytesTotal = totalBytes
		m.state.Percent = int(done * 100 / totalBytes)
		if elapsed > 0 && done > 0 {
			m.state.SpeedBps = done * 1000 / elapsed
		}
		return
	}
	if totalFiles > 0 {
		pct := (completedFiles*100 + currentPercent) / totalFiles
		if pct > 100 {
			pct = 100
		}
		m.state.Percent = pct
	}
	m.state.BytesDone = completedBytes
	m.state.BytesTotal = totalBytes
	if elapsed > 0 && completedBytes > 0 {
		m.state.SpeedBps = completedBytes * 1000 / elapsed
	}
}

func (m *Manager) setCompleted(req Request, name string, completedFiles int, completedBytes, totalBytes int64, totalFiles int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running {
		return
	}
	m.state.CurrentFile = name
	m.state.CurrentPercent = 100
	m.state.BytesDone = completedBytes
	m.state.ElapsedMs = time.Since(m.startedAt).Milliseconds()
	if req.Kind == KindPull {
		if totalFiles > 0 {
			m.state.Percent = completedFiles * 100 / totalFiles
		}
	} else if totalBytes > 0 {
		m.state.Percent = int(completedBytes * 100 / totalBytes)
	}
	m.state.BytesTotal = totalBytes
	if m.state.ElapsedMs > 0 && completedBytes > 0 {
		m.state.SpeedBps = completedBytes * 1000 / m.state.ElapsedMs
	}
}

func (m *Manager) currentFor(req Request) State {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.state
	st.TaskID = m.state.TaskID
	st.Kind = req.Kind
	st.Serial = req.Serial
	st.ElapsedMs = time.Since(m.startedAt).Milliseconds()
	return st
}

func (m *Manager) ensureRemoteDirs(ctx context.Context, serial string, remoteDirs []string) error {
	for start := 0; start < len(remoteDirs); start += mkdirBatchSize {
		end := start + mkdirBatchSize
		if end > len(remoteDirs) {
			end = len(remoteDirs)
		}
		if err := m.ensureRemoteDirBatch(ctx, serial, remoteDirs[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) ensureRemoteDirBatch(ctx context.Context, serial string, remoteDirs []string) error {
	if len(remoteDirs) == 0 {
		return nil
	}
	mctx, cancel := context.WithTimeout(ctx, mkdirTimeout)
	defer cancel()
	args := BuildMkdirArgs(serial, remoteDirs...)
	cmd := exec.CommandContext(mctx, m.adbPath, args...)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if mctx.Err() != nil {
		return fmt.Errorf("创建手机目录超时：%s", remoteDirs[0])
	}
	msg := strings.TrimSpace(out.String())
	if msg == "" {
		msg = err.Error()
	}
	if len(msg) > 400 {
		msg = msg[len(msg)-400:]
	}
	return fmt.Errorf("创建手机目录失败（%s）：%s", remoteDirs[0], msg)
}

// Cancel 取消正在运行的任务；没有任务时为空操作。取消只结束 adb 客户端子进程，不关闭 ADB server。
func (m *Manager) Cancel() error {
	m.mu.Lock()
	cancel := m.cancel
	running := m.running
	if running {
		m.cancelReq = true
	}
	m.mu.Unlock()
	if running && cancel != nil {
		cancel()
	}
	return nil
}

// Wait 等待当前任务结束（已空闲时立即返回）。
func (m *Manager) Wait() {
	m.mu.Lock()
	done := m.done
	running := m.running
	m.mu.Unlock()
	if running && done != nil {
		<-done
	}
}

// Shutdown 取消当前任务并等待 adb 子进程退出，用于后台退出前清理。
func (m *Manager) Shutdown(timeout time.Duration) {
	_ = m.Cancel()
	if timeout <= 0 {
		m.Wait()
		return
	}
	m.mu.Lock()
	done := m.done
	running := m.running
	m.mu.Unlock()
	if !running || done == nil {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

var _ io.Writer = (*progressWriter)(nil)
