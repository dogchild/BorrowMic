// Package uibridge 让常驻的 BorrowMic 后台进程把日志经本机回环 HTTP 提供给设置页进程。
// 仅监听 127.0.0.1 临时端口，并使用一次性随机 token 校验请求。
package uibridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Entry 是一条日志。Seq 从 1 开始单调递增，供设置页增量拉取。
type Entry struct {
	Seq  int64  `json:"seq"`
	Time string `json:"time"`
	Kind string `json:"kind"` // info | ok | warn | error | muted
	Text string `json:"text"`
}

// SessionState 是后台当前单活动会话的快照。
type SessionState struct {
	State         string `json:"state"` // idle | connecting | running | reconnecting | disconnected
	DeviceID      string `json:"deviceId"`
	DeviceName    string `json:"deviceName"`
	Connection    string `json:"connection"` // wireless | usb
	Serial        string `json:"serial"`
	Address       string `json:"address"`
	Message       string `json:"message"`
	MicEnabled    bool   `json:"micEnabled"`
	ClipboardSync bool   `json:"clipboardSync"`
	FileTransfer  bool   `json:"fileTransfer"`
}

// FeatureRequest 是设置页热更新后台功能开关的参数。
type FeatureRequest struct {
	MicEnabled    bool `json:"micEnabled"`
	ClipboardSync bool `json:"clipboardSync"`
	FileTransfer  bool `json:"fileTransfer"`
}

// TransferRequest 是设置页请求后台开始一次文件传输的参数（严格单任务）。
// push 使用 LocalPaths + RemoteDir；pull 使用 RemotePaths + LocalDir。
type TransferRequest struct {
	Kind        string   `json:"kind"` // push | pull
	LocalPaths  []string `json:"localPaths,omitempty"`
	RemotePaths []string `json:"remotePaths,omitempty"`
	RemoteDir   string   `json:"remoteDir,omitempty"`
	LocalDir    string   `json:"localDir,omitempty"`
}

// TransferState 是后台当前/最近一次文件传输任务的快照（仅保存在内存中）。
type TransferState struct {
	TaskID         int64  `json:"taskId"`
	Kind           string `json:"kind"`
	Phase          string `json:"phase"` // idle | running | success | failed | cancelled
	Serial         string `json:"serial"`
	CurrentFile    string `json:"currentFile"`
	CurrentPercent int    `json:"currentPercent"`
	Percent        int    `json:"percent"`
	BytesDone      int64  `json:"bytesDone"`
	BytesTotal     int64  `json:"bytesTotal"`
	SpeedBps       int64  `json:"speedBps"`
	ElapsedMs      int64  `json:"elapsedMs"`
	Summary        string `json:"summary"`
	Error          string `json:"error"`
}

// ValidateTransferRequest 只做桥接层的基本字段校验；路径规范化和本地文件检查由后台任务层完成。
func ValidateTransferRequest(req TransferRequest) error {
	switch strings.ToLower(strings.TrimSpace(req.Kind)) {
	case "push":
		if len(req.LocalPaths) == 0 {
			return errors.New("请选择要推送的电脑文件或目录")
		}
		if strings.TrimSpace(req.RemoteDir) == "" {
			return errors.New("请选择手机的接收目录")
		}
	case "pull":
		if len(req.RemotePaths) == 0 {
			return errors.New("请选择要拉取的手机文件或目录")
		}
		if strings.TrimSpace(req.LocalDir) == "" {
			return errors.New("请选择电脑的存放目录")
		}
	default:
		return errors.New("不支持的传输类型")
	}
	return nil
}

// ConnectRequest 是设置页请求后台连接指定设备的参数。
type ConnectRequest struct {
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Connection string `json:"connection"` // wireless | usb
	Serial     string `json:"serial"`
	Address    string `json:"address"`
}

// Control 由后台会话执行器实现，供本机日志桥转发设置页控制命令。
type Control interface {
	Session() SessionState
	RequestConnect(req ConnectRequest) error
	RequestDisconnect() error
	UpdateFeatures(req FeatureRequest) error
	TransferState() TransferState
	StartTransfer(req TransferRequest) error
	CancelTransfer() error
}

// ValidateConnectRequest 校验控制请求的基本字段。
func ValidateConnectRequest(req ConnectRequest) error {
	req.Connection = strings.ToLower(strings.TrimSpace(req.Connection))
	switch req.Connection {
	case "wireless":
		if strings.TrimSpace(req.DeviceID) == "" {
			return errors.New("缺少无线设备身份")
		}
	case "usb":
		if strings.TrimSpace(req.Serial) == "" && strings.TrimSpace(req.Address) == "" {
			return errors.New("缺少 USB 设备序列号")
		}
	default:
		return errors.New("不支持的连接类型")
	}
	return nil
}

// Hub 是固定容量的内存日志环形缓冲。
type Hub struct {
	mu    sync.Mutex
	buf   []Entry
	start int
	count int
	next  int64
	max   int
}

func NewHub(max int) *Hub {
	if max <= 0 {
		max = 2000
	}
	return &Hub{max: max}
}

