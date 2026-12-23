// Package uibridge 让常驻的 BorrowMic 后台进程把日志经本机回环 HTTP 提供给设置页进程。
// 仅监听 127.0.0.1 临时端口，并使用一次性随机 token 校验请求。
package uibridge

import (
	"context"
	"crypto/rand"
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

// Hub 是固定容量的内存日志环形缓冲。
type Hub struct {
	mu      sync.Mutex
	entries []Entry
	next    int64
	max     int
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
	h.next++
	if kind == "" {
		kind = "info"
	}
	h.entries = append(h.entries, Entry{
		Seq:  h.next,
		Time: time.Now().Format("15:04:05"),
		Kind: kind,
		Text: text,
	})
	if len(h.entries) > h.max {
		h.entries = append([]Entry(nil), h.entries[len(h.entries)-h.max:]...)
	}
}

// Since 返回序号大于 since 的所有日志，以及当前最新序号。
func (h *Hub) Since(since int64) ([]Entry, int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Entry, 0, len(h.entries))
	for _, e := range h.entries {
		if e.Seq > since {
			out = append(out, e)
		}
	}
	return out, h.next
}

type Bridge struct {
	hub    *Hub
	token  string
	pid    int
	path   string
	server *http.Server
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
	b := &Bridge{hub: hub, token: token, pid: pid, path: path}

	requireToken := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-BorrowMic-Token") != token {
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

	b.server = &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second}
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
