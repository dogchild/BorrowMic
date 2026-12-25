package uibridge

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var errTestControl = errors.New("测试：后台拒绝热更新")

func TestHubRingBuffer(t *testing.T) {
	h := NewHub(3)
	for _, s := range []string{"一", "二", "三", "四"} {
		h.Add("info", s)
	}
	entries, last := h.Since(0)
	if last != 4 {
		t.Fatalf("last=%d", last)
	}
	if len(entries) != 3 || entries[0].Text != "二" || entries[2].Text != "四" || entries[0].Seq != 2 {
		t.Fatalf("entries=%+v", entries)
	}
	more, last := h.Since(3)
	if last != 4 || len(more) != 1 || more[0].Text != "四" {
		t.Fatalf("增量结果不对：%+v last=%d", more, last)
	}
}

func TestBridgeStartFetchAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bin", "ui-bridge.json")
	hub := NewHub(10)
	hub.Add("ok", "第一行")
	br, err := Start(path, hub, "test", 1234)
	if err != nil {
		t.Fatal(err)
	}
	client, err := OpenClient(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if client.Instance == "" {
		t.Fatal("发现文件应包含日志实例标识")
	}
	if err := client.Ping(); err != nil {
		t.Fatal(err)
	}
	entries, last, err := client.Logs(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Text != "第一行" || last != 1 {
		t.Fatalf("entries=%+v last=%d", entries, last)
	}
	hub.Add("warn", "第二行")
	entries, last, err = client.Logs(last)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Text != "第二行" || entries[0].Kind != "warn" || last != 2 {
		t.Fatalf("增量 entries=%+v last=%d", entries, last)
	}
	br.Close()
	if _, err := OpenClient(path, time.Second); err == nil {
		t.Fatal("关闭后应删除发现文件")
	}
}

type fakeControl struct {
	mu           sync.Mutex
	state        SessionState
	connectCalls []ConnectRequest
	disconnect   int
	connectErr   error
	featureCalls []FeatureRequest
	featureErr   error
	transfer     TransferState
	transferReqs []TransferRequest
	transferErr  error
	cancelCalls  int
}

func (f *fakeControl) Session() SessionState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fakeControl) RequestConnect(req ConnectRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.connectErr != nil {
		return f.connectErr
	}
	f.connectCalls = append(f.connectCalls, req)
	return nil
}

func (f *fakeControl) RequestDisconnect() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disconnect++
	return nil
}

func (f *fakeControl) UpdateFeatures(req FeatureRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.featureErr != nil {
		return f.featureErr
	}
	f.featureCalls = append(f.featureCalls, req)
	f.state.MicEnabled = req.MicEnabled
	f.state.ClipboardSync = req.ClipboardSync
	f.state.FileTransfer = req.FileTransfer
	return nil
}

func (f *fakeControl) TransferState() TransferState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.transfer
}

func (f *fakeControl) StartTransfer(req TransferRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.transferErr != nil {
		return f.transferErr
	}
	f.transferReqs = append(f.transferReqs, req)
	f.transfer = TransferState{TaskID: 1, Kind: req.Kind, Phase: "running", Percent: 10}
	return nil
}

func (f *fakeControl) CancelTransfer() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelCalls++
	return nil
}

