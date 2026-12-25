// Package settings 实现借麦设置页的后端逻辑（配置读写、已保存手机、配对任务），不依赖 Wails，便于单测。
package settings

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"borrowmic/internal/adb"
	"borrowmic/internal/config"
	"borrowmic/internal/filetransfer"
	"borrowmic/internal/session"
	"borrowmic/internal/uibridge"
	"borrowmic/internal/win"
)

type Options struct {
	Root       string
	AdbPath    string
	ConfigPath string
	LockPath   string
	BridgePath string
	Version    string
}

// SavedDevice 是设置页展示的手机条目：无线条目来自 config.PairedDevices 存档（可在线或离线），
// 有线条目仅来自当前在线的 USB 设备，不落盘。
type SavedDevice struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Model           string `json:"model"`
	Release         string `json:"release"`
	SDK             int    `json:"sdk"`
	Address         string `json:"address"`
	PairedAt        string `json:"pairedAt"`
	LastConnectedAt string `json:"lastConnectedAt"`
	Connection      string `json:"connection"` // wireless | usb
	Deletable       bool   `json:"deletable"`
	Default         bool   `json:"default"`
	Online          bool   `json:"online"`
	Active          bool   `json:"active"`
}

type PairStatus struct {
	State   string   `json:"state"` // idle | pairing | discovering | connecting | need_connect | connected | failed | cancelled
	Message string   `json:"message"`
	Logs    []string `json:"logs"`
}

type State struct {
	Version              string                `json:"version"`
	MicEnabled           bool                  `json:"micEnabled"`
	ClipboardSync        bool                  `json:"clipboardSync"`
	FileTransfer         bool                  `json:"fileTransfer"`
	StartInTray          bool                  `json:"startInTray"`
	AppliedMicEnabled    bool                  `json:"appliedMicEnabled"`
	AppliedClipboardSync bool                  `json:"appliedClipboardSync"`
	AppliedFileTransfer  bool                  `json:"appliedFileTransfer"`
	PushRemoteDir        string                `json:"pushRemoteDir"`
	PullLocalDir         string                `json:"pullLocalDir"`
	LanHint              string                `json:"lanHint"`
	LanPrefix            string                `json:"lanPrefix"`
	LanAlias             string                `json:"lanAlias"`
	AdbReady             bool                  `json:"adbReady"`
	BackendAlive         bool                  `json:"backendAlive"`
	Session              uibridge.SessionState `json:"session"`
	Devices              []SavedDevice         `json:"devices"`
	Pair                 PairStatus            `json:"pair"`
}

