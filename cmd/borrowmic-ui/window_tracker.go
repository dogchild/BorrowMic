package main

import (
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"borrowmic/internal/config"
)

const (
	windowPlacementSaveDelay = 400 * time.Millisecond
	// 隐藏创建的最大化窗口等待前端首屏渲染完成信号的最长时间；超时后无条件显示，避免脚本异常时窗口一直不可见。
	// 留出足够余量，避免低负载机器上 WebView2/前端启动稍慢时兜底先于首屏渲染触发，又出现空白间隔。
	maximisedRevealFallback = 2500 * time.Millisecond
)

// windowProbe 抽象出跟踪窗口所需的最小窗口接口，*application.WebviewWindow 天然满足。
type windowProbe interface {
	Position() (int, int)
	Size() (int, int)
	IsMaximised() bool
	IsMinimised() bool
}

type windowProbeState struct {
	X, Y, Width, Height int
	HasBounds           bool
	Maximised           bool
	Minimised           bool
}

// windowTracker 持续记录最近一次正常窗口尺寸/位置与最大化标记，并以防抖方式写入 config.json。
// 最小化或最大化时的屏幕矩形不会覆盖正常尺寸；关闭窗口时在 Wails 默认关闭处理前抓取最终状态。
type windowTracker struct {
	configPath string
	probe      windowProbe
	debounce   time.Duration

	mu           sync.Mutex
	armed        bool
	closed       bool
	dirty        bool
	hasPlacement bool
	placement    config.WindowPlacement
	captureSeq   uint64
	timer        *time.Timer

	saveMu sync.Mutex
}

func newWindowTracker(configPath string, probe windowProbe, initial *config.WindowPlacement, debounce time.Duration) *windowTracker {
	if debounce <= 0 {
		debounce = windowPlacementSaveDelay
	}
	t := &windowTracker{
		configPath: configPath,
		probe:      probe,
		debounce:   debounce,
	}
	if initial != nil && initial.Width > 0 && initial.Height > 0 {
		t.placement = *initial
		t.hasPlacement = true
	}
	return t
}

// Arm 在窗口加载完成、初始位置已经落定后启用采样，避免启动阶段的临时定位覆盖保存记录。
func (t *windowTracker) Arm() {
	if t.probe == nil {
		return
	}
	state := probeWindow(t.probe)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.armed {
		return
	}
	t.applyLocked(state)
	t.armed = true
}

// NoteActivity 由移动/缩放/最大化等窗口事件钩子调用，只重置防抖计时器，不立即查询窗口。
func (t *windowTracker) NoteActivity() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || !t.armed {
		return
	}
	t.captureSeq++
	seq := t.captureSeq
	if t.timer != nil {
		t.timer.Stop()
	}
	t.timer = time.AfterFunc(t.debounce, func() {
		t.onDebounce(seq)
	})
}

func (t *windowTracker) onDebounce(seq uint64) {
	t.mu.Lock()
	if t.closed || !t.armed || seq != t.captureSeq {
		t.mu.Unlock()
		return
	}
	t.timer = nil
	t.mu.Unlock()

	state := probeWindow(t.probe)

	t.mu.Lock()
	if t.closed || !t.armed || seq != t.captureSeq {
		t.mu.Unlock()
		return
	}
	changed := t.applyLocked(state)
	if changed && t.hasPlacement {
		t.dirty = true
	}
	t.mu.Unlock()

	if changed {
		t.saveLatest()
	}
}

// CaptureOnClose 由 WindowClosing 事件钩子同步调用，在 Wails 默认关闭监听器执行前抓取最终几何。
func (t *windowTracker) CaptureOnClose() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	wasArmed := t.armed
	t.captureSeq++
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	t.mu.Unlock()

	var state windowProbeState
	if t.probe != nil {
		state = probeWindow(t.probe)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if wasArmed && !state.Minimised {
		t.applyLocked(state)
		if t.hasPlacement {
			t.dirty = true
		}
	}
	t.armed = false
}

// Flush 在 wailsApp.Run 返回后同步写入最终状态；与防抖保存共用 saveMu，保证最后一次写入是最新快照。
func (t *windowTracker) Flush() {
	t.mu.Lock()
	t.closed = true
	t.armed = false
	t.captureSeq++
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	shouldSave := t.dirty && t.hasPlacement
	t.mu.Unlock()

	if shouldSave {
		t.saveLatest()
	}
}

func (t *windowTracker) applyLocked(state windowProbeState) bool {
	if state.Minimised {
		return false
	}
	if state.Maximised {
		if t.hasPlacement && !t.placement.Maximised {
			t.placement.Maximised = true
			return true
		}
		return false
	}
	if !state.HasBounds {
		return false
	}
	next := config.WindowPlacement{
		X:      state.X,
		Y:      state.Y,
		Width:  state.Width,
		Height: state.Height,
	}
	if t.hasPlacement && t.placement == next {
		return false
	}
	t.placement = next
	t.hasPlacement = true
	return true
}

func (t *windowTracker) saveLatest() {
	if t.configPath == "" {
		return
	}
	t.saveMu.Lock()
	defer t.saveMu.Unlock()

	t.mu.Lock()
	if !t.hasPlacement {
		t.mu.Unlock()
		return
	}
	snapshot := t.placement
	t.mu.Unlock()

	_ = config.Update(t.configPath, func(c *config.Config) error {
		c.WindowPlacement = &snapshot
		return nil
	})
}

func probeWindow(probe windowProbe) windowProbeState {
	state := windowProbeState{
		Maximised: probe.IsMaximised(),
		Minimised: probe.IsMinimised(),
	}
	if state.Minimised || state.Maximised {
		return state
	}
	x, y := probe.Position()
	width, height := probe.Size()
	if width > 0 && height > 0 {
		state.X = x
		state.Y = y
		state.Width = width
		state.Height = height
		state.HasBounds = true
	}
	return state
}

