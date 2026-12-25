package main

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"borrowmic/internal/config"
)

type fakeWindowProbe struct {
	mu       sync.Mutex
	x, y     int
	w, h     int
	max, min bool
}

func (f *fakeWindowProbe) Position() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.x, f.y
}

func (f *fakeWindowProbe) Size() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.w, f.h
}

func (f *fakeWindowProbe) IsMaximised() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.max
}

func (f *fakeWindowProbe) IsMinimised() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.min
}

func (f *fakeWindowProbe) set(x, y, w, h int, maximised, minimised bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.x, f.y, f.w, f.h = x, y, w, h
	f.max, f.min = maximised, minimised
}

func TestWindowTrackerPersistsOnClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	probe := &fakeWindowProbe{x: 200, y: 120, w: 1100, h: 760}
	tracker := newWindowTracker(path, probe, nil, time.Hour)
	tracker.Arm()
	tracker.CaptureOnClose()
	tracker.Flush()

	got := config.Load(path, nil).WindowPlacement
	want := config.WindowPlacement{X: 200, Y: 120, Width: 1100, Height: 760}
	if got == nil || *got != want {
		t.Fatalf("关闭后应写入最终窗口位置：got=%+v want=%+v", got, want)
	}
}

func TestWindowTrackerDoesNotWriteBeforeArmed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	probe := &fakeWindowProbe{x: 200, y: 120, w: 1100, h: 760}
	tracker := newWindowTracker(path, probe, nil, time.Hour)
	tracker.Flush()
	if got := config.Load(path, nil).WindowPlacement; got != nil {
		t.Fatalf("未启用采样时不应写配置：%+v", got)
	}
}

func TestWindowTrackerKeepsNormalBoundsWhenMaximised(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	probe := &fakeWindowProbe{x: 200, y: 120, w: 1100, h: 760}
	tracker := newWindowTracker(path, probe, nil, time.Hour)
	tracker.Arm()
	probe.set(0, 0, 1920, 1040, true, false)
	tracker.CaptureOnClose()
	tracker.Flush()

	got := config.Load(path, nil).WindowPlacement
	want := config.WindowPlacement{X: 200, Y: 120, Width: 1100, Height: 760, Maximised: true}
	if got == nil || *got != want {
		t.Fatalf("最大化关闭应保留正常尺寸并标记最大化：got=%+v want=%+v", got, want)
	}
}

func TestWindowTrackerIgnoresMinimisedBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	probe := &fakeWindowProbe{x: 200, y: 120, w: 1100, h: 760}
	tracker := newWindowTracker(path, probe, nil, 10*time.Millisecond)
	tracker.Arm()

	probe.set(0, 0, 1920, 1040, true, false)
	tracker.NoteActivity()
	if !waitForPlacement(t, path, func(p *config.WindowPlacement) bool {
		return p != nil && p.Maximised && p.Width == 1100
	}) {
		t.Fatal("最大化后应防抖写入最大化标记")
	}

	// 最小化时窗口位置由系统移动到屏幕外，不能覆盖正常尺寸。
	probe.set(-32000, -32000, 160, 28, false, true)
	tracker.CaptureOnClose()
	tracker.Flush()

	got := config.Load(path, nil).WindowPlacement
	want := config.WindowPlacement{X: 200, Y: 120, Width: 1100, Height: 760, Maximised: true}
	if got == nil || *got != want {
		t.Fatalf("最小化关闭不应覆盖已保存状态：got=%+v want=%+v", got, want)
	}
}

func TestWindowTrackerDebouncesActivity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	probe := &fakeWindowProbe{x: 100, y: 100, w: 1000, h: 700}
	tracker := newWindowTracker(path, probe, nil, 20*time.Millisecond)
	tracker.Arm()

	probe.set(300, 200, 1200, 800, false, false)
	tracker.NoteActivity()
	probe.set(350, 250, 1220, 820, false, false)
	tracker.NoteActivity()

	if !waitForPlacement(t, path, func(p *config.WindowPlacement) bool {
		return p != nil && p.X == 350 && p.Y == 250 && p.Width == 1220 && p.Height == 820
	}) {
		t.Fatalf("防抖保存未写入最新位置：%+v", config.Load(path, nil).WindowPlacement)
	}
	tracker.Flush()
}

func TestWindowTrackerFlushKeepsLatestAfterUnmaximise(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	initial := &config.WindowPlacement{X: 200, Y: 120, Width: 1100, Height: 760, Maximised: true}
	probe := &fakeWindowProbe{x: 0, y: 0, w: 1920, h: 1040, max: true}
	tracker := newWindowTracker(path, probe, initial, time.Hour)
	tracker.Arm()

	// 取消最大化后窗口回到新的正常尺寸和位置。
	probe.set(150, 90, 1000, 700, false, false)
	tracker.CaptureOnClose()
	tracker.Flush()

	got := config.Load(path, nil).WindowPlacement
	want := config.WindowPlacement{X: 150, Y: 90, Width: 1000, Height: 700}
	if got == nil || *got != want {
		t.Fatalf("取消最大化后关闭应保存正常状态：got=%+v want=%+v", got, want)
	}
}

func waitForPlacement(t *testing.T, path string, match func(*config.WindowPlacement) bool) bool {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if match(config.Load(path, nil).WindowPlacement) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
