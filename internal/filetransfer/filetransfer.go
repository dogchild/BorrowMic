// Package filetransfer 实现借麦首版文件互传：仅由电脑端发起 push（电脑→手机）或 pull（手机→电脑），
// 严格单任务、按需执行 adb 子进程（空闲时不驻留任何进程），默认不压缩并保留文件时间戳。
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

type localItem struct {
	path string
	size int64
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

// BuildMkdirArgs 生成创建手机目标目录的 adb 命令参数。
func BuildMkdirArgs(serial, remoteDir string) []string {
	return []string{"-s", serial, "shell", "mkdir -p " + shellQuote(remoteDir)}
}

// BuildPushArgs 生成 push 命令参数：显式 -Z 关闭压缩，不传 -q 与 --sync；push 不提供保留时间戳参数，
// 时间戳由 ADB sync SEND 协议自带的 mtime 传递。
func BuildPushArgs(serial string, localPaths []string, remoteDir string) []string {
	args := []string{"-s", serial, "push", "-Z"}
	args = append(args, localPaths...)
	args = append(args, strings.TrimSuffix(remoteDir, "/")+"/")
	return args
}

// BuildPullArgs 生成 pull 命令参数：显式 -a 保留时间戳、-Z 关闭压缩，不传 -q。
func BuildPullArgs(serial string, remotePaths []string, localDir string) []string {
	args := []string{"-s", serial, "pull", "-a", "-Z"}
	args = append(args, remotePaths...)
	args = append(args, localDir)
	return args
}

// collectLocalItems 递归收集 push 路径下的文件与大小，用于计算总字节和总体进度。
func collectLocalItems(ctx context.Context, paths []string) ([]localItem, int64, error) {
	var items []localItem
	var total int64
	for _, root := range paths {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		st, err := os.Stat(root)
		if err != nil {
			return nil, 0, err
		}
		if !st.IsDir() {
			items = append(items, localItem{path: root, size: st.Size()})
			total += st.Size()
			continue
		}
		err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			items = append(items, localItem{path: p, size: info.Size()})
			total += info.Size()
			return nil
		})
		if err != nil {
			return nil, 0, err
		}
	}
	return items, total, nil
}

var (
	reProgressColon = regexp.MustCompile(`^(.*?):\s*(\d{1,3})%\s*$`)
	reProgressBrack = regexp.MustCompile(`^\[\s*(\d{1,3})%\]\s*(.+?)\s*$`)
	reFinalSummary  = regexp.MustCompile(`(?i)(\d+)\s+files?\s+(pushed|pulled),\s*(\d+)\s+skipped\.\s*([0-9.]+)\s*(B|KB|MB|GB)/s\s*\((\d+)\s+bytes\s+in\s+([0-9.]+)s\)`)
	reSummaryStart  = regexp.MustCompile(`(?i)\d+\s+files?\s+(?:pushed|pulled),`)
)

type progressParser struct {
	kind       string
	items      []localItem
	byBase     map[string][]int
	totalBytes int64
	done       bool

	fileDone       []bool
	currentIdx     int
	currentRawName string
	currentFile    string
	currentPercent int
	bytesDone      int64

	summary string
	speed   int64
	errs    []string
	tail    string
	emit    func(update ProgressUpdate)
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
	p := &progressParser{
		kind:       kind,
		items:      items,
		totalBytes: totalBytes,
		currentIdx: -1,
		emit:       emit,
		byBase:     map[string][]int{},
		fileDone:   make([]bool, len(items)),
	}
	for i, it := range items {
		base := strings.ToLower(filepath.Base(it.path))
		p.byBase[base] = append(p.byBase[base], i)
	}
	return p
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
	cands := p.byBase[base]
	if len(cands) == 0 {
		return -1
	}
	// 同名文件按顺序分配；若输出带完整路径，优先匹配路径后缀一致的未完成项。
	for _, i := range cands {
		if p.fileDone[i] {
			continue
		}
		if full != base {
			itemFull := normalizeName(p.items[i].path)
			if itemFull != full && !strings.HasSuffix(itemFull, "/"+full) {
				continue
			}
		}
		return i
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
		newIdx := -1
		if idx >= 0 && !p.fileDone[idx] && nameMatchesItem(p.items[idx].path, idx, name) {
			newIdx = idx
		} else {
			newIdx = p.matchItem(name)
			if newIdx >= 0 {
				// 切换到新文件时，adb 可能不会为上一个文件单独输出 100%，在此按已完成计入。
				if idx >= 0 && idx < len(p.items) && !p.fileDone[idx] && idx != newIdx {
					p.fileDone[idx] = true
				}
				p.currentIdx = newIdx
				idx = newIdx
			}
		}
		if idx >= 0 && idx < len(p.items) {
			p.currentFile = filepath.Base(p.items[idx].path)
			if pct >= 100 {
				p.fileDone[idx] = true
				p.currentIdx = -1
				p.recalcPushBytes()
			} else {
				p.recalcPushBytesWithCurrent(idx, pct)
			}
		} else {
			p.currentFile = filepath.Base(name)
			p.recalcPushBytes()
		}
	} else {
		p.currentFile = filepath.Base(name)
	}
	p.emitProgress()
}

