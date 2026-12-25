package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"borrowmic/internal/adb"
	"borrowmic/internal/audio"
	"borrowmic/internal/cli"
	"borrowmic/internal/config"
	"borrowmic/internal/console"
	"borrowmic/internal/filetransfer"
	"borrowmic/internal/session"
	"borrowmic/internal/uibridge"
)

const (
	sessionIdle         = "idle"
	sessionConnecting   = "connecting"
	sessionRunning      = "running"
	sessionReconnecting = "reconnecting"
	sessionDisconnected = "disconnected"
)

type sessionCommand struct {
	kind  string // connect | disconnect | features
	req   uibridge.ConnectRequest
	mic   bool
	clip  bool
	file  bool
	reply chan error
}

type sessionEvent struct {
	gen      uint64
	kind     string // ready | feature | finished
	snapshot uibridge.SessionState
	target   *deviceTarget
	req      *uibridge.ConnectRequest
	feature  *featureEvent
}

type sessionJob struct {
	gen                 uint64
	kind                string // auto | connect | resume | disconnect
	req                 *uibridge.ConnectRequest
	reconnectCh         chan struct{}
	deviceGen           uint64
	target              deviceTarget
	reconnecting        bool
	cancel              context.CancelFunc
	canceled            bool
	disconnectOnCleanup atomic.Bool
}

type pendingJob struct {
	kind string // auto | connect | resume
	req  *uibridge.ConnectRequest
}

// desktopSessionManager 是桌面后台的唯一会话执行器：
// 同一时间只允许一个设备会话，命令串行执行，具体功能由独立控制器运行。
type desktopSessionManager struct {
	paths Paths
	opts  *cli.Options
	con   *console.Console
	save  saveRuntimeFunc

	noClipboard bool

	mu          sync.RWMutex
	micEnabled  bool
	clipEnabled bool
	fileEnabled bool
	snapshot    uibridge.SessionState
	fatalErr    error
	started     bool
	runCtx      context.Context
	rt          *featureRuntime
	transfer    *filetransfer.Manager

	cmdCh         chan sessionCommand
	eventCh       chan sessionEvent
	wg            sync.WaitGroup
	nextGen       uint64
	nextDeviceGen uint64
}

func newDesktopSessionManager(opts *cli.Options, paths Paths, cfg *config.Config, save saveRuntimeFunc, con *console.Console) *desktopSessionManager {
	mic := cfg.MicEnabled
	clip := cfg.ClipboardSync && !opts.NoClipboard
	file := cfg.FileTransfer
	transfer := filetransfer.NewManager(paths.Adb)
	if con != nil {
		transfer.SetLogger(func(kind, text string) {
			switch kind {
			case "ok":
				con.Ok(text)
			case "warn":
				con.Warn(text)
			case "error":
				con.Bad(text)
			default:
				con.Info(text)
			}
		})
	}
	return &desktopSessionManager{
		paths:       paths,
		opts:        opts,
		con:         con,
		save:        save,
		noClipboard: opts.NoClipboard,
		micEnabled:  mic,
		clipEnabled: clip,
		fileEnabled: file,
		transfer:    transfer,
		snapshot:    uibridge.SessionState{State: sessionIdle},
		cmdCh:       make(chan sessionCommand, 16),
		eventCh:     make(chan sessionEvent, 64),
	}
}

func normalizeSessionState(st uibridge.SessionState) uibridge.SessionState {
	if st.State == "" {
		st = uibridge.SessionState{State: sessionIdle}
	}
	return st
}

func (m *desktopSessionManager) Session() uibridge.SessionState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := normalizeSessionState(m.snapshot)
	st.MicEnabled = m.micEnabled
	st.ClipboardSync = m.clipEnabled
	st.FileTransfer = m.fileEnabled
	return st
}

func (m *desktopSessionManager) features() (bool, bool, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.micEnabled, m.clipEnabled, m.fileEnabled
}

func (m *desktopSessionManager) setRuntimeFeatures(mic, clip, file bool) {
	m.mu.Lock()
	m.micEnabled = mic
	m.clipEnabled = clip
	m.fileEnabled = file
	m.mu.Unlock()
}

