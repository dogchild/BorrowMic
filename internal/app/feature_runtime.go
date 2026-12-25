package app

import (
	"context"
	"errors"
	"sync"

	"borrowmic/internal/adb"
	"borrowmic/internal/cli"
	"borrowmic/internal/config"
	"borrowmic/internal/console"
)

var errNilWorker = errors.New("功能控制器未创建 worker")

// featureID 是功能控制器的稳定标识。新增功能时只需注册新的 spec，
// 不需要修改设备会话、重连、热加载等公共流程。
type featureID string

const (
	featureMic       featureID = "mic"
	featureClipboard featureID = "clipboard"
)

type deviceTarget struct {
	Device        adb.Device
	Info          adb.DeviceInfo
	ConnectedAddr string
}

type featureOutcomeKind int

const (
	outcomeStopped featureOutcomeKind = iota
	outcomeDeviceLost
	outcomeFatal
)

type featureOutcome struct {
	Kind featureOutcomeKind
	Err  error
}

// featureWorker 的一次 Run 对应设备的一个运行代次；返回值表示最终结果。
// 可重试的本地错误应在 worker 内部消化，只有无法继续或设备断开才返回。
type featureWorker interface {
	Run(ctx context.Context, target deviceTarget) featureOutcome
}

type featureEnv struct {
	opts         *cli.Options
	paths        Paths
	con          *console.Console
	loadConfig   func() *config.Config
	verifyServer func()
	// micOrClipboardActive 返回当前是否启用了麦克风或剪贴板同步（两者由 scrcpy/clipbridge 负责断线检测）。
	micOrClipboardActive func() bool
}

type featureSpec struct {
	ID        featureID
	Validate  func(cfg *config.Config) error
	NewWorker func() featureWorker
}

type featureEvent struct {
	Feature    featureID
	DeviceGen  uint64
	FeatureGen uint64
	Outcome    featureOutcome
}

type featureRuntime struct {
	order       []featureID
	controllers map[featureID]*featureController
}

func newFeatureRuntime(parent context.Context, specs []featureSpec, sink func(featureEvent)) *featureRuntime {
	rt := &featureRuntime{
		order:       make([]featureID, 0, len(specs)),
		controllers: make(map[featureID]*featureController, len(specs)),
	}
	for _, spec := range specs {
		ctrl := newFeatureController(parent, spec, sink)
		rt.order = append(rt.order, spec.ID)
		rt.controllers[spec.ID] = ctrl
		ctrl.start()
	}
	return rt
}

func (rt *featureRuntime) spec(id featureID) (featureSpec, bool) {
	if rt == nil {
		return featureSpec{}, false
	}
	ctrl, ok := rt.controllers[id]
	if !ok {
		return featureSpec{}, false
	}
	return ctrl.spec, true
}

func (rt *featureRuntime) SetDesired(id featureID, desired bool) {
	if ctrl, ok := rt.controllers[id]; ok {
		ctrl.SetDesired(desired)
	}
}

func (rt *featureRuntime) BindAll(target deviceTarget, deviceGen uint64) {
	for _, id := range rt.order {
		rt.controllers[id].Bind(target, deviceGen)
	}
}

func (rt *featureRuntime) UnbindAll() {
	for _, id := range rt.order {
		rt.controllers[id].Unbind()
	}
}

