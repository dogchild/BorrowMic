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
	"borrowmic/internal/clipbridge"
	"borrowmic/internal/config"
	"borrowmic/internal/console"
	"borrowmic/internal/scrcpy"
	"borrowmic/internal/session"
	"borrowmic/internal/uibridge"
	"borrowmic/internal/winclip"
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
	reply chan error
}

type sessionEvent struct {
	gen   uint64
	kind  string // state | finished
	state uibridge.SessionState
}

type sessionJob struct {
	gen                 uint64
	kind                string // auto | connect | resume | disconnect
	micEnabled          bool
	clipCtl             *clipboardControl
	cancel              context.CancelFunc
	canceled            bool
	disconnectOnCleanup atomic.Bool
}

type pendingJob struct {
	kind string // auto | connect | resume
	req  *uibridge.ConnectRequest
}

// desktopSessionManager 是桌面后台的唯一会话执行器：
// 同一时间只允许一个采音/剪贴板会话，命令串行执行，UI 进程通过本机日志桥控制它。
type desktopSessionManager struct {
	paths Paths
	opts  *cli.Options
	con   *console.Console
	save  saveRuntimeFunc

	noClipboard bool

	mu          sync.RWMutex
	micEnabled  bool
	clipEnabled bool
	snapshot    uibridge.SessionState
	fatalErr    error
	started     bool
	runCtx      context.Context

	cmdCh   chan sessionCommand
	eventCh chan sessionEvent
	wg      sync.WaitGroup
	nextGen uint64
}

func newDesktopSessionManager(opts *cli.Options, paths Paths, cfg *config.Config, save saveRuntimeFunc, con *console.Console) *desktopSessionManager {
	mic := cfg.MicEnabled
	clip := cfg.ClipboardSync && !opts.NoClipboard
	return &desktopSessionManager{
		paths:       paths,
		opts:        opts,
		con:         con,
		save:        save,
		noClipboard: opts.NoClipboard,
		micEnabled:  mic,
		clipEnabled: clip,
		snapshot:    uibridge.SessionState{State: sessionIdle},
		cmdCh:       make(chan sessionCommand, 16),
		eventCh:     make(chan sessionEvent, 32),
	}
}

func normalizeSessionState(st uibridge.SessionState) uibridge.SessionState {
	if st.State == "" {
		st.State = sessionIdle
	}
	return st
}

func (m *desktopSessionManager) Session() uibridge.SessionState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := normalizeSessionState(m.snapshot)
	st.MicEnabled = m.micEnabled
	st.ClipboardSync = m.clipEnabled
	return st
}

func (m *desktopSessionManager) features() (bool, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.micEnabled, m.clipEnabled
}

func (m *desktopSessionManager) setRuntimeFeatures(mic, clip bool) {
	m.mu.Lock()
	m.micEnabled = mic
	m.clipEnabled = clip
	m.mu.Unlock()
}

func onOffText(enabled bool) string {
	if enabled {
		return "开启"
	}
	return "关闭"
}