func onOffText(enabled bool) string {
	if enabled {
		return "开启"
	}
	return "关闭"
}

func allFeaturesOffMessage() string {
	return "所有功能均已关闭。在功能设置中开启至少一项并保存后将自动连接。"
}

func (m *desktopSessionManager) setSnapshot(st uibridge.SessionState) {
	m.mu.Lock()
	m.snapshot = normalizeSessionState(st)
	m.mu.Unlock()
}

func (m *desktopSessionManager) failFatal(msg string) {
	if m.con != nil {
		m.con.Bad(msg)
	}
	m.mu.Lock()
	m.fatalErr = errors.New(msg)
	m.snapshot = uibridge.SessionState{State: sessionIdle, Message: msg}
	m.mu.Unlock()
}

func (m *desktopSessionManager) RequestConnect(req uibridge.ConnectRequest) error {
	req.DeviceID = strings.TrimSpace(req.DeviceID)
	req.DeviceName = strings.TrimSpace(req.DeviceName)
	req.Connection = strings.ToLower(strings.TrimSpace(req.Connection))
	req.Serial = strings.TrimSpace(req.Serial)
	req.Address = strings.TrimSpace(req.Address)
	if err := uibridge.ValidateConnectRequest(req); err != nil {
		return err
	}
	if req.Connection == "usb" && req.Serial == "" {
		req.Serial = req.Address
	}
	m.mu.RLock()
	started, fatal, micEnabled, clipEnabled, fileEnabled := m.started, m.fatalErr, m.micEnabled, m.clipEnabled, m.fileEnabled
	m.mu.RUnlock()
	if fatal != nil {
		return fmt.Errorf("后台启动失败：%v", fatal)
	}
	if !started {
		return errors.New("后台会话尚未就绪，请稍候重试")
	}
	if !micEnabled && !clipEnabled && !fileEnabled {
		return errors.New("所有功能均已关闭，请先在功能设置中开启至少一项并保存")
	}
	select {
	case m.cmdCh <- sessionCommand{kind: "connect", req: req}:
		return nil
	default:
		return errors.New("后台命令较多，请稍后重试")
	}
}

func (m *desktopSessionManager) RequestDisconnect() error {
	m.mu.RLock()
	started, fatal := m.started, m.fatalErr
	m.mu.RUnlock()
	if fatal != nil {
		return fmt.Errorf("后台启动失败：%v", fatal)
	}
	if !started {
		return errors.New("后台会话尚未就绪，请稍候重试")
	}
	select {
	case m.cmdCh <- sessionCommand{kind: "disconnect"}:
		return nil
	default:
		return errors.New("后台命令较多，请稍后重试")
	}
}

// UpdateFeatures 请求后台热更新功能开关（由日志桥控制接口调用，等待主循环确认）。
func (m *desktopSessionManager) UpdateFeatures(req uibridge.FeatureRequest) error {
	m.mu.RLock()
	started, fatal, runCtx, noClipboard := m.started, m.fatalErr, m.runCtx, m.noClipboard
	m.mu.RUnlock()
	if fatal != nil {
		return fmt.Errorf("后台启动失败：%v", fatal)
	}
	if !started {
		return errors.New("后台会话尚未就绪，请稍候重试")
	}
	if req.ClipboardSync && noClipboard {
		return errors.New("本次启动指定了 -NoClipboard，无法热开启剪贴板同步；请去掉该参数并重启借麦")
	}
	reply := make(chan error, 1)
	select {
	case m.cmdCh <- sessionCommand{kind: "features", mic: req.MicEnabled, clip: req.ClipboardSync, file: req.FileTransfer, reply: reply}:
	default:
		return errors.New("后台命令较多，请稍后重试")
	}
	if runCtx == nil {
		runCtx = context.Background()
	}
	select {
	case err := <-reply:
		return err
	case <-time.After(20 * time.Second):
		return errors.New("后台更新功能超时，请稍后重试")
	case <-runCtx.Done():
		return errors.New("后台正在退出")
	}
}