func (rt *featureRuntime) WaitAllCleanup(ctx context.Context) error {
	for _, id := range rt.order {
		if err := rt.controllers[id].WaitCleanup(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (rt *featureRuntime) AnyRunnable() bool {
	for _, id := range rt.order {
		if rt.controllers[id].Runnable() {
			return true
		}
	}
	return false
}

func (rt *featureRuntime) Close() {
	for _, id := range rt.order {
		rt.controllers[id].Close()
	}
}

// featureController 是通用功能协调器：只管理期望开关、绑定设备、运行代次与异步清理，
// 不包含任何具体功能逻辑。
type featureController struct {
	spec   featureSpec
	parent context.Context
	sink   func(featureEvent)

	mu         sync.Mutex
	desired    bool
	bound      bool
	target     deviceTarget
	deviceGen  uint64
	stateEpoch uint64
	featureGen uint64
	blocked    bool
	idleCh     chan struct{}
	idleClosed bool

	notify  chan struct{}
	stopCh  chan struct{}
	doneCh  chan struct{}
	closeMu sync.Once
}

func newFeatureController(parent context.Context, spec featureSpec, sink func(featureEvent)) *featureController {
	idle := make(chan struct{})
	close(idle)
	return &featureController{
		spec:       spec,
		parent:     parent,
		sink:       sink,
		idleCh:     idle,
		idleClosed: true,
		notify:     make(chan struct{}, 1),
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
	}
}

func (c *featureController) start() {
	go c.supervise()
}

func (c *featureController) signal() {
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

func (c *featureController) SetDesired(desired bool) {
	c.mu.Lock()
	if c.desired != desired {
		c.desired = desired
		c.blocked = false
		c.stateEpoch++
	}
	c.mu.Unlock()
	c.signal()
}

func (c *featureController) Bind(target deviceTarget, deviceGen uint64) {
	c.mu.Lock()
	c.bound = true
	c.target = target
	c.deviceGen = deviceGen
	c.blocked = false
	c.stateEpoch++
	c.mu.Unlock()
	c.signal()
}

func (c *featureController) Unbind() {
	c.mu.Lock()
	if c.bound {
		c.bound = false
		c.target = deviceTarget{}
		c.deviceGen = 0
		c.blocked = false
		c.stateEpoch++
	}
	c.mu.Unlock()
	c.signal()
}

func (c *featureController) Runnable() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.desired && c.bound && !c.blocked
}

func (c *featureController) markActiveLocked() {
	if c.idleClosed {
		c.idleCh = make(chan struct{})
		c.idleClosed = false
	}
}

func (c *featureController) markIdleLocked() {
	if !c.idleClosed {
		close(c.idleCh)
		c.idleClosed = true
	}
}

func (c *featureController) WaitCleanup(ctx context.Context) error {
	for {
		c.mu.Lock()
		ch := c.idleCh
		idle := c.idleClosed
		c.mu.Unlock()
		if idle {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *featureController) Close() {
	c.closeMu.Do(func() {
		close(c.stopCh)
		<-c.doneCh
	})
}

func (c *featureController) emit(deviceGen, featureGen uint64, out featureOutcome) {
	if c.sink == nil {
		return
	}
	c.sink(featureEvent{
		Feature:    c.spec.ID,
		DeviceGen:  deviceGen,
		FeatureGen: featureGen,
		Outcome:    out,
	})
}

func (c *featureController) supervise() {
	defer close(c.doneCh)

	var (
		active           bool
		activeCancel     context.CancelFunc
		activeDone       chan struct{}
		activeOutcome    chan featureOutcome
		activeDeviceGen  uint64
		activeFeatureGen uint64
		activeEpoch      uint64
	)

	stopActive := func() {
		if !active {
			return
		}
		activeCancel()
		<-activeDone
		<-activeOutcome
		active = false
		activeCancel = nil
		activeDone = nil
		activeOutcome = nil
		c.mu.Lock()
		c.markIdleLocked()
		c.mu.Unlock()
	}

	for {
		c.mu.Lock()
		desired := c.desired
		bound := c.bound
		blocked := c.blocked
		target := c.target
		deviceGen := c.deviceGen
		epoch := c.stateEpoch
		c.mu.Unlock()

		wantRun := desired && bound && !blocked

		if active {
			if !wantRun || activeEpoch != epoch || activeDeviceGen != deviceGen {
				stopActive()
				continue
			}
			select {
			case <-c.stopCh:
				stopActive()
				return
			case <-c.notify:
				continue
			case <-activeDone:
				out := <-activeOutcome
				active = false
				activeCancel = nil
				activeDone = nil
				activeOutcome = nil
				c.mu.Lock()
				c.markIdleLocked()
				stillCurrent := c.desired && c.bound && c.deviceGen == activeDeviceGen && c.stateEpoch == activeEpoch
				if stillCurrent {
					// Worker 自行结束：阻止 supervisor 在期望状态不变时无限重启，
					// 等下一次 Bind（新设备/重连）或开关切换后再启动。
					c.blocked = true
				}
				c.mu.Unlock()
				if stillCurrent && (out.Kind == outcomeDeviceLost || out.Kind == outcomeFatal) {
					c.emit(activeDeviceGen, activeFeatureGen, out)
				}
				continue
			}
		}

		if wantRun {
			c.mu.Lock()
			// 再次确认状态未在锁外发生变化。
			if !c.desired || !c.bound || c.blocked || c.stateEpoch != epoch || c.deviceGen != deviceGen {
				c.mu.Unlock()
				continue
			}
			c.featureGen++
			fgen := c.featureGen
			c.markActiveLocked()
			c.mu.Unlock()

			runCtx, cancel := context.WithCancel(c.parent)
			done := make(chan struct{})
			outCh := make(chan featureOutcome, 1)
			worker := c.spec.NewWorker()
			go func() {
				defer close(done)
				var out featureOutcome
				if worker == nil {
					out = featureOutcome{Kind: outcomeFatal, Err: errNilWorker}
				} else {
					out = worker.Run(runCtx, target)
				}
				if runCtx.Err() != nil {
					out = featureOutcome{Kind: outcomeStopped}
				}
				outCh <- out
			}()
			active = true
			activeCancel = cancel
			activeDone = done
			activeOutcome = outCh
			activeDeviceGen = deviceGen
			activeFeatureGen = fgen
			activeEpoch = epoch
			continue
		}

		select {
		case <-c.stopCh:
			return
		case <-c.notify:
		}
	}
}