func allFeaturesOffMessage() string {
	return "所有功能均已关闭（麦克风、剪贴板同步）。在功能设置中开启至少一项并保存后将自动连接。"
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
	started, fatal, micEnabled, clipEnabled := m.started, m.fatalErr, m.micEnabled, m.clipEnabled
	m.mu.RUnlock()
	if fatal != nil {
		return fmt.Errorf("后台启动失败：%v", fatal)
	}
	if !started {
		return errors.New("后台会话尚未就绪，请稍候重试")
	}
	if !micEnabled && !clipEnabled {
		return errors.New("麦克风与剪贴板同步均已关闭，请先在功能设置中开启至少一项并保存")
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
	started, fatal, micEnabled, clipEnabled := m.started, m.fatalErr, m.micEnabled, m.clipEnabled
	m.mu.RUnlock()
	if fatal != nil {
		return fmt.Errorf("后台启动失败：%v", fatal)
	}
	if !started {
		return errors.New("后台会话尚未就绪，请稍候重试")
	}
	if !micEnabled && !clipEnabled {
		return errors.New("麦克风与剪贴板同步均已关闭")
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
	case m.cmdCh <- sessionCommand{kind: "features", mic: req.MicEnabled, clip: req.ClipboardSync, reply: reply}:
	default:
		return errors.New("后台命令较多，请稍后重试")
	}
	if runCtx == nil {
		runCtx = context.Background()
	}
	select {
	case err := <-reply:
		return err
	case <-time.After(8 * time.Second):
		return errors.New("后台更新功能超时，请稍后重试")
	case <-runCtx.Done():
		return errors.New("后台正在退出")
	}
}

func (m *desktopSessionManager) emitState(gen uint64, st uibridge.SessionState) {
	if gen == 0 {
		return
	}
	select {
	case m.eventCh <- sessionEvent{gen: gen, kind: "state", state: normalizeSessionState(st)}:
	case <-m.runCtx.Done():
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

// resumeRequestFromState 在热切换功能时尽量沿用当前会话的设备，避免重新配对或误切到其他设备。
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

	mic0, clip0 := m.features()
	if mic0 || clip0 {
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
		mic, clip := m.features()
		m.nextGen++
		gen := m.nextGen
		jobCtx, cancel := context.WithCancel(ctx)
		job := &sessionJob{gen: gen, kind: kind, micEnabled: mic, cancel: cancel}
		if mic && kind != "disconnect" {
			job.clipCtl = newClipboardControl(m.con, m.paths, clip)
		}
		current = job
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer cancel()
			final := m.runJob(jobCtx, job, req, serverGuard)
			ev := sessionEvent{gen: gen, kind: "finished", state: normalizeSessionState(final)}
			select {
			case m.eventCh <- ev:
			case <-ctx.Done():
			}
		}()
	}

	handleFeatures := func(mic, clip bool) error {
		oldMic, oldClip := m.features()
		if mic == oldMic && clip == oldClip {
			return nil
		}
		if mic && !oldMic {
			if _, err := os.Stat(m.paths.Scrcpy); err != nil {
				return fmt.Errorf("缺少 %s，无法开启麦克风", m.paths.Scrcpy)
			}
			cfg := m.loadLatestConfig()
			if audio.FindVirtualPair(cfg.VirtualPair) == nil {
				return errors.New(audio.VirtualPairMissingMessage)
			}
		}
		if clip {
			serverPath := clipboardServerPath(m.paths)
			if _, err := os.Stat(serverPath); err != nil {
				return fmt.Errorf("缺少 %s，无法开启剪贴板同步", serverPath)
			}
		}
		if (mic || clip) && !infraReady {
			if err := ensureInfra(); err != nil {
				return err
			}
		}

		m.setRuntimeFeatures(mic, clip)
		m.con.Info(fmt.Sprintf("功能开关已更新：麦克风%s，剪贴板同步%s。", onOffText(mic), onOffText(clip)))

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
				if !mic && !clip {
					pending = nil
					setAllOffState()
				}
				return nil
			}
			if !mic && !clip {
				pending = nil
				setAllOffState()
				cancelCurrent(false)
				return nil
			}
			if mic && current.micEnabled {
				if current.clipCtl != nil {
					current.clipCtl.setDesired(clip)
				}
				return nil
			}
			target := resumeRequestFromState(m.Session())
			cancelCurrent(false)
			if target != nil {
				pending = &pendingJob{kind: "resume", req: target}
			} else {
				pending = &pendingJob{kind: "auto"}
			}
			return nil
		}
		if !mic && !clip {
			pending = nil
			setAllOffState()
			return nil
		}
		m.setSnapshot(uibridge.SessionState{State: sessionConnecting, Message: "正在寻找可用设备…"})
		startJob("auto", nil)
		return nil
	}

	if mic0 || clip0 {
		m.setSnapshot(uibridge.SessionState{State: sessionConnecting, Message: "正在寻找可用设备…"})
		startJob("auto", nil)
	}

	for {
		select {
		case cmd := <-m.cmdCh:
			switch cmd.kind {
			case "connect":
				manualDisconnected = false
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
				if current != nil {
					cancelCurrent(true)
				} else {
					startJob("disconnect", nil)
				}
			case "features":
				err := handleFeatures(cmd.mic, cmd.clip)
				if cmd.reply != nil {
					cmd.reply <- err
				}
			}
		case ev := <-m.eventCh:
			if current == nil || ev.gen != current.gen {
				continue
			}
			switch ev.kind {
			case "state":
				if !current.canceled {
					m.setSnapshot(ev.state)
				}
			case "finished":
				old := current
				if !old.canceled {
					m.setSnapshot(ev.state)
				}
				current = nil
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

func (m *desktopSessionManager) runJob(ctx context.Context, job *sessionJob, req *uibridge.ConnectRequest, serverGuard *adbServerJob) uibridge.SessionState {
	if job.kind == "disconnect" {
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := adb.DisconnectAll(dctx, m.paths.Adb); err != nil {
			if ctx.Err() == nil {
				m.con.Warn("断开无线 ADB 连接失败：" + err.Error())
			}
		} else if ctx.Err() == nil {
			m.con.Info("已执行 adb disconnect，断开所有无线连接（USB 设备不会因此从 ADB 中消失）。")
		}
		return uibridge.SessionState{State: sessionDisconnected, Message: "已断开所有连接"}
	}

	manual := job.kind == "connect"
	resume := job.kind == "resume"
	var (
		audioSwitched bool
		hadTarget     bool
	)
	defer func() {
		if job.clipCtl != nil {
			job.clipCtl.stop()
		}
		if audioSwitched {
			if _, err := audio.RestoreAudioDefaults(m.paths.AudioState, false, m.con); err != nil {
				m.con.Bad("恢复默认录音失败：" + err.Error() + "；已保留备份 " + m.paths.AudioState + "，可运行“恢复默认音频设备.cmd”。")
			}
		}
		if job.disconnectOnCleanup.Load() || (hadTarget && ctx.Err() == nil) {
			dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := adb.DisconnectAll(dctx, m.paths.Adb); err != nil {
				m.con.Warn("断开无线 ADB 连接失败：" + err.Error())
			}
		}
	}()

	failIdle := func(msg string) uibridge.SessionState {
		if m.con != nil {
			m.con.Bad(msg)
		}
		return uibridge.SessionState{State: sessionIdle, Message: msg}
	}
	canceledState := func() uibridge.SessionState {
		return uibridge.SessionState{State: sessionIdle, Message: "已停止"}
	}

	var (
		device        *adb.Device
		info          adb.DeviceInfo
		connectedAddr string
	)
	if manual || resume {
		if req == nil {
			return failIdle("缺少当前设备信息，无法恢复连接。")
		}
		targetName := requestDisplayName(req)
		if manual {
			m.con.Info(fmt.Sprintf("正在断开所有无线连接并连接：%s……", targetName))
			if err := adb.DisconnectAll(ctx, m.paths.Adb); err != nil {
				if ctx.Err() != nil {
					return canceledState()
				}
				m.con.Warn("清理旧无线连接失败（继续尝试连接目标）：" + err.Error())
			}
		} else {
			m.con.Info(fmt.Sprintf("正在按新功能设置恢复当前设备：%s……", targetName))
		}
		switch req.Connection {
		case "wireless":
			latest := m.loadLatestConfig()
			rec, ok := findSavedWireless(latest, req.DeviceID, req.Address)
			if !ok && resume {
				rec = config.PairedDevice{ID: req.DeviceID, Name: req.DeviceName, Address: req.Address}
				ok = rec.ID != "" || rec.Address != ""
			}
			if !ok {
				return failIdle("未找到已保存的无线设备，请刷新连接页后重试。")
			}
			var err error
			device, info, connectedAddr, err = adb.ConnectSavedWireless(ctx, m.paths.Adb, rec, m.opts.WaitSec, m.con)
			if err != nil {
				if ctx.Err() != nil {
					return canceledState()
				}
				return failIdle("连接失败：" + err.Error())
			}
		case "usb":
			serial := req.Serial
			if serial == "" {
				serial = req.Address
			}
			var err error
			device, info, err = adb.ResolveUSBTarget(ctx, m.paths.Adb, req.DeviceID, serial)
			if err != nil {
				if ctx.Err() != nil {
					return canceledState()
				}
				return failIdle("连接失败：" + err.Error())
			}
		default:
			return failIdle("不支持的连接类型")
		}
	} else {
		workCfg := m.loadLatestConfig()
		var err error
		device, err = adb.ResolveDevice(ctx, m.paths.Adb, m.opts.Mode, m.opts.Serial, m.opts.Address, m.opts.WaitSec, workCfg, m.con)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return canceledState()
			}
			m.con.Warn("未找到可连接的设备：" + err.Error())
			return uibridge.SessionState{State: sessionIdle, Message: err.Error()}
		}
		info = adb.GetDeviceInfo(m.paths.Adb, *device)
		if device.Wireless {
			if adb.IsIPPortSerial(device.Serial) {
				connectedAddr = device.Serial
			} else if adb.IsIPPortSerial(workCfg.LastWirelessAddress) {
				connectedAddr = workCfg.LastWirelessAddress
			}
		}
	}
	if device == nil {
		return failIdle("未获取到设备")
	}
	hadTarget = true
	if ctx.Err() != nil {
		return canceledState()
	}
	if info.Serial == "" {
		info.Serial = device.Serial
		info.Wireless = device.Wireless
	}
	connType := "USB"
	if device.Wireless {
		connType = "无线"
	}
	m.con.Ok(fmt.Sprintf("设备：%s（Android %s，SDK %d）  %s %s", info.Model, info.Release, info.SDK, connType, device.Serial))

	// 先落档再做 SDK/虚拟声卡检查：连接一旦成功就必须保存，避免“连接过却没有保存”。
	if err := m.persistDevice(device, info, connectedAddr); err != nil {
		return failIdle("保存已连接设备信息失败：" + err.Error())
	}
	if info.SDK < 30 || info.SDK == 0 {
		if job.micEnabled {
			return failIdle(fmt.Sprintf("手机 Android SDK=%d（Android %s）；scrcpy 麦克风采集需要 Android 11（SDK 30）及以上。", info.SDK, info.Release))
		}
		return failIdle(fmt.Sprintf("手机 Android SDK=%d（Android %s）；剪贴板同步需要 Android 11（SDK 30）及以上。", info.SDK, info.Release))
	}
	if info.SDK == 30 {
		m.con.Warn("Android 11 启动 scrcpy 时手机必须保持解锁；建议升级到 Android 12+。")
	}

	var virtualPair *audio.Pair
	routeID := ""
	if job.micEnabled {
		latest := m.loadLatestConfig()
		virtualPair = audio.FindVirtualPair(latest.VirtualPair)
		if virtualPair == nil {
			return failIdle(audio.VirtualPairMissingMessage)
		}
		m.con.Ok(fmt.Sprintf("虚拟声卡：%s（输出端 '%s' / 录音端 '%s'）", virtualPair.Label, virtualPair.Render.Name, virtualPair.Capture.Name))
		if !m.opts.NoSwitchDefault {
			if err := audio.SwitchAudioToVirtual(*virtualPair, m.paths.AudioState); err != nil {
				return failIdle(err.Error())
			}
			audioSwitched = true
			routeID = virtualPair.Render.ID
			m.con.Ok("已临时把系统默认录音（麦克风）切到虚拟声卡（默认播放/扬声器保持不变，断开或退出时自动恢复）。")
		} else {
			m.con.Warn("已指定 -NoSwitchDefault：不修改默认录音设备，也不自动设置 scrcpy.exe 的按应用输出路由。")
		}
	}

	clipDesired := job.clipCtl != nil && job.clipCtl.isDesired()
	clipNote := "  剪贴板同步：随会话自动启动（仅在手机亮屏并解锁时双向同步）。"
	if !clipDesired {
		clipNote = "  剪贴板同步未启用（功能设置关闭或指定了 -NoClipboard）。"
	}
	if job.micEnabled {
		if clipDesired {
			m.con.Color(clipNote, console.AttrDarkGray)
		}
		job.clipCtl.attach(ctx, device.Serial)
	} else {
		m.con.Plain("  剪贴板同步运行中：仅在手机亮屏并解锁时双向同步。点击“断开所有”或右键托盘退出可停止。")
		m.con.Plain("")
	}

	runningState := connectedSnapshot(sessionRunning, device, info, connectedAddr, req, "")
	m.emitState(job.gen, runningState)

	if job.micEnabled {
		return m.runScrcpySession(ctx, job.gen, device, info, connectedAddr, req, routeID, job.clipCtl, serverGuard, virtualPair)
	}
	return m.runClipboardSession(ctx, job.gen, device, info, connectedAddr, req, serverGuard)
}

func (m *desktopSessionManager) runScrcpySession(
	ctx context.Context,
	gen uint64,
	device *adb.Device,
	info adb.DeviceInfo,
	connectedAddr string,
	req *uibridge.ConnectRequest,
	routeID string,
	clipCtl *clipboardControl,
	serverGuard *adbServerJob,
	virtualPair *audio.Pair,
) uibridge.SessionState {
	failIdle := func(msg string) uibridge.SessionState {
		m.con.Bad(msg)
		return uibridge.SessionState{State: sessionIdle, Message: msg}
	}
	stopHint := "点击设置页“断开所有”可停止；退出请右键托盘图标选择“退出”。"
	for {
		if ctx.Err() != nil {
			return uibridge.SessionState{State: sessionIdle, Message: "已停止"}
		}
		if serverGuard != nil {
			serverGuard.verify(m.paths, m.con)
		}
		scOpts := scrcpy.Options{
			ScrcpyPath:    m.paths.Scrcpy,
			ScrcpyDir:     m.paths.ScrcpyDir,
			Serial:        device.Serial,
			Source:        m.opts.Source,
			Codec:         m.opts.Codec,
			BitRate:       m.opts.BitRate,
			BufferMs:      m.opts.BufferMs,
			ScreenOff:     m.opts.ScreenOff,
			KeepAwake:     m.opts.KeepAwake,
			RouteRenderID: routeID,
			Stop:          ctx.Done(),
		}
		code, stopped, runErr := scrcpy.RunOnce(scOpts, m.con)
		if runErr != nil {
			return failIdle("启动 scrcpy 失败：" + runErr.Error())
		}
		if stopped || ctx.Err() != nil {
			return uibridge.SessionState{State: sessionIdle, Message: "已停止"}
		}
		if code == 2 && m.opts.ReconnectSec > 0 {
			if clipCtl != nil {
				clipCtl.detach()
			}
			m.con.Warn("与手机的连接已断开（scrcpy 退出码 2）。")
			m.con.Plain("  小米 HyperOS 等系统在锁屏 / 解锁时会重启 adbd，ADB 会短暂断开一下；不是麦克风异常。")
			m.con.Color(fmt.Sprintf("  正在等待设备重连并自动恢复采音（最多 %d 秒；%s）……", m.opts.ReconnectSec, stopHint), console.AttrYellow)
			m.emitState(gen, connectedSnapshot(sessionReconnecting, device, info, connectedAddr, req, fmt.Sprintf("等待设备重连（最多 %d 秒）", m.opts.ReconnectSec)))
			rcfg := m.reconnectConfig(device, connectedAddr)
			reconnected, reconnectedInfo := adb.WaitDeviceReconnect(ctx, m.paths.Adb, *device, info, m.opts.ReconnectSec, rcfg, m.con)
			if ctx.Err() != nil {
				return uibridge.SessionState{State: sessionIdle, Message: "已停止"}
			}
			if reconnected == nil {
				msg := fmt.Sprintf("等待 %d 秒后设备仍未重新连接。", m.opts.ReconnectSec)
				m.con.Bad(msg)
				m.con.Plain("  • 无线：确认手机“无线调试”仍开启、手机与电脑在同一 Wi-Fi；端口变化时可双击“启动无线ADB配对.cmd”只填新的连接端口（通常无需重新配对）。")
				m.con.Plain("  • 有线：确认数据线仍连接，手机已解锁并允许 USB 调试。")
				return uibridge.SessionState{State: sessionIdle, Message: msg}
			}
			device = reconnected
			info = reconnectedInfo
			if device.Wireless && adb.IsIPPortSerial(rcfg.LastWirelessAddress) {
				connectedAddr = rcfg.LastWirelessAddress
			}
			if err := m.persistDevice(device, info, connectedAddr); err != nil {
				return failIdle("保存重连后的设备信息失败：" + err.Error())
			}
			if info.SDK < 30 || info.SDK == 0 {
				return failIdle(fmt.Sprintf("重连后的设备 Android SDK=%d（Android %s）；scrcpy 麦克风采集需要 Android 11（SDK 30）及以上。", info.SDK, info.Release))
			}
			if info.SDK == 30 {
				m.con.Warn("Android 11 启动 scrcpy 时手机必须保持解锁；建议升级到 Android 12+。")
			}
			m.con.Ok(fmt.Sprintf("设备已重新连接：%s，继续采音。", device.Serial))
			if clipCtl != nil {
				clipCtl.attach(ctx, device.Serial)
			}
			m.emitState(gen, connectedSnapshot(sessionRunning, device, info, connectedAddr, req, ""))
			continue
		}
		if code != 0 {
			msg := fmt.Sprintf("scrcpy 退出码：%d", code)
			m.con.Bad(msg)
			m.con.Plain("常见原因：")
			m.con.Plain("  • 手机未解锁（Android 11 必须在启动时解锁）")
			m.con.Plain("  • 手机上其他应用占用了麦克风（通话、录音、语音助手等）")
			m.con.Plain("  • 部分厂商系统（如小米）拦截了后台/ADB 采音（尝试 -Source mic-voice-communication，或在开发者选项里允许“USB 调试（安全设置）”）")
			return uibridge.SessionState{State: sessionIdle, Message: msg}
		}
		return uibridge.SessionState{State: sessionIdle, Message: "scrcpy 已退出。"}
	}
}

func (m *desktopSessionManager) runClipboardSession(
	ctx context.Context,
	gen uint64,
	device *adb.Device,
	info adb.DeviceInfo,
	connectedAddr string,
	req *uibridge.ConnectRequest,
	serverGuard *adbServerJob,
) uibridge.SessionState {
	serverPath := clipboardServerPath(m.paths)
	failIdle := func(msg string) uibridge.SessionState {
		m.con.Bad(msg)
		return uibridge.SessionState{State: sessionIdle, Message: msg}
	}
	fastFailures := 0
	for {
		if ctx.Err() != nil {
			return uibridge.SessionState{State: sessionIdle, Message: "已停止"}
		}
		if serverGuard != nil {
			serverGuard.verify(m.paths, m.con)
		}
		serial := device.Serial
		rep := clipboardReporter(m.con, func() bool {
			return clipboardToPhoneReady(m.paths.Adb, serial)
		})
		started := time.Now()
		err := clipbridge.Run(ctx, clipbridge.Options{
			AdbPath:    m.paths.Adb,
			AdbDir:     m.paths.ScrcpyDir,
			ScrcpyPath: m.paths.Scrcpy,
			Serial:     serial,
			ServerPath: serverPath,
		}, winclip.System{}, rep)
		if ctx.Err() != nil {
			return uibridge.SessionState{State: sessionIdle, Message: "已停止"}
		}
		if err == nil {
			return uibridge.SessionState{State: sessionIdle, Message: "剪贴板同步已结束。"}
		}
		m.con.Warn("剪贴板同步已中断：" + err.Error())
		if m.opts.ReconnectSec <= 0 {
			return uibridge.SessionState{State: sessionIdle, Message: "剪贴板同步已中断：" + err.Error()}
		}
		if time.Since(started) < 2*time.Second {
			fastFailures++
		} else {
			fastFailures = 0
		}
		if fastFailures >= 3 {
			return failIdle("连续多次启动剪贴板同步失败，已停止。")
		}
		m.emitState(gen, connectedSnapshot(sessionReconnecting, device, info, connectedAddr, req, fmt.Sprintf("等待设备重连（最多 %d 秒）", m.opts.ReconnectSec)))
		m.con.Color(fmt.Sprintf("  2 秒后尝试恢复（最多等待设备重连 %d 秒；点击“断开所有”可停止）……", m.opts.ReconnectSec), console.AttrYellow)
		if !sleepWithContext(ctx, 2*time.Second) {
			return uibridge.SessionState{State: sessionIdle, Message: "已停止"}
		}
		if serverGuard != nil {
			serverGuard.verify(m.paths, m.con)
		}
		rcfg := m.reconnectConfig(device, connectedAddr)
		reconnected, reconnectedInfo := adb.WaitDeviceReconnect(ctx, m.paths.Adb, *device, info, m.opts.ReconnectSec, rcfg, m.con)
		if ctx.Err() != nil {
			return uibridge.SessionState{State: sessionIdle, Message: "已停止"}
		}
		if reconnected == nil {
			return failIdle(fmt.Sprintf("等待 %d 秒后设备仍未重新连接。", m.opts.ReconnectSec))
		}
		device = reconnected
		info = reconnectedInfo
		if device.Wireless && adb.IsIPPortSerial(rcfg.LastWirelessAddress) {
			connectedAddr = rcfg.LastWirelessAddress
		}
		if err := m.persistDevice(device, info, connectedAddr); err != nil {
			m.con.Warn("保存重连后的设备信息失败：" + err.Error())
		}
		if info.SDK < 30 || info.SDK == 0 {
			return failIdle(fmt.Sprintf("重连后的设备 Android SDK=%d（Android %s）；剪贴板同步需要 Android 11（SDK 30）及以上。", info.SDK, info.Release))
		}
		m.con.Ok(fmt.Sprintf("设备已重新连接：%s，继续剪贴板同步。", device.Serial))
		m.emitState(gen, connectedSnapshot(sessionRunning, device, info, connectedAddr, req, ""))
	}
}