func TestBridgeTransferEndpoints(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ui-bridge.json")
	ctrl := &fakeControl{transfer: TransferState{TaskID: 7, Kind: "push", Phase: "running", Percent: 42, SpeedBps: 1234}}
	br, err := StartWithControl(path, NewHub(10), "test", 1, ctrl)
	if err != nil {
		t.Fatal(err)
	}
	defer br.Close()
	client, err := OpenClient(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	st, err := client.TransferState()
	if err != nil || st.TaskID != 7 || st.Percent != 42 {
		t.Fatalf("TransferState=%+v err=%v", st, err)
	}
	if err := client.StartTransfer(TransferRequest{Kind: "push", LocalPaths: []string{`C:\a.txt`}, RemoteDir: "/sdcard/Download"}); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	if len(ctrl.transferReqs) != 1 || ctrl.transferReqs[0].RemoteDir != "/sdcard/Download" {
		t.Fatalf("transferReqs=%+v", ctrl.transferReqs)
	}
	ctrl.mu.Unlock()
	if err := client.StartTransfer(TransferRequest{Kind: "push", RemoteDir: "/sdcard/Download"}); err == nil {
		t.Fatal("push 缺少本地路径应被拒绝")
	}
	if err := client.StartTransfer(TransferRequest{Kind: "pull", RemotePaths: []string{"/sdcard/a"}}); err == nil {
		t.Fatal("pull 缺少本地目录应被拒绝")
	}
	if err := client.CancelTransfer(); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	if ctrl.cancelCalls != 1 {
		t.Fatalf("cancelCalls=%d", ctrl.cancelCalls)
	}
	ctrl.transferErr = errTestControl
	ctrl.mu.Unlock()
	if err := client.StartTransfer(TransferRequest{Kind: "pull", RemotePaths: []string{"/sdcard/a"}, LocalDir: `C:\out`}); err == nil {
		t.Fatal("后台拒绝开始传输时应返回错误")
	}
}

func TestBridgeControlEndpoints(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ui-bridge.json")
	ctrl := &fakeControl{state: SessionState{State: "running", DeviceID: "SN-1", DeviceName: "小米手机", Connection: "wireless"}}
	br, err := StartWithControl(path, NewHub(10), "test", 1, ctrl)
	if err != nil {
		t.Fatal(err)
	}
	defer br.Close()
	client, err := OpenClient(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	st, err := client.Session()
	if err != nil || st.State != "running" || st.DeviceID != "SN-1" {
		t.Fatalf("Session=%+v err=%v", st, err)
	}
	if err := client.Connect(ConnectRequest{DeviceID: "SN-1", DeviceName: "小米手机", Connection: "wireless", Address: "192.168.8.4:38973"}); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	if len(ctrl.connectCalls) != 1 || ctrl.connectCalls[0].Address != "192.168.8.4:38973" {
		t.Fatalf("connectCalls=%+v", ctrl.connectCalls)
	}
	ctrl.mu.Unlock()
	if err := client.Connect(ConnectRequest{Connection: "wireless"}); err == nil {
		t.Fatal("缺少设备身份应被拒绝")
	}
	if err := client.Disconnect(); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	if ctrl.disconnect != 1 {
		t.Fatalf("disconnect=%d", ctrl.disconnect)
	}
	ctrl.mu.Unlock()
	if err := client.UpdateFeatures(FeatureRequest{MicEnabled: true, ClipboardSync: false}); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	if len(ctrl.featureCalls) != 1 || !ctrl.featureCalls[0].MicEnabled || ctrl.featureCalls[0].ClipboardSync {
		t.Fatalf("featureCalls=%+v", ctrl.featureCalls)
	}
	ctrl.featureErr = errTestControl
	ctrl.mu.Unlock()
	if err := client.UpdateFeatures(FeatureRequest{MicEnabled: false, ClipboardSync: true}); err == nil {
		t.Fatal("后台拒绝热更新时应返回错误")
	}
	st, err = client.Session()
	if err != nil || !st.MicEnabled || st.ClipboardSync {
		t.Fatalf("Session after UpdateFeatures=%+v err=%v", st, err)
	}
	// 控制接口只接受 POST，GET 返回 405。
	req, _ := http.NewRequest(http.MethodGet, client.base+"/api/connect", nil)
	req.Header.Set("X-BorrowMic-Token", client.token)
	resp, err := client.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/connect status=%d want 405", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodGet, client.base+"/api/features", nil)
	req.Header.Set("X-BorrowMic-Token", client.token)
	resp, err = client.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/features status=%d want 405", resp.StatusCode)
	}
	// 非法 JSON 返回 400。
	req, _ = http.NewRequest(http.MethodPost, client.base+"/api/features", strings.NewReader("{"))
	req.Header.Set("X-BorrowMic-Token", client.token)
	resp, err = client.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /api/features bad json status=%d want 400", resp.StatusCode)
	}
	// 缺少 token 返回 401。
	req, _ = http.NewRequest(http.MethodPost, client.base+"/api/features", strings.NewReader(`{"micEnabled":true}`))
	resp, err = client.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST /api/features no token status=%d want 401", resp.StatusCode)
	}
}

func TestBridgeSessionWithoutControl(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ui-bridge.json")
	br, err := Start(path, NewHub(10), "test", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer br.Close()
	client, err := OpenClient(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	st, err := client.Session()
	if err != nil || st.State != "idle" {
		t.Fatalf("Session=%+v err=%v", st, err)
	}
	if err := client.Disconnect(); err == nil {
		t.Fatal("未提供控制接口时应返回错误")
	}
	if err := client.UpdateFeatures(FeatureRequest{MicEnabled: true}); err == nil {
		t.Fatal("未提供控制接口时 UpdateFeatures 应返回错误")
	}
}

func TestOpenClientMissing(t *testing.T) {
	if _, err := OpenClient(filepath.Join(t.TempDir(), "none.json"), time.Millisecond); err == nil {
		t.Fatal("缺少发现文件应报错")
	}
}