// LogEntry 是设置页日志标签页展示的一行后台日志。
type LogEntry struct {
	Seq  int64  `json:"seq"`
	Time string `json:"time"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// LogsResult 是增量日志查询结果；后台未运行时 BackendRunning=false，不返回错误。
// Instance 标识当前后台进程的日志实例，变化时前端需重置增量游标并重新全量拉取。
type LogsResult struct {
	Entries        []LogEntry `json:"entries"`
	Last           int64      `json:"last"`
	Instance       string     `json:"instance"`
	BackendRunning bool       `json:"backendRunning"`
	Message        string     `json:"message"`
}

type Service struct {
	opts Options
	hint *adb.LanHint

	getDevices    func(string) []adb.Device
	getDeviceInfo func(string, adb.Device) adb.DeviceInfo
	stateMu       sync.Mutex
	infoCache     map[string]adb.DeviceInfo

	pairMu      sync.Mutex
	pairStatus  PairStatus
	pairCancel  context.CancelFunc
	pairRunning bool
	emit        func(PairStatus)

	serverMu      sync.Mutex
	serversBefore map[string]bool
	lockWasActive bool
	snapshotTaken bool
	shutdownDone  bool
}

const maxPairLogs = 80

func New(opts Options) *Service {
	s := &Service{
		opts:          opts,
		hint:          adb.GetLanIPv4Hint(),
		pairStatus:    PairStatus{State: "idle"},
		serversBefore: map[string]bool{},
		getDevices:    adb.GetDevices,
		getDeviceInfo: adb.GetDeviceInfo,
		infoCache:     map[string]adb.DeviceInfo{},
	}
	s.snapshotServers()
	return s
}

// SetEmitter 设置配对进度事件回调（由 Wails 层转发到前端）。
func (s *Service) SetEmitter(fn func(PairStatus)) {
	s.pairMu.Lock()
	s.emit = fn
	s.pairMu.Unlock()
}

func (s *Service) Hint() *adb.LanHint { return s.hint }

// GetSavedState 只读取本地配置、已保存无线手机与配对状态，不查询 ADB 或执行 getprop；
// 用于设置页打开瞬间先显示本地存档，当前后台会话正在使用的那台标记为在线，其余无线默认离线。
func (s *Service) GetSavedState() (*State, error) {
	cfg := s.loadConfigForDisplay()
	st := s.baseState(cfg)
	st.Devices = buildDeviceList(cfg, nil, false)
	applySessionState(st.Devices, st.Session)
	s.fillPair(st)
	return st, nil
}

// GetState 汇总当前配置、已保存无线手机、当前在线 USB 设备和配对任务状态。
// 已保存无线手机默认离线，只根据后台会话快照标记当前连接的那台为在线；
// USB 设备没有存档，仍需通过 ADB 实时查询并展示，设备信息按序列号缓存。
func (s *Service) GetState() (*State, error) {
	cfg := s.loadConfigForDisplay()
	st := s.baseState(cfg)
	// 只有常驻后台正在运行时才查询在线设备：复用后台管理的 15037 ADB server，
	// 也避免后台被强杀后设置页轮询又自行拉起无人清理的 ADB server。
	var usbOnline []onlineDevice
	if st.AdbReady && st.BackendAlive {
		s.stateMu.Lock()
		usbOnline = s.queryUSBDevicesLocked()
		s.stateMu.Unlock()
	}
	st.Devices = buildDeviceList(cfg, usbOnline, true)
	applySessionState(st.Devices, st.Session)
	s.fillPair(st)
	return st, nil
}

// loadConfigForDisplay 读取配置，并在发现旧版只写了 LastWirelessAddress/LastSerial 的无线记录时补写存档。
func (s *Service) loadConfigForDisplay() *config.Config {
	cfg, _ := config.LoadReadOnly(s.opts.ConfigPath, nil)
	if cfg == nil {
		cfg = config.Default()
	}
	if !adb.EnsureLegacyWirelessSaved(cfg) {
		return cfg
	}
	if err := config.Update(s.opts.ConfigPath, func(latest *config.Config) error {
		adb.EnsureLegacyWirelessSaved(latest)
		return nil
	}); err == nil {
		if loaded, _ := config.LoadReadOnly(s.opts.ConfigPath, nil); loaded != nil {
			cfg = loaded
		}
	}
	return cfg
}

func (s *Service) baseState(cfg *config.Config) *State {
	alive, sess := s.backendSession()
	st := &State{
		Version:       s.opts.Version,
		MicEnabled:    cfg.MicEnabled,
		ClipboardSync: cfg.ClipboardSync,
		FileTransfer:  cfg.FileTransfer,
		StartInTray:   cfg.StartInTray,
		AdbReady:      fileExists(s.opts.AdbPath),
		BackendAlive:  alive,
		Session:       sess,
		Devices:       []SavedDevice{},
	}
	if dir, err := filetransfer.NormalizeRemotePath(cfg.LastPushRemoteDir); err == nil && !restrictedAndroidDir(dir) {
		st.PushRemoteDir = dir
	}
	if dir := strings.TrimSpace(cfg.LastPullLocalDir); dir != "" && !strings.ContainsRune(dir, 0) && filepath.IsAbs(dir) {
		st.PullLocalDir = filepath.Clean(dir)
	}
	if alive {
		st.AppliedMicEnabled = sess.MicEnabled
		st.AppliedClipboardSync = sess.ClipboardSync
		st.AppliedFileTransfer = sess.FileTransfer
	}
	if st.Session.State == "" {
		st.Session.State = "idle"
	}
	if h := s.hint; h != nil {
		st.LanHint = h.LocalIP
		st.LanPrefix = h.Prefix
		st.LanAlias = h.Alias
	}
	return st
}

func sessionActiveState(state string) bool {
	switch state {
	case "connecting", "running", "reconnecting":
		return true
	}
	return false
}

func applySessionState(devices []SavedDevice, sess uibridge.SessionState) {
	if !sessionActiveState(sess.State) {
		return
	}
	for i := range devices {
		d := &devices[i]
		if d.Connection != sess.Connection || sess.Connection == "" {
			continue
		}
		match := sess.DeviceID != "" && d.ID == sess.DeviceID
		if !match && sess.Serial != "" && d.Address == sess.Serial {
			match = true
		}
		if d.Connection == "wireless" {
			if !match && sess.Address != "" && d.Address == sess.Address {
				match = true
			}
			if !match && sess.Serial != "" && d.ID == sess.Serial {
				match = true
			}
		}
		if !match {
			continue
		}
		d.Active = true
		if d.Connection == "wireless" {
			d.Online = true
		}
	}
}

func (s *Service) backendSession() (bool, uibridge.SessionState) {
	if strings.TrimSpace(s.opts.BridgePath) == "" {
		return false, uibridge.SessionState{State: "idle"}
	}
	c, err := uibridge.OpenClient(s.opts.BridgePath, 600*time.Millisecond)
	if err != nil {
		return false, uibridge.SessionState{State: "idle"}
	}
	st, err := c.Session()
	if err != nil {
		return false, uibridge.SessionState{State: "idle"}
	}
	return true, st
}

func (s *Service) backendCommandClient() (*uibridge.Client, error) {
	if strings.TrimSpace(s.opts.BridgePath) == "" {
		return nil, errors.New("后台已断开，请重新运行 BorrowMic.exe")
	}
	c, err := uibridge.OpenClient(s.opts.BridgePath, 1200*time.Millisecond)
	if err != nil {
		return nil, errors.New("后台已断开，请重新运行 BorrowMic.exe")
	}
	return c, nil
}

// backendFeatureClient 给热更新功能留出延迟初始化（抢会话锁/启动专用 ADB server）的时间。
func (s *Service) backendFeatureClient() (*uibridge.Client, error) {
	if strings.TrimSpace(s.opts.BridgePath) == "" {
		return nil, errors.New("后台已断开，请重新运行 BorrowMic.exe")
	}
	c, err := uibridge.OpenClient(s.opts.BridgePath, 25*time.Second)
	if err != nil {
		return nil, errors.New("后台已断开，请重新运行 BorrowMic.exe")
	}
	return c, nil
}

// ConnectSavedDevice 请求后台断开无线连接并连接指定设备（无线或 USB）。
func (s *Service) ConnectSavedDevice(id, name, connection, serial, address string) error {
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	connection = strings.ToLower(strings.TrimSpace(connection))
	serial = strings.TrimSpace(serial)
	address = strings.TrimSpace(address)
	req := uibridge.ConnectRequest{
		DeviceID:   id,
		DeviceName: name,
		Connection: connection,
		Serial:     serial,
		Address:    address,
	}
	if err := uibridge.ValidateConnectRequest(req); err != nil {
		return err
	}
	client, err := s.backendCommandClient()
	if err != nil {
		return err
	}
	if err := client.Connect(req); err != nil {
		return fmt.Errorf("连接请求失败：%w", err)
	}
	return nil
}

// DisconnectAllDevices 请求后台停止当前会话并执行无参数 adb disconnect 断开所有无线连接。
func (s *Service) DisconnectAllDevices() error {
	client, err := s.backendCommandClient()
	if err != nil {
		return err
	}
	if err := client.Disconnect(); err != nil {
		return fmt.Errorf("断开请求失败：%w", err)
	}
	return nil
}

func (s *Service) fillPair(st *State) {
	s.pairMu.Lock()
	st.Pair = clonePairStatus(s.pairStatus)
	s.pairMu.Unlock()
	if st.Pair.State == "" {
		st.Pair.State = "idle"
	}
}

// buildDeviceList 组装已保存无线设备（始终来自本地存档，默认离线）以及可选的在线 USB 设备。
func buildDeviceList(cfg *config.Config, usbOnline []onlineDevice, includeUSB bool) []SavedDevice {
	devices := []SavedDevice{}
	for _, d := range cfg.PairedDevices {
		name := strings.TrimSpace(d.Name)
		if name == "" {
			name = strings.TrimSpace(d.Model)
		}
		if name == "" {
			name = d.Address
		}
		devices = append(devices, SavedDevice{
			ID:              d.ID,
			Name:            name,
			Model:           d.Model,
			Release:         d.Release,
			SDK:             d.SDK,
			Address:         d.Address,
			PairedAt:        d.PairedAt,
			LastConnectedAt: d.LastConnectedAt,
			Connection:      "wireless",
			Deletable:       true,
			Default:         d.Address != "" && d.Address == cfg.LastWirelessAddress,
		})
	}
	if !includeUSB {
		return devices
	}
	// USB 只实时展示当前插着的设备，不写入存档，拔出后自然消失；已保存无线是否在线由会话快照决定。
	for _, od := range usbOnline {
		if od.dev.Wireless {
			continue
		}
		info := od.info
		id := strings.TrimSpace(info.SerialNo)
		if id == "" {
			id = od.dev.Serial
		}
		name := strings.TrimSpace(info.Model)
		if name == "" {
			name = od.dev.Serial
		}
		devices = append(devices, SavedDevice{
			ID:         id,
			Name:       name,
			Model:      info.Model,
			Release:    info.Release,
			SDK:        info.SDK,
			Address:    od.dev.Serial,
			Connection: "usb",
			Deletable:  false,
			Default:    false,
			Online:     true,
		})
	}
	return devices
}

type onlineDevice struct {
	dev  adb.Device
	info adb.DeviceInfo
}

// queryUSBDevicesLocked 返回当前在线（state=device）的 USB 设备并读取/缓存设备信息；
// 无线设备完全交给后台会话快照判断，这里不查询也不执行 getprop。调用方必须持有 stateMu。
func (s *Service) queryUSBDevicesLocked() []onlineDevice {
	devices := s.getDevices(s.opts.AdbPath)
	cache := make(map[string]adb.DeviceInfo, len(devices))
	usb := make([]onlineDevice, 0, len(devices))
	for _, dev := range devices {
		if dev.State != "device" || dev.Wireless {
			continue
		}
		key := dev.Serial
		info, ok := s.infoCache[key]
		if !ok {
			info = s.getDeviceInfo(s.opts.AdbPath, dev)
		}
		// 设备信息完全为空通常是刚插上/瞬间读取失败，不缓存，下一次轮询再重试。
		if strings.TrimSpace(info.SerialNo) != "" || strings.TrimSpace(info.Model) != "" || info.SDK != 0 {
			cache[key] = info
		}
		usb = append(usb, onlineDevice{dev: dev, info: info})
	}
	s.infoCache = cache
	return usb
}

// SetFeatures 保存功能开关（兼容旧调用；新设置页使用 SaveFeatures 保存并热应用）。
func (s *Service) SetFeatures(micEnabled, clipboardSync bool) error {
	return config.Update(s.opts.ConfigPath, func(c *config.Config) error {
		c.MicEnabled = micEnabled
		c.ClipboardSync = clipboardSync
		return nil
	})
}

// SaveFeatures 原子保存四项设置；若常驻后台正在运行，则把麦克风/剪贴板/文件互传开关热应用到后台。
// 启动方式 StartInTray 只影响下次启动。后台热应用失败时配置仍已保存，并返回可读错误。
func (s *Service) SaveFeatures(micEnabled, clipboardSync, fileTransfer, startInTray bool) error {
	if err := config.Update(s.opts.ConfigPath, func(c *config.Config) error {
		c.MicEnabled = micEnabled
		c.ClipboardSync = clipboardSync
		c.FileTransfer = fileTransfer
		c.StartInTray = startInTray
		return nil
	}); err != nil {
		return err
	}
	alive, _ := s.backendSession()
	if !alive {
		return nil
	}
	client, err := s.backendFeatureClient()
	if err != nil {
		return fmt.Errorf("配置已保存，但热应用到后台失败：%w", err)
	}
	if err := client.UpdateFeatures(uibridge.FeatureRequest{MicEnabled: micEnabled, ClipboardSync: clipboardSync, FileTransfer: fileTransfer}); err != nil {
		return fmt.Errorf("配置已保存，但热应用到后台失败：%w", err)
	}
	return nil
}

// PhoneDirEntry 是手机目录浏览器中的一项。
type PhoneDirEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
}

// PhoneDirListing 是手机目录浏览结果；Parent 为空表示已在 /sdcard 根目录。
type PhoneDirListing struct {
	Path    string          `json:"path"`
	Parent  string          `json:"parent"`
	Entries []PhoneDirEntry `json:"entries"`
}

// LocalDirEntry 是推送列表展开本地目录时的一项。
type LocalDirEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
}

// LocalDirListing 是本地目录单层列表，供推送列表按需展开。
type LocalDirListing struct {
	Path    string          `json:"path"`
	Entries []LocalDirEntry `json:"entries"`
}

// ListLocalDir 只读列出本地目录单层内容，不递归、不跟随符号链接；目录优先、名称不区分大小写排序。
func (s *Service) ListLocalDir(rawPath string) (*LocalDirListing, error) {
	dir := strings.TrimSpace(rawPath)
	if dir == "" || strings.ContainsRune(dir, 0) {
		return nil, errors.New("电脑目录路径无效")
	}
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("电脑目录必须是绝对路径：%s", dir)
	}
	dir = filepath.Clean(dir)
	st, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("读取电脑目录失败：%v", err)
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("电脑路径不是目录：%s", dir)
	}
	rawEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("读取电脑目录失败：%v", err)
	}
	dirs := make([]LocalDirEntry, 0, len(rawEntries))
	files := make([]LocalDirEntry, 0, len(rawEntries))
	for _, e := range rawEntries {
		var size int64
		if info, infoErr := e.Info(); infoErr == nil {
			size = info.Size()
		}
		entry := LocalDirEntry{
			Name:  e.Name(),
			Path:  filepath.Join(dir, e.Name()),
			IsDir: e.IsDir(),
			Size:  size,
		}
		if entry.IsDir {
			dirs = append(dirs, entry)
		} else {
			files = append(files, entry)
		}
	}
	less := func(list []LocalDirEntry) {
		sort.SliceStable(list, func(i, j int) bool {
			li, lj := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name)
			if li == lj {
				return list[i].Name < list[j].Name
			}
			return li < lj
		})
	}
	less(dirs)
	less(files)
	entries := append(dirs, files...)
	return &LocalDirListing{Path: dir, Entries: entries}, nil
}

// GetTransferState 读取后台当前/最近一次文件传输任务状态；后台已断开时返回 failed 状态以便前端停止假进度。
func (s *Service) GetTransferState() uibridge.TransferState {
	idle := uibridge.TransferState{Phase: filetransfer.PhaseIdle}
	if strings.TrimSpace(s.opts.BridgePath) == "" {
		return idle
	}
	client, err := uibridge.OpenClient(s.opts.BridgePath, 800*time.Millisecond)
	if err != nil {
		return idle
	}
	st, err := client.TransferState()
	if err != nil {
		return uibridge.TransferState{Phase: filetransfer.PhaseFailed, Error: "后台已断开或暂时无法连接，传输任务可能已中断"}
	}
	if st.Phase == "" {
		st.Phase = filetransfer.PhaseIdle
	}
	return st
}

// StartTransfer 把设置页的传输请求转发给后台按需启动（后台负责校验开关、活动会话与单任务互斥）。
func (s *Service) StartTransfer(kind string, localPaths, remotePaths []string, remoteDir, localDir string) error {
	req := uibridge.TransferRequest{
		Kind:        strings.ToLower(strings.TrimSpace(kind)),
		LocalPaths:  localPaths,
		RemotePaths: remotePaths,
		RemoteDir:   strings.TrimSpace(remoteDir),
		LocalDir:    strings.TrimSpace(localDir),
	}
	if err := uibridge.ValidateTransferRequest(req); err != nil {
		return err
	}
	if strings.TrimSpace(s.opts.BridgePath) == "" {
		return errors.New("后台已断开，请重新运行 BorrowMic.exe")
	}
	client, err := uibridge.OpenClient(s.opts.BridgePath, 4*time.Second)
	if err != nil {
		return errors.New("后台已断开，请重新运行 BorrowMic.exe")
	}
	if err := client.StartTransfer(req); err != nil {
		return fmt.Errorf("开始传输失败：%w", err)
	}
	return nil
}

// CancelTransfer 请求后台取消正在进行的文件传输任务。
func (s *Service) CancelTransfer() error {
	if strings.TrimSpace(s.opts.BridgePath) == "" {
		return errors.New("后台已断开，请重新运行 BorrowMic.exe")
	}
	client, err := uibridge.OpenClient(s.opts.BridgePath, 2*time.Second)
	if err != nil {
		return errors.New("后台已断开，请重新运行 BorrowMic.exe")
	}
	if err := client.CancelTransfer(); err != nil {
		return fmt.Errorf("取消传输失败：%w", err)
	}
	return nil
}

// SavePushRemoteDir 记忆上次使用的手机接收目录（校验为 /sdcard 内的合法路径）。
func (s *Service) SavePushRemoteDir(rawDir string) error {
	dir, err := filetransfer.NormalizeRemotePath(rawDir)
	if err != nil {
		return err
	}
	if restrictedAndroidDir(dir) {
		return errors.New("系统限制访问 Android/data 与 Android/obb 目录")
	}
	return config.Update(s.opts.ConfigPath, func(c *config.Config) error {
		c.LastPushRemoteDir = dir
		return nil
	})
}

// SavePullLocalDir 记忆用户选择的电脑存放目录（必须是绝对路径，不要求目录此刻已存在）。
func (s *Service) SavePullLocalDir(rawDir string) error {
	dir := strings.TrimSpace(rawDir)
	if dir == "" || strings.ContainsRune(dir, 0) {
		return errors.New("电脑存放目录路径无效")
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("电脑存放目录必须是绝对路径：%s", dir)
	}
	dir = filepath.Clean(dir)
	return config.Update(s.opts.ConfigPath, func(c *config.Config) error {
		c.LastPullLocalDir = dir
		return nil
	})
}

// GetDefaultDownloadDir 返回当前 Windows 用户配置的下载文件夹（支持用户重定向到其他磁盘/目录）。
// 不能传 KF_FLAG_DEFAULT_PATH：那会忽略用户自定义位置，退回 C:\Users\<用户>\Downloads 出厂路径。
func (s *Service) GetDefaultDownloadDir() string {
	if dir, err := windows.KnownFolderPath(windows.FOLDERID_Downloads, windows.KF_FLAG_DONT_VERIFY); err == nil && strings.TrimSpace(dir) != "" {
		return strings.TrimSpace(dir)
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, "Downloads")
	}
	return ""
}

func quoteShellPath(p string) string {
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

func restrictedAndroidDir(p string) bool {
	return p == "/sdcard/Android/data" || strings.HasPrefix(p, "/sdcard/Android/data/") ||
		p == "/sdcard/Android/obb" || strings.HasPrefix(p, "/sdcard/Android/obb/")
}

// parseLsOutput 解析 `ls -1p` 输出；末尾带 / 的是目录，跳过 . 与 ..，并屏蔽 Android/data、Android/obb。
// 不截断结果，保留名称中的空格与中文，仅去掉行尾 \r。
func parseLsOutput(raw, current string) []PhoneDirEntry {
	dirs := make([]PhoneDirEntry, 0, 32)
	files := make([]PhoneDirEntry, 0, 32)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || line == "." || line == ".." {
			continue
		}
		isDir := strings.HasSuffix(line, "/")
		name := strings.TrimSuffix(line, "/")
		if name == "" || name == "." || name == ".." {
			continue
		}
		// 仅接受单层名称，避免异常输出混入路径分隔符。
		if strings.ContainsAny(name, "/\\") {
			continue
		}
		full := path.Join(current, name)
		if current == "/sdcard/Android" && (name == "data" || name == "obb") {
			continue
		}
		if restrictedAndroidDir(full) {
			continue
		}
		e := PhoneDirEntry{Name: name, Path: full, IsDir: isDir}
		if isDir {
			dirs = append(dirs, e)
		} else {
			files = append(files, e)
		}
	}
	less := func(list []PhoneDirEntry) {
		sort.SliceStable(list, func(i, j int) bool {
			li, lj := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name)
			if li == lj {
				return list[i].Name < list[j].Name
			}
			return li < lj
		})
	}
	less(dirs)
	less(files)
	return append(dirs, files...)
}

// ListPhoneDir 列出当前活动手机会话上的目录（只读、有界超时）；不修改设备文件，也不自行拉起 ADB server。
func (s *Service) ListPhoneDir(rawPath string) (*PhoneDirListing, error) {
	norm, err := filetransfer.NormalizeRemotePath(rawPath)
	if err != nil {
		return nil, err
	}
	if restrictedAndroidDir(norm) {
		return nil, errors.New("系统限制访问 Android/data 与 Android/obb 目录")
	}
	alive, sess := s.backendSession()
	if !alive {
		return nil, errors.New("后台已断开，请重新运行 BorrowMic.exe")
	}
	if sess.State != "running" || strings.TrimSpace(sess.Serial) == "" {
		return nil, errors.New("请先连接手机并等待会话运行中，再浏览手机目录")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := []string{"-s", sess.Serial, "shell", "ls -1p " + quoteShellPath(norm)}
	out, code, err := adb.RunContext(ctx, s.opts.AdbPath, args...)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errors.New("浏览手机目录超时，请检查手机连接后重试")
		}
		return nil, fmt.Errorf("浏览手机目录失败：%w", err)
	}
	if code != 0 {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = fmt.Sprintf("adb 退出码 %d", code)
		}
		if len(msg) > 300 {
			msg = msg[len(msg)-300:]
		}
		if strings.Contains(strings.ToLower(msg), "permission denied") {
			return nil, errors.New("无法访问该目录（系统权限受限）")
		}
		return nil, fmt.Errorf("无法读取手机目录：%s", msg)
	}
	entries := parseLsOutput(out, norm)
	parent := ""
	if norm != "/sdcard" {
		parent = path.Dir(norm)
		if parent == "." || parent == "/" {
			parent = "/sdcard"
		}
	}
	return &PhoneDirListing{Path: norm, Parent: parent, Entries: entries}, nil
}

// SetStartInTray 设置下次启动 BorrowMic.exe 时是否直接驻留托盘、不显示设置界面。
func (s *Service) SetStartInTray(enabled bool) error {
	return config.Update(s.opts.ConfigPath, func(c *config.Config) error {
		c.StartInTray = enabled
		return nil
	})
}

// GetLogs 增量读取常驻后台的日志；后台未运行时返回 BackendRunning=false 而不是报错。
func (s *Service) GetLogs(since int64) (*LogsResult, error) {
	if since < 0 {
		since = 0
	}
	res := &LogsResult{Entries: []LogEntry{}, Last: since}
	if strings.TrimSpace(s.opts.BridgePath) == "" {
		res.Message = "后台已断开，请重新运行 BorrowMic.exe 后再查看日志。"
		return res, nil
	}
	client, err := uibridge.OpenClient(s.opts.BridgePath, 900*time.Millisecond)
	if err != nil {
		res.Message = "后台已断开，请重新运行 BorrowMic.exe 后再查看日志。"
		return res, nil
	}
	entries, last, err := client.Logs(since)
	if err != nil {
		res.Message = "后台已断开或暂时无法连接。"
		return res, nil
	}
	res.BackendRunning = true
	res.Instance = client.Instance
	res.Last = last
	for _, e := range entries {
		res.Entries = append(res.Entries, LogEntry{Seq: e.Seq, Time: e.Time, Kind: e.Kind, Text: e.Text})
	}
	return res, nil
}

// DeleteDevice 删除已保存的无线手机；有线设备不落盘，也不能通过此方法删除。
func (s *Service) DeleteDevice(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("缺少设备标识")
	}
	if alive, sess := s.backendSession(); alive && sessionActiveState(sess.State) && sess.Connection == "wireless" && sess.DeviceID == id {
		return errors.New("该设备正在使用中，请先点击“断开所有”按钮后再删除")
	}
	found := false
	err := config.Update(s.opts.ConfigPath, func(c *config.Config) error {
		for i, d := range c.PairedDevices {
			if d.ID != id {
				continue
			}
			found = true
			removed := d
			c.PairedDevices = append(c.PairedDevices[:i], c.PairedDevices[i+1:]...)
			if removed.Address != "" {
				if c.LastWirelessAddress == removed.Address {
					c.LastWirelessAddress = ""
				}
				if c.LastSerial == removed.Address {
					c.LastSerial = ""
				}
			}
			return nil
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return errors.New("未找到该无线设备（可能已被删除）")
	}
	return nil
}

// SetDefaultDevice 把指定无线手机设为默认连接设备（写入 LastWirelessAddress / LastSerial）。
func (s *Service) SetDefaultDevice(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("缺少设备标识")
	}
	return config.Update(s.opts.ConfigPath, func(c *config.Config) error {
		for _, d := range c.PairedDevices {
			if d.ID != id {
				continue
			}
			if strings.TrimSpace(d.Address) == "" {
				return errors.New("该设备没有可用的无线连接地址，请重新配对")
			}
			c.LastWirelessAddress = d.Address
			c.LastSerial = d.Address
			c.LastMode = "Wireless"
			return nil
		}
		return errors.New("未找到该无线设备（可能已被删除）")
	})
}

func (s *Service) requireAdb() error {
	if !fileExists(s.opts.AdbPath) {
		return errors.New("缺少 " + s.opts.AdbPath)
	}
	return nil
}

func digitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// StartPair 开始无线配对任务（异步执行，进度通过事件回调推送）。
func (s *Service) StartPair(pairAddress, code string) error {
	if err := s.requireAdb(); err != nil {
		return err
	}
	prefix := ""
	if s.hint != nil {
		prefix = s.hint.Prefix
	}
	addr, err := adb.ParseWirelessAddress(pairAddress, prefix)
	if err != nil {
		return err
	}
	code = strings.TrimSpace(code)
	if len(code) != 6 || !digitsOnly(code) {
		return errors.New("配对码应为手机弹窗显示的 6 位数字")
	}
	ctx, err := s.beginJob("pairing", "正在配对："+addr+" ...")
	if err != nil {
		return err
	}
	go func() {
		res, err := adb.PairWireless(ctx, s.opts.AdbPath, adb.PairRequest{PairAddress: addr, Code: code, Hint: s.hint}, s.reporter(ctx))
		s.finishConnectJob(ctx, res, err)
	}()
	return nil
}

// ConnectDevice 在 mDNS 自动连接失败后，用手机“无线调试”主页上的 IP:端口 建立连接并保存。
func (s *Service) ConnectDevice(address string) error {
	if err := s.requireAdb(); err != nil {
		return err
	}
	address = strings.TrimSpace(address)
	if address == "" {
		return errors.New("请填写手机“无线调试”主页上显示的 IP 地址和端口")
	}
	prefix := ""
	if s.hint != nil {
		prefix = s.hint.Prefix
	}
	parsed, err := adb.ParseWirelessAddress(address, prefix)
	if err != nil {
		return err
	}
	ctx, err := s.beginJob("connecting", "正在连接："+parsed+" ...")
	if err != nil {
		return err
	}
	go func() {
		res, err := adb.ConnectWireless(ctx, s.opts.AdbPath, parsed, s.hint, s.reporter(ctx))
		s.finishConnectJob(ctx, res, err)
	}()
	return nil
}

// CancelPair 取消当前进行中的配对/连接任务。
func (s *Service) CancelPair() error {
	s.pairMu.Lock()
	cancel := s.pairCancel
	running := s.pairRunning
	s.pairMu.Unlock()
	if running && cancel != nil {
		cancel()
	}
	return nil
}

func (s *Service) beginJob(state, message string) (context.Context, error) {
	s.pairMu.Lock()
	if s.pairRunning {
		s.pairMu.Unlock()
		return nil, errors.New("已有配对或连接任务正在进行，请先取消或等待完成")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.pairCancel = cancel
	s.pairRunning = true
	s.pairStatus = PairStatus{State: state, Message: message, Logs: []string{}}
	snap := clonePairStatus(s.pairStatus)
	emit := s.emit
	s.pairMu.Unlock()
	// 同步发出首个状态事件，避免异步 goroutine 导致事件乱序，或在窗口关闭后继续调用 Wails Emit。
	if emit != nil {
		emit(snap)
	}
	return ctx, nil
}

func (s *Service) reporter(ctx context.Context) adb.PairReporter {
	alive := func() bool { return ctx.Err() == nil }
	return adb.PairReporter{
		Stage: func(stage, text string) {
			if !alive() {
				return
			}
			s.updatePair(func(p *PairStatus) {
				p.State = stage
				p.Message = text
			})
		},
		Log: func(text string) {
			if !alive() || strings.TrimSpace(text) == "" {
				return
			}
			s.updatePair(func(p *PairStatus) { p.Logs = appendLog(p.Logs, text) })
		},
		Warn: func(text string) {
			if !alive() {
				return
			}
			s.updatePair(func(p *PairStatus) { p.Logs = appendLog(p.Logs, "⚠ "+text) })
		},
		Ok: func(text string) {
			if !alive() {
				return
			}
			s.updatePair(func(p *PairStatus) { p.Logs = appendLog(p.Logs, text) })
		},
	}
}

func (s *Service) updatePair(fn func(*PairStatus)) {
	s.pairMu.Lock()
	fn(&s.pairStatus)
	snap := clonePairStatus(s.pairStatus)
	emit := s.emit
	s.pairMu.Unlock()
	if emit != nil {
		emit(snap)
	}
}

func (s *Service) finishJob(state, message string) {
	s.pairMu.Lock()
	cancel := s.pairCancel
	s.pairCancel = nil
	s.pairRunning = false
	if cancel != nil {
		cancel()
	}
	s.pairStatus.State = state
	s.pairStatus.Message = message
	snap := clonePairStatus(s.pairStatus)
	emit := s.emit
	s.pairMu.Unlock()
	if emit != nil {
		emit(snap)
	}
}

func (s *Service) finishConnectJob(ctx context.Context, res *adb.PairResult, err error) {
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			s.finishJob("cancelled", "已取消。")
			return
		}
		var pe *adb.PairStageError
		if errors.As(err, &pe) && pe.NeedConnectAddress {
			s.finishJob("need_connect", pe.Message)
			return
		}
		s.finishJob("failed", err.Error())
		return
	}
	if res == nil {
		s.finishJob("failed", "未获取到配对结果")
		return
	}
	uerr := config.Update(s.opts.ConfigPath, func(c *config.Config) error {
		adb.SavePairedResult(c, res)
		return nil
	})
	if uerr != nil {
		s.finishJob("failed", "已连接，但保存配置失败："+uerr.Error())
		return
	}
	name := strings.TrimSpace(res.Info.Model)
	if name == "" {
		name = res.Address
	}
	s.updatePair(func(p *PairStatus) { p.Logs = appendLog(p.Logs, "✓ 已保存到“已保存手机”列表") })
	s.finishJob("connected", fmt.Sprintf("已连接并保存：%s（%s）", name, res.Address))
}

func appendLog(logs []string, line string) []string {
	logs = append(logs, line)
	if len(logs) > maxPairLogs {
		logs = logs[len(logs)-maxPairLogs:]
	}
	return logs
}

func clonePairStatus(p PairStatus) PairStatus {
	out := p
	if p.Logs != nil {
		out.Logs = append([]string(nil), p.Logs...)
	} else {
		out.Logs = []string{}
	}
	return out
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// snapshotServers 记录界面启动前是否已有 15037 ADB server 及活动会话，供退出时只清理本次临时拉起的 server。
func (s *Service) snapshotServers() {
	s.serverMu.Lock()
	defer s.serverMu.Unlock()
	if s.opts.LockPath != "" {
		s.lockWasActive = session.InspectLock(s.opts.LockPath).Active
	}
	s.serversBefore = map[string]bool{}
	s.snapshotTaken = true
	if !fileExists(s.opts.AdbPath) {
		return
	}
	for _, p := range adb.GetAdbServerProcesses(s.opts.AdbPath, adb.ServerPort) {
		s.serversBefore[fmt.Sprintf("%d:%d", p.ID, p.StartTimeUtcTicks)] = true
	}
}

// Shutdown 在设置窗口退出前调用：取消配对任务，并清理本次界面自己临时拉起的专用 ADB server。
func (s *Service) Shutdown() {
	s.pairMu.Lock()
	cancel := s.pairCancel
	running := s.pairRunning
	// 窗口退出后不再向 Wails 派发配对事件（后台任务仍可把结果写回配置）。
	s.emit = nil
	s.pairMu.Unlock()
	if running && cancel != nil {
		cancel()
	}

	s.serverMu.Lock()
	defer s.serverMu.Unlock()
	if s.shutdownDone {
		return
	}
	s.shutdownDone = true
	if !s.snapshotTaken {
		return
	}
	if s.opts.LockPath != "" && session.InspectLock(s.opts.LockPath).Active {
		return
	}
	if !fileExists(s.opts.AdbPath) {
		return
	}
	for _, p := range adb.GetAdbServerProcesses(s.opts.AdbPath, adb.ServerPort) {
		key := fmt.Sprintf("%d:%d", p.ID, p.StartTimeUtcTicks)
		if s.serversBefore[key] || !win.IsProcessAlive(uint32(p.ID)) {
			continue
		}
		_ = win.TerminatePID(uint32(p.ID))
		deadline := time.Now().Add(time.Second)
		for win.IsProcessAlive(uint32(p.ID)) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
	}
}