// TransferState 返回后台当前/最近一次文件传输任务状态。
func (m *desktopSessionManager) TransferState() uibridge.TransferState {
	if m.transfer == nil {
		return uibridge.TransferState{Phase: filetransfer.PhaseIdle}
	}
	st := m.transfer.State()
	return uibridge.TransferState{
		TaskID:         st.TaskID,
		Kind:           st.Kind,
		Phase:          st.Phase,
		Serial:         st.Serial,
		CurrentFile:    st.CurrentFile,
		CurrentPercent: st.CurrentPercent,
		Percent:        st.Percent,
		BytesDone:      st.BytesDone,
		BytesTotal:     st.BytesTotal,
		SpeedBps:       st.SpeedBps,
		ElapsedMs:      st.ElapsedMs,
		Summary:        st.Summary,
		Error:          st.Error,
	}
}

// StartTransfer 校验功能开关、当前活动会话与请求参数后，按需启动一次 push/pull 任务（严格单任务）。
func (m *desktopSessionManager) StartTransfer(req uibridge.TransferRequest) error {
	if err := uibridge.ValidateTransferRequest(req); err != nil {
		return err
	}
	m.mu.RLock()
	started, fatal, fileEnabled, snap := m.started, m.fatalErr, m.fileEnabled, normalizeSessionState(m.snapshot)
	m.mu.RUnlock()
	if fatal != nil {
		return fmt.Errorf("后台启动失败：%v", fatal)
	}
	if !started {
		return errors.New("后台会话尚未就绪，请稍候重试")
	}
	if !fileEnabled {
		return errors.New("文件互传已关闭，请先在「功能」页开启并保存")
	}
	if snap.State != sessionRunning || strings.TrimSpace(snap.Serial) == "" {
		return errors.New("请先连接手机并等待会话运行中，再开始传输")
	}
	if m.transfer == nil {
		return errors.New("文件传输管理器不可用")
	}
	ftReq := filetransfer.Request{
		Kind:        req.Kind,
		Serial:      snap.Serial,
		LocalPaths:  req.LocalPaths,
		RemotePaths: req.RemotePaths,
		RemoteDir:   req.RemoteDir,
		LocalDir:    req.LocalDir,
	}
	if err := m.transfer.Start(ftReq); err != nil {
		return err
	}
	return nil
}

// CancelTransfer 取消后台正在进行的文件传输任务。
func (m *desktopSessionManager) CancelTransfer() error {
	if m.transfer == nil {
		return nil
	}
	return m.transfer.Cancel()
}

func (m *desktopSessionManager) emitEvent(ev sessionEvent) {
	m.mu.RLock()
	ctx := m.runCtx
	m.mu.RUnlock()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case m.eventCh <- ev:
	case <-ctx.Done():
	}
}

func (m *desktopSessionManager) loadLatestConfig() *config.Config {
	cfg, _ := config.LoadReadOnly(m.paths.Config, nil)
	if cfg == nil {
		cfg = config.Default()
	}
	return cfg
}

func findSavedWireless(cfg *config.Config, id, address string) (config.PairedDevice, bool) {
	if cfg == nil {
		return config.PairedDevice{}, false
	}
	id = strings.TrimSpace(id)
	address = strings.TrimSpace(address)
	if id != "" {
		for _, d := range cfg.PairedDevices {
			if d.ID == id {
				return d, true
			}
		}
	}
	if address != "" {
		for _, d := range cfg.PairedDevices {
			if d.Address == address {
				return d, true
			}
		}
	}
	return config.PairedDevice{}, false
}