func nameMatchesItem(itemPath string, idx int, name string) bool {
	full := normalizeName(name)
	if full == "" {
		return false
	}
	itemFull := normalizeName(itemPath)
	base := filepath.Base(itemPath)
	return full == itemFull || strings.HasSuffix(itemFull, "/"+full) || strings.EqualFold(full, strings.ToLower(base)) || strings.EqualFold(filepath.Base(full), strings.ToLower(base))
}

func (p *progressParser) recalcPushBytes() {
	var done int64
	for i := range p.items {
		if p.fileDone[i] {
			done += p.items[i].size
		}
	}
	p.bytesDone = done
}

func (p *progressParser) recalcPushBytesWithCurrent(idx, pct int) {
	var done int64
	for i := range p.items {
		if p.fileDone[i] {
			done += p.items[i].size
		}
	}
	done += p.items[idx].size * int64(pct) / 100
	p.bytesDone = done
}

func (p *progressParser) emitProgress() {
	if p.emit == nil {
		return
	}
	up := ProgressUpdate{
		CurrentFile:    p.currentFile,
		CurrentPercent: p.currentPercent,
		BytesDone:      p.bytesDone,
		BytesTotal:     p.totalBytes,
		SpeedBps:       p.speed,
		Summary:        p.summary,
	}
	if p.totalBytes > 0 && p.kind == KindPush {
		up.BytesDone = p.bytesDone
		if up.BytesDone > p.totalBytes {
			up.BytesDone = p.totalBytes
		}
		up.Percent = int(up.BytesDone * 100 / p.totalBytes)
	}
	p.emit(up)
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

	if m := reFinalSummary.FindStringSubmatchIndex(line); m != nil {
		full := reFinalSummary.FindStringSubmatch(line)
		p.summary = strings.TrimSpace(line[m[2]:])
		if p.summary == "" {
			p.summary = full[0]
		}
		if n, err := strconv.ParseInt(full[6], 10, 64); err == nil && n > 0 {
			p.bytesDone = n
			if p.totalBytes < n {
				p.totalBytes = n
			}
		}
		p.speed = parseSpeedValue(full[4], full[5])
		p.currentPercent = 100
		if len(p.items) > 0 {
			for i := range p.fileDone {
				p.fileDone[i] = true
			}
			if p.totalBytes > 0 {
				p.bytesDone = p.totalBytes
			}
		}
		if i := reSummaryStart.FindStringIndex(line); i != nil {
			p.summary = strings.TrimSpace(line[i[0]:])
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
	m.log("info", fmt.Sprintf("开始文件%s：%d 个来源路径。", kindText, len(norm.LocalPaths)+len(norm.RemotePaths)))

	go func() {
		defer close(done)
		var items []localItem
		var totalBytes int64
		if norm.Kind == KindPush {
			var err error
			items, totalBytes, err = collectLocalItems(ctx, norm.LocalPaths)
			if err != nil {
				m.mu.Lock()
				state := m.state
				if m.cancelReq {
					state.Phase = PhaseCancelled
					state.Summary = "已取消传输"
				} else {
					state.Phase = PhaseFailed
					state.Error = fmt.Sprintf("读取要推送的电脑文件失败：%v", err)
				}
				state.ElapsedMs = time.Since(m.startedAt).Milliseconds()
				m.state = state
				m.running = false
				m.cancel = nil
				m.finished = true
				cancelled := m.cancelReq
				errText := state.Error
				m.mu.Unlock()
				if cancelled {
					m.log("warn", "已取消文件推送。")
				} else {
					m.log("error", errText)
				}
				return
			}
			m.mu.Lock()
			if m.running {
				m.state.BytesTotal = totalBytes
			}
			m.mu.Unlock()
		}
		state, summary, errText := m.execute(ctx, cancel, norm, items, totalBytes)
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
			if state.Summary == "" {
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

func (m *Manager) execute(ctx context.Context, cancel context.CancelFunc, req Request, items []localItem, totalBytes int64) (State, string, string) {
	defer cancel()
	if req.Kind == KindPush {
		if err := m.ensureRemoteDir(ctx, req.Serial, req.RemoteDir); err != nil {
			if ctx.Err() != nil {
				return m.currentFor(req), "已取消传输", ""
			}
			return m.currentFor(req), "", err.Error()
		}
	} else {
		if err := os.MkdirAll(req.LocalDir, 0o755); err != nil {
			return m.currentFor(req), "", fmt.Sprintf("创建电脑存放目录失败：%v", err)
		}
	}

	var args []string
	if req.Kind == KindPush {
		args = BuildPushArgs(req.Serial, req.LocalPaths, req.RemoteDir)
	} else {
		args = BuildPullArgs(req.Serial, req.RemotePaths, req.LocalDir)
	}

	parser := newProgressParser(req.Kind, items, totalBytes, func(up ProgressUpdate) {
		m.mu.Lock()
		if m.running {
			if up.CurrentFile != "" {
				m.state.CurrentFile = up.CurrentFile
			}
			m.state.CurrentPercent = up.CurrentPercent
			if up.Percent > 0 {
				m.state.Percent = up.Percent
			}
			if up.BytesTotal > 0 {
				m.state.BytesTotal = up.BytesTotal
			}
			if up.BytesDone > 0 {
				m.state.BytesDone = up.BytesDone
			}
			if up.Summary != "" {
				m.state.Summary = up.Summary
			}
			if up.SpeedBps > 0 {
				m.state.SpeedBps = up.SpeedBps
			}
			m.state.ElapsedMs = time.Since(m.startedAt).Milliseconds()
		}
		m.mu.Unlock()
	})
	pw := &progressWriter{p: parser}

	cmd := exec.CommandContext(ctx, m.adbPath, args...)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.Stdout = pw
	cmd.Stderr = pw
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	pw.Flush()

	st := m.currentFor(req)
	if ctx.Err() != nil && runErr != nil {
		st.ElapsedMs = time.Since(m.startedAt).Milliseconds()
		return st, "已取消传输", ""
	}
	st.CurrentFile = parser.currentFile
	st.CurrentPercent = parser.currentPercent
	st.Summary = parser.summary
	st.BytesDone = parser.bytesDone
	st.BytesTotal = parser.totalBytes
	st.SpeedBps = parser.speed
	if st.SpeedBps == 0 && st.ElapsedMs > 0 && st.BytesDone > 0 {
		st.SpeedBps = st.BytesDone * 1000 / st.ElapsedMs
	}
	if runErr != nil {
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
		if len(msg) > 600 {
			msg = msg[len(msg)-600:]
		}
		return st, "", msg
	}
	if st.BytesDone == 0 && st.BytesTotal > 0 && req.Kind == KindPush {
		st.BytesDone = st.BytesTotal
	}
	st.Percent = 100
	st.CurrentPercent = 100
	return st, st.Summary, ""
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

func (m *Manager) ensureRemoteDir(ctx context.Context, serial, remoteDir string) error {
	mctx, cancel := context.WithTimeout(ctx, mkdirTimeout)
	defer cancel()
	args := BuildMkdirArgs(serial, remoteDir)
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
		return fmt.Errorf("创建手机目录超时：%s", remoteDir)
	}
	msg := strings.TrimSpace(out.String())
	if msg == "" {
		msg = err.Error()
	}
	if len(msg) > 400 {
		msg = msg[len(msg)-400:]
	}
	return fmt.Errorf("创建手机目录失败（%s）：%s", remoteDir, msg)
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