func (h *Hub) Add(kind, text string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.buf) != h.max {
		h.buf = make([]Entry, h.max)
		h.start = 0
		h.count = 0
	}
	h.next++
	if kind == "" {
		kind = "info"
	}
	e := Entry{
		Seq:  h.next,
		Time: time.Now().Format("15:04:05"),
		Kind: kind,
		Text: text,
	}
	if h.count < h.max {
		h.buf[(h.start+h.count)%h.max] = e
		h.count++
		return
	}
	h.buf[h.start] = e
	h.start = (h.start + 1) % h.max
}

// Since 返回序号大于 since 的所有日志，以及当前最新序号。
func (h *Hub) Since(since int64) ([]Entry, int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if since >= h.next || h.count == 0 {
		return []Entry{}, h.next
	}
	out := make([]Entry, 0, h.count)
	for i := 0; i < h.count; i++ {
		e := h.buf[(h.start+i)%h.max]
		if e.Seq > since {
			out = append(out, e)
		}
	}
	return out, h.next
}

type Bridge struct {
	hub     *Hub
	token   string
	pid     int
	path    string
	version string
	control Control
	server  *http.Server
}

type bridgeFile struct {
	Port     int    `json:"port"`
	Token    string `json:"token"`
	PID      int    `json:"pid"`
	Instance string `json:"instance"`
}

type logsResponse struct {
	Entries []Entry `json:"entries"`
	Last    int64   `json:"last"`
}

// Start 启动本机日志桥并写入发现文件 path（通常为 bin/ui-bridge.json）。
func Start(path string, hub *Hub, version string, pid int) (*Bridge, error) {
	return StartWithControl(path, hub, version, pid, nil)
}

// StartWithControl 在日志桥基础上暴露会话状态与控制接口。
func StartWithControl(path string, hub *Hub, version string, pid int, control Control) (*Bridge, error) {
	if hub == nil {
		return nil, errors.New("uibridge: hub 不能为空")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		_ = ln.Close()
		return nil, err
	}
	token := hex.EncodeToString(raw[:])
	var instRaw [8]byte
	if _, err := rand.Read(instRaw[:]); err != nil {
		_ = ln.Close()
		return nil, err
	}
	instance := hex.EncodeToString(instRaw[:])
	mux := http.NewServeMux()
	b := &Bridge{hub: hub, token: token, pid: pid, path: path, version: version, control: control}

	requireToken := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			got := r.Header.Get("X-BorrowMic-Token")
			if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("/api/ping", requireToken(func(w http.ResponseWriter, r *http.Request) {
		_, last := hub.Since(int64(^uint64(0) >> 1))
		writeJSON(w, map[string]any{"ok": true, "pid": pid, "version": version, "last": last})
	}))
	mux.HandleFunc("/api/logs", requireToken(func(w http.ResponseWriter, r *http.Request) {
		var since int64
		if v := r.URL.Query().Get("since"); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
				since = n
			}
		}
		entries, last := hub.Since(since)
		writeJSON(w, logsResponse{Entries: entries, Last: last})
	}))
	mux.HandleFunc("/api/session", requireToken(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, currentSession(control))
	}))
	mux.HandleFunc("/api/connect", requireToken(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if control == nil {
			writeError(w, http.StatusServiceUnavailable, "后台控制接口不可用")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		var req ConnectRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "请求格式无效")
			return
		}
		if err := ValidateConnectRequest(req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		req.Connection = strings.ToLower(strings.TrimSpace(req.Connection))
		if err := control.RequestConnect(req); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/disconnect", requireToken(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if control == nil {
			writeError(w, http.StatusServiceUnavailable, "后台控制接口不可用")
			return
		}
		if err := control.RequestDisconnect(); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/features", requireToken(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if control == nil {
			writeError(w, http.StatusServiceUnavailable, "后台控制接口不可用")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		var req FeatureRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "请求格式无效")
			return
		}
		if err := control.UpdateFeatures(req); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/transfer", requireToken(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, currentTransfer(control))
	}))
	mux.HandleFunc("/api/transfer/start", requireToken(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if control == nil {
			writeError(w, http.StatusServiceUnavailable, "后台控制接口不可用")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
		var req TransferRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "请求格式无效")
			return
		}
		if err := ValidateTransferRequest(req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := control.StartTransfer(req); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/transfer/cancel", requireToken(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if control == nil {
			writeError(w, http.StatusServiceUnavailable, "后台控制接口不可用")
			return
		}
		if err := control.CancelTransfer(); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]any{"ok": true})
	}))

	b.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		// /api/features 会等待后台主循环完成热更新（最长约 20 秒），写超时需留出余量。
		WriteTimeout:   30 * time.Second,
		IdleTimeout:    30 * time.Second,
		MaxHeaderBytes: 16 << 10,
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		_ = ln.Close()
		return nil, err
	}
	data, err := json.Marshal(bridgeFile{Port: ln.Addr().(*net.TCPAddr).Port, Token: token, PID: pid, Instance: instance})
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	if err := writeFileAtomic(path, data); err != nil {
		_ = ln.Close()
		return nil, err
	}
	go func() { _ = b.server.Serve(ln) }()
	return b, nil
}