// windowRevealer 负责在首屏渲染完成后一次性显示隐藏创建的最大化窗口。
// 超过 fallback 仍未收到前端信号时按超时兜底显示，保证页面脚本异常时窗口不会一直不可见。
// 兜底计时仍从创建 revealer（wailsApp.Run 之前）起算，不往后拖；但真正调用显示必须等窗口
// 就绪（MarkReady：收到 WindowRuntimeReady 或 WebViewNavigationCompleted，说明 Wails 已真实
// 创建窗口且主循环在运行）。否则若进程在 Run 完成平台初始化前被卡住超过 fallback，Wails 的
// Maximise 会退化为设置 StartState=WindowStateMaximised，落到“最大化后仍按 (X, Y) setPosition”
// 的错位路径。计时到点时若尚未就绪，只记下已到点，等就绪信号一到立即显示，不再额外等待。
type windowRevealer struct {
	mu       sync.Mutex
	revealed bool
	ready    bool
	timedOut bool
	timer    *time.Timer
	maximise func()
	show     func()
	arm      func()
}

func newWindowRevealer(maximise, show, arm func(), fallback time.Duration) *windowRevealer {
	r := &windowRevealer{
		maximise: maximise,
		show:     show,
		arm:      arm,
	}
	r.mu.Lock()
	r.timer = time.AfterFunc(fallback, r.onTimeout)
	r.mu.Unlock()
	return r
}

// MarkReady 由窗口就绪事件钩子调用（窗口已真正创建）；若兜底计时已到点则立即显示，
// 否则继续等计时到点或前端 NotifyWindowReady 触发的 Reveal。
func (r *windowRevealer) MarkReady() {
	r.mu.Lock()
	r.ready = true
	shouldReveal := r.timedOut && !r.revealed
	r.mu.Unlock()
	if shouldReveal {
		r.Reveal()
	}
}

// onTimeout 是 fallback 计时器回调：窗口已就绪时按原逻辑兜底显示；尚未就绪时只记下
// “已到点”，由 MarkReady 在就绪后立即显示。
func (r *windowRevealer) onTimeout() {
	r.mu.Lock()
	if r.revealed {
		r.mu.Unlock()
		return
	}
	r.timedOut = true
	ready := r.ready
	r.mu.Unlock()
	if ready {
		r.Reveal()
	}
}

// Reveal 只执行一次：先最大化隐藏窗口再显示，最后才开始采样窗口位置与尺寸。
func (r *windowRevealer) Reveal() {
	r.mu.Lock()
	if r.revealed {
		r.mu.Unlock()
		return
	}
	r.revealed = true
	timer := r.timer
	r.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	if r.maximise != nil {
		r.maximise()
	}
	if r.show != nil {
		r.show()
	}
	if r.arm != nil {
		r.arm()
	}
}

// attachWindowTracker 安装窗口事件钩子：钩子同步执行且先于 Wails 默认关闭监听器，
// 使关闭前能可靠抓取窗口最终位置与状态。
// startMaximised 为 true 时窗口以 Hidden 方式创建（见 main.go）：导航/运行时就绪只表示页面框架加载完，
// 还不能保证首屏数据已渲染，因此返回的 windowRevealer 必须由前端在首屏 render() 后通过 NotifyWindowReady
// 触发显示（超时则自动兜底显示，但兜底必须等 WindowRuntimeReady / WebViewNavigationCompleted 标记就绪后
// 才真正调用 Maximise/Show）；普通启动仍由 WindowRuntimeReady 启用窗口跟踪。
func attachWindowTracker(win *application.WebviewWindow, tracker *windowTracker, startMaximised bool) *windowRevealer {
	var revealer *windowRevealer
	if startMaximised {
		revealer = newWindowRevealer(
			func() { win.Maximise() },
			func() { win.Show() },
			tracker.Arm,
			maximisedRevealFallback,
		)
		// 这两个事件只会在窗口真正创建后由 Wails 触发；兜底计时到点但窗口尚未就绪时，
		// 由它们触发首次显示，避免在平台初始化完成前调用 Maximise/Show 退化成 StartState。
		for _, eventType := range []events.WindowEventType{
			events.Common.WindowRuntimeReady,
			events.Windows.WebViewNavigationCompleted,
		} {
			win.RegisterHook(eventType, func(*application.WindowEvent) {
				revealer.MarkReady()
			})
		}
	} else {
		win.RegisterHook(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
			tracker.Arm()
		})
	}
	activityEvents := []events.WindowEventType{
		events.Common.WindowDidMove,
		events.Common.WindowDidResize,
		events.Common.WindowMaximise,
		events.Common.WindowUnMaximise,
		events.Common.WindowRestore,
	}
	for _, eventType := range activityEvents {
		win.RegisterHook(eventType, func(*application.WindowEvent) {
			tracker.NoteActivity()
		})
	}
	win.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
		tracker.CaptureOnClose()
	})
	return revealer
}

func collectWorkAreas(screens []*application.Screen) []screenWorkArea {
	areas := make([]screenWorkArea, 0, len(screens))
	for _, screen := range screens {
		if screen == nil {
			continue
		}
		workArea := screen.WorkArea
		if workArea.Width <= 0 || workArea.Height <= 0 {
			continue
		}
		areas = append(areas, screenWorkArea{
			X:      workArea.X,
			Y:      workArea.Y,
			Width:  workArea.Width,
			Height: workArea.Height,
		})
	}
	return areas
}