func requestDisplayName(req *uibridge.ConnectRequest) string {
	if req == nil {
		return "设备"
	}
	for _, v := range []string{req.DeviceName, req.DeviceID, req.Address, req.Serial} {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return "设备"
}

func connectedSnapshot(state string, device *adb.Device, info adb.DeviceInfo, targetAddr string, req *uibridge.ConnectRequest, message string) uibridge.SessionState {
	if device == nil {
		return uibridge.SessionState{State: sessionIdle, Message: message}
	}
	conn := "usb"
	if device.Wireless {
		conn = "wireless"
	}
	id := strings.TrimSpace(info.SerialNo)
	if id == "" {
		id = strings.TrimSpace(device.Serial)
	}
	name := strings.TrimSpace(info.Model)
	if name == "" && req != nil {
		name = strings.TrimSpace(req.DeviceName)
	}
	if name == "" {
		name = id
	}
	addr := strings.TrimSpace(targetAddr)
	if addr == "" {
		if device.Wireless {
			if adb.IsIPPortSerial(device.Serial) {
				addr = device.Serial
			}
		} else {
			addr = device.Serial
		}
	}
	return uibridge.SessionState{
		State:      state,
		DeviceID:   id,
		DeviceName: name,
		Connection: conn,
		Serial:     device.Serial,
		Address:    addr,
		Message:    message,
	}
}

func (m *desktopSessionManager) persistDevice(device *adb.Device, info adb.DeviceInfo, connectedAddr string) error {
	cfg := m.loadLatestConfig()
	if device.Wireless && adb.IsIPPortSerial(connectedAddr) {
		cfg.LastWirelessAddress = connectedAddr
	}
	return saveConnectedDevice(cfg, device, info, m.save)
}

func (m *desktopSessionManager) reconnectConfig(device *adb.Device, connectedAddr string) *config.Config {
	cfg := m.loadLatestConfig()
	if device != nil && device.Wireless {
		if adb.IsIPPortSerial(connectedAddr) {
			cfg.LastWirelessAddress = connectedAddr
		} else if adb.IsIPPortSerial(device.Serial) {
			cfg.LastWirelessAddress = device.Serial
		}
	}
	return cfg
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// resumeRequestFromState 在需要重新建立设备会话时尽量沿用当前会话的设备，避免重新配对或误切到其他设备。
func resumeRequestFromState(st uibridge.SessionState) *uibridge.ConnectRequest {
	id := strings.TrimSpace(st.DeviceID)
	name := strings.TrimSpace(st.DeviceName)
	conn := strings.ToLower(strings.TrimSpace(st.Connection))
	serial := strings.TrimSpace(st.Serial)
	addr := strings.TrimSpace(st.Address)
	switch conn {
	case "usb":
		if serial == "" {
			serial = addr
		}
		if serial == "" {
			return nil
		}
		if addr == "" {
			addr = serial
		}
		return &uibridge.ConnectRequest{DeviceID: id, DeviceName: name, Connection: "usb", Serial: serial, Address: addr}
	case "wireless", "":
		if addr == "" && adb.IsIPPortSerial(serial) {
			addr = serial
		}
		if id == "" && addr == "" {
			return nil
		}
		return &uibridge.ConnectRequest{DeviceID: id, DeviceName: name, Connection: "wireless", Address: addr}
	default:
		return nil
	}
}

func validateMicFeature(paths Paths) func(*config.Config) error {
	return func(cfg *config.Config) error {
		if _, err := os.Stat(paths.Scrcpy); err != nil {
			return fmt.Errorf("缺少 %s，无法开启麦克风", paths.Scrcpy)
		}
		if audio.FindVirtualPair(cfg.VirtualPair) == nil {
			return errors.New(audio.VirtualPairMissingMessage)
		}
		return nil
	}
}

func validateClipboardFeature(paths Paths) func(*config.Config) error {
	return func(*config.Config) error {
		serverPath := clipboardServerPath(paths)
		if _, err := os.Stat(serverPath); err != nil {
			return fmt.Errorf("缺少 %s，无法开启剪贴板同步", serverPath)
		}
		return nil
	}
}

func (m *desktopSessionManager) shutdownFeatures() {
	if m.rt == nil {
		return
	}
	m.rt.UnbindAll()
	wctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	_ = m.rt.WaitAllCleanup(wctx)
	cancel()
	m.rt.Close()
}

func (m *desktopSessionManager) run(ctx context.Context, _ *config.Config) {
	m.mu.Lock()
	m.runCtx = ctx
	m.started = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.started = false
		m.mu.Unlock()
	}()

	var (
		lock        *session.Lock
		serverGuard *adbServerJob
		infraReady  bool
	)
	defer func() {
		if !infraReady {
			return
		}
		// 兜底：若会话清理未能恢复默认录音，退出前再尝试一次；仍失败则保留备份供手动恢复。
		if _, err := os.Stat(m.paths.AudioState); err == nil {
			if _, err := audio.RestoreAudioDefaults(m.paths.AudioState, false, m.con); err != nil {
				m.con.Bad(err.Error())
			}
		}
		if serverGuard != nil {
			serverGuard.close()
		}
		if lock != nil {
			session.Release(lock)
		}
	}()
	if m.transfer != nil {
		// 必须在关闭专用 ADB server Job 与释放会话锁之前结束文件传输 adb 子进程。
		defer m.transfer.Shutdown(5 * time.Second)
	}

	ensureInfra := func() error {
		if infraReady {
			return nil
		}
		if _, err := os.Stat(m.paths.Adb); err != nil {
			msg := "缺少 " + m.paths.Adb
			m.failFatal(msg)
			return errors.New(msg)
		}
		entered, err := session.EnterLock(m.paths.Lock)
		if err != nil {
			m.failFatal(err.Error())
			return err
		}
		lock = entered
		infraReady = true

		stopStaleScrcpyProcesses(m.paths, m.con)
		if _, err := os.Stat(m.paths.AudioState); err == nil {
			m.con.Warn("检测到上次异常退出留下的音频设备备份，先恢复默认设备……")
			if _, err := audio.RestoreAudioDefaults(m.paths.AudioState, true, m.con); err != nil {
				m.failFatal(err.Error())
				return err
			}
		}

		guard := &adbServerJob{}
		if jobGuard, jobErr := newAdbServerJob(); jobErr != nil {
			m.con.Warn("无法创建 ADB 服务退出清理 Job（" + jobErr.Error() + "）；正常退出时会显式结束专用 ADB 服务，但强关时可能无法自动结束。")
		} else {
			guard = jobGuard
		}
		serverGuard = guard

		m.con.Title("借麦后台：会话管理")
		ready, restarted := guard.start(m.paths, m.con)
		if ready && restarted && guard.protected() {
			m.con.Color(fmt.Sprintf("  已按“禁止 mDNS 自动重连”模式准备好本工具专用 ADB 服务（端口 %d）；它随本程序退出自动结束。", adb.ServerPort), console.AttrDarkGray)
		}
		return nil
	}

	env := &featureEnv{
		opts:       m.opts,
		paths:      m.paths,
		con:        m.con,
		loadConfig: m.loadLatestConfig,
		verifyServer: func() {
			if serverGuard != nil {
				serverGuard.verify(m.paths, m.con)
			}
		},
		micOrClipboardActive: func() bool {
			mic, clip, _ := m.features()
			return mic || clip
		},
	}
	rt := newFeatureRuntime(ctx, []featureSpec{
		{ID: featureMic, Validate: validateMicFeature(m.paths), NewWorker: func() featureWorker { return newMicWorker(env) }},
		{ID: featureClipboard, Validate: validateClipboardFeature(m.paths), NewWorker: func() featureWorker { return newClipboardWorker(env) }},
		{ID: featureFile, Validate: validateFileTransferFeature(m.paths), NewWorker: func() featureWorker { return newFileTransferWorker(env) }},
	}, func(ev featureEvent) {
		m.emitEvent(sessionEvent{kind: "feature", feature: &ev})
	})
	m.mu.Lock()
	m.rt = rt
	m.mu.Unlock()
	defer m.shutdownFeatures()

	mic0, clip0, file0 := m.features()
	rt.SetDesired(featureMic, mic0)
	rt.SetDesired(featureClipboard, clip0)
	rt.SetDesired(featureFile, file0)

	if mic0 || clip0 || file0 {
		if err := ensureInfra(); err != nil {
			<-ctx.Done()
			return
		}
	} else {
		msg := allFeaturesOffMessage()
		m.setSnapshot(uibridge.SessionState{State: sessionIdle, Message: msg})
		m.con.Info(msg)
	}

	var current *sessionJob
	var pending *pendingJob
	manualDisconnected := false

	cancelCurrent := func(disconnect bool) {
		if current == nil {
			return
		}
		current.canceled = true
		if disconnect {
			current.disconnectOnCleanup.Store(true)
		}
		current.cancel()
	}

	startJob := func(kind string, req *uibridge.ConnectRequest) {
		m.nextGen++
		gen := m.nextGen
		jobCtx, cancel := context.WithCancel(ctx)
		job := &sessionJob{
			gen:         gen,
			kind:        kind,
			req:         req,
			reconnectCh: make(chan struct{}, 1),
			cancel:      cancel,
		}
		current = job
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer cancel()
			final := m.runDeviceJob(jobCtx, job, serverGuard)
			m.emitEvent(sessionEvent{gen: gen, kind: "finished", snapshot: normalizeSessionState(final)})
		}()
	}

	handleFeatures := func(mic, clip, file bool) error {
		oldMic, oldClip, oldFile := m.features()
		if mic == oldMic && clip == oldClip && file == oldFile {
			return nil
		}
		if mic && !oldMic {
			if err := validateMicFeature(m.paths)(m.loadLatestConfig()); err != nil {
				return err
			}
		}
		if clip && !oldClip {
			if err := validateClipboardFeature(m.paths)(m.loadLatestConfig()); err != nil {
				return err
			}
		}
		if file && !oldFile {
			if err := validateFileTransferFeature(m.paths)(m.loadLatestConfig()); err != nil {
				return err
			}
		}
		if (mic || clip || file) && !infraReady {
			if err := ensureInfra(); err != nil {
				return err
			}
		}

		m.setRuntimeFeatures(mic, clip, file)
		rt.SetDesired(featureMic, mic)
		rt.SetDesired(featureClipboard, clip)
		rt.SetDesired(featureFile, file)
		if !file && m.transfer != nil {
			// 关闭文件互传时立即取消正在进行的传输，未开始的任务随后会被 StartTransfer 拒绝。
			_ = m.transfer.Cancel()
		}
		m.con.Info(fmt.Sprintf("功能开关已更新：麦克风%s，剪贴板同步%s，文件互传%s。", onOffText(mic), onOffText(clip), onOffText(file)))

		setAllOffState := func() {
			m.setSnapshot(uibridge.SessionState{State: sessionIdle, Message: allFeaturesOffMessage()})
		}
		if manualDisconnected {
			return nil
		}
		if current != nil {
			if current.kind == "disconnect" {
				return nil
			}
			if current.canceled {
				if !mic && !clip && !file {
					pending = nil
					setAllOffState()
				} else if pending == nil {
					// 旧任务正在取消但尚未收尾：先记下新的自动连接请求，
					// 避免旧任务 finished 后停在 idle（例如快速关闭再开启功能、或功能失败后重开）。
					pending = &pendingJob{kind: "auto"}
					m.setSnapshot(uibridge.SessionState{State: sessionConnecting, Message: "正在寻找可用设备…"})
				}
				return nil
			}
			if !mic && !clip && !file {
				pending = nil
				setAllOffState()
				rt.UnbindAll()
				cancelCurrent(false)
				return nil
			}
			// 仍处于当前设备会话（运行中或等待重连）：控制器已按最新 desired 协调，
			// 不重启设备会话，也不重启其他未变化的功能。
			return nil
		}
		if !mic && !clip && !file {
			pending = nil
			setAllOffState()
			return nil
		}
		m.setSnapshot(uibridge.SessionState{State: sessionConnecting, Message: "正在寻找可用设备…"})
		startJob("auto", nil)
		return nil
	}

	handleFeatureEvent := func(job *sessionJob, fe *featureEvent) {
		if fe == nil || fe.Outcome.Kind == outcomeStopped {
			return
		}
		switch fe.Outcome.Kind {
		case outcomeDeviceLost:
			if job.reconnecting {
				return
			}
			job.reconnecting = true
			rt.UnbindAll()
			msg := "设备连接已断开。"
			if fe.Outcome.Err != nil {
				msg = fe.Outcome.Err.Error()
			}
			m.con.Warn(msg)
			m.con.Plain("  小米 HyperOS 等系统在锁屏 / 解锁时会重启 adbd，ADB 会短暂断开一下；不是功能异常。")
			m.con.Color(fmt.Sprintf("  正在等待设备重连并自动恢复（最多 %d 秒；点击设置页“断开所有”可停止）……", m.opts.ReconnectSec), console.AttrYellow)
			st := connectedSnapshot(sessionReconnecting, &job.target.Device, job.target.Info, job.target.ConnectedAddr, job.req,
				fmt.Sprintf("等待设备重连（最多 %d 秒）", m.opts.ReconnectSec))
			m.setSnapshot(st)
			select {
			case job.reconnectCh <- struct{}{}:
			default:
			}
		case outcomeFatal:
			if fe.Outcome.Err != nil && m.con != nil {
				m.con.Bad(fe.Outcome.Err.Error())
			}
			if job.reconnecting {
				return
			}
			if rt.AnyRunnable() {
				return
			}
			msg := "当前没有可运行的功能。"
			if fe.Outcome.Err != nil {
				msg = fe.Outcome.Err.Error()
			}
			m.setSnapshot(uibridge.SessionState{State: sessionIdle, Message: msg})
			pending = nil
			job.canceled = true
			job.disconnectOnCleanup.Store(true)
			job.cancel()
		}
	}

	if mic0 || clip0 || file0 {
		m.setSnapshot(uibridge.SessionState{State: sessionConnecting, Message: "正在寻找可用设备…"})
		startJob("auto", nil)
	}

	for {
		select {
		case cmd := <-m.cmdCh:
			switch cmd.kind {
			case "connect":
				manualDisconnected = false
				if m.transfer != nil {
					_ = m.transfer.Cancel()
				}
				r := cmd.req
				if r.DeviceName == "" {
					r.DeviceName = requestDisplayName(&r)
				}
				m.setSnapshot(uibridge.SessionState{
					State:      sessionConnecting,
					DeviceID:   r.DeviceID,
					DeviceName: r.DeviceName,
					Connection: r.Connection,
					Serial:     r.Serial,
					Address:    r.Address,
					Message:    "正在连接：" + requestDisplayName(&r),
				})
				pending = &pendingJob{kind: "connect", req: &r}
				rt.UnbindAll()
				if current != nil {
					cancelCurrent(true)
				} else {
					p := pending
					pending = nil
					startJob(p.kind, p.req)
				}
			case "disconnect":
				prev := m.Session()
				manualDisconnected = true
				if m.transfer != nil {
					_ = m.transfer.Cancel()
				}
				m.con.Info("正在断开所有连接……")
				m.setSnapshot(uibridge.SessionState{
					State:      sessionDisconnected,
					DeviceID:   prev.DeviceID,
					DeviceName: prev.DeviceName,
					Connection: prev.Connection,
					Serial:     prev.Serial,
					Address:    prev.Address,
					Message:    "已断开所有连接",
				})
				pending = nil
				rt.UnbindAll()
				if current != nil {
					cancelCurrent(true)
				} else {
					startJob("disconnect", nil)
				}
			case "features":
				err := handleFeatures(cmd.mic, cmd.clip, cmd.file)
				if cmd.reply != nil {
					cmd.reply <- err
				}
			}
		case ev := <-m.eventCh:
			if ev.kind == "feature" {
				if current == nil || current.canceled || ev.feature == nil {
					continue
				}
				if current.deviceGen == 0 || ev.feature.DeviceGen != current.deviceGen {
					continue
				}
				handleFeatureEvent(current, ev.feature)
				continue
			}
			if current == nil || ev.gen != current.gen {
				continue
			}
			switch ev.kind {
			case "ready":
				if current.canceled || ev.target == nil {
					continue
				}
				m.nextDeviceGen++
				current.deviceGen = m.nextDeviceGen
				current.target = *ev.target
				current.reconnecting = false
				if ev.req != nil {
					current.req = ev.req
				}
				m.setSnapshot(connectedSnapshot(sessionRunning, &current.target.Device, current.target.Info, current.target.ConnectedAddr, current.req, ""))
				rt.BindAll(current.target, current.deviceGen)
			case "finished":
				old := current
				if !old.canceled {
					m.setSnapshot(ev.snapshot)
				}
				rt.UnbindAll()
				current = nil
				if m.transfer != nil {
					_ = m.transfer.Cancel()
				}
				if pending != nil {
					p := pending
					pending = nil
					startJob(p.kind, p.req)
				}
			}
		case <-ctx.Done():
			pending = nil
			if current != nil {
				current.canceled = true
				current.cancel()
			}
			m.wg.Wait()
			return
		}
	}
}