// Close 停止 HTTP 服务并删除发现文件。
func (b *Bridge) Close() {
	if b == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_ = b.server.Shutdown(ctx)
	_ = os.Remove(b.path)
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".ui-bridge-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
}

func currentSession(control Control) SessionState {
	if control == nil {
		return SessionState{State: "idle"}
	}
	st := control.Session()
	if st.State == "" {
		st.State = "idle"
	}
	return st
}

func currentTransfer(control Control) TransferState {
	if control == nil {
		return TransferState{Phase: "idle"}
	}
	st := control.TransferState()
	if st.Phase == "" {
		st.Phase = "idle"
	}
	return st
}

// Client 通过发现文件访问后台日志桥。
type Client struct {
	base     string
	token    string
	Instance string // 当前后台日志实例标识，后台重启后会变化
	http     *http.Client
}

func OpenClient(path string, timeout time.Duration) (*Client, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f bridgeFile
	if err := json.Unmarshal(data, &f); err != nil || f.Port <= 0 || f.Token == "" {
		return nil, errors.New("后台日志桥信息无效")
	}
	if timeout <= 0 {
		timeout = 800 * time.Millisecond
	}
	instance := f.Instance
	if instance == "" {
		instance = fmt.Sprintf("pid-%d", f.PID)
	}
	return &Client{
		base:     fmt.Sprintf("http://127.0.0.1:%d", f.Port),
		token:    f.Token,
		Instance: instance,
		http:     &http.Client{Timeout: timeout},
	}, nil
}

func (c *Client) Ping() error {
	req, err := http.NewRequest(http.MethodGet, c.base+"/api/ping", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-BorrowMic-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("后台返回 HTTP %d", resp.StatusCode)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// Session 获取后台当前会话状态。
func (c *Client) Session() (SessionState, error) {
	req, err := http.NewRequest(http.MethodGet, c.base+"/api/session", nil)
	if err != nil {
		return SessionState{}, err
	}
	req.Header.Set("X-BorrowMic-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return SessionState{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return SessionState{}, readBridgeError(resp, "获取会话状态")
	}
	var st SessionState
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&st); err != nil {
		return SessionState{}, err
	}
	if st.State == "" {
		st.State = "idle"
	}
	return st, nil
}

// Connect 请求后台连接指定目标设备（后台异步执行，结果通过 Session 轮询获取）。
func (c *Client) Connect(req ConnectRequest) error {
	req.Connection = strings.ToLower(strings.TrimSpace(req.Connection))
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return c.postCommand("/api/connect", body)
}

// Disconnect 请求后台断开所有无线连接并停止当前会话。
func (c *Client) Disconnect() error {
	return c.postCommand("/api/disconnect", nil)
}

// UpdateFeatures 请求后台立即应用新的功能开关。
func (c *Client) UpdateFeatures(req FeatureRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return c.postCommand("/api/features", body)
}

// TransferState 获取当前/最近一次文件传输任务状态。
func (c *Client) TransferState() (TransferState, error) {
	req, err := http.NewRequest(http.MethodGet, c.base+"/api/transfer", nil)
	if err != nil {
		return TransferState{}, err
	}
	req.Header.Set("X-BorrowMic-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return TransferState{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return TransferState{}, readBridgeError(resp, "获取传输状态")
	}
	var st TransferState
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&st); err != nil {
		return TransferState{}, err
	}
	if st.Phase == "" {
		st.Phase = "idle"
	}
	return st, nil
}

// StartTransfer 请求后台开始一次文件传输任务；同一时间只允许一个任务。
func (c *Client) StartTransfer(req TransferRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return c.postCommand("/api/transfer/start", body)
}

// CancelTransfer 请求后台取消正在进行的文件传输任务。
func (c *Client) CancelTransfer() error {
	return c.postCommand("/api/transfer/cancel", nil)
}

func (c *Client) postCommand(path string, body []byte) error {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequest(http.MethodPost, c.base+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("X-BorrowMic-Token", c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		return readBridgeError(resp, "后台执行控制命令")
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func readBridgeError(resp *http.Response, prefix string) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	msg := ""
	var parsed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &parsed) == nil && parsed.Error != "" {
		msg = parsed.Error
	}
	if msg == "" {
		msg = strings.TrimSpace(string(data))
	}
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return fmt.Errorf("%s失败：%s", prefix, msg)
}

func (c *Client) Logs(since int64) ([]Entry, int64, error) {
	if since < 0 {
		since = 0
	}
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/api/logs?since=%d", c.base, since), nil)
	if err != nil {
		return nil, since, err
	}
	req.Header.Set("X-BorrowMic-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, since, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, since, fmt.Errorf("后台返回 HTTP %d", resp.StatusCode)
	}
	var out logsResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return nil, since, err
	}
	if out.Entries == nil {
		out.Entries = []Entry{}
	}
	return out.Entries, out.Last, nil
}
