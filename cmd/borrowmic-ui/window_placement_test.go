package main

import (
	"testing"

	"borrowmic/internal/config"
)

func TestResolveWindowPlacementDefault(t *testing.T) {
	primary := screenWorkArea{X: 0, Y: 0, Width: 1920, Height: 1040}
	got := resolveWindowPlacement(nil, []screenWorkArea{primary})
	if !got.Centered || got.Width != 980 || got.Height != 720 || got.Maximised {
		t.Fatalf("无记录应默认 980x720 居中：%+v", got)
	}

	invalid := &config.WindowPlacement{X: 10, Y: 10, Width: 0, Height: 700, Maximised: true}
	got = resolveWindowPlacement(invalid, []screenWorkArea{primary})
	if !got.Centered || got.Width != 980 || got.Height != 720 || got.Maximised {
		t.Fatalf("无效记录应回退默认: %+v", got)
	}

	valid := &config.WindowPlacement{X: 100, Y: 100, Width: 1000, Height: 700}
	got = resolveWindowPlacement(valid, nil)
	if !got.Centered || got.Width != 980 || got.Height != 720 {
		t.Fatalf("无屏幕信息应回退默认: %+v", got)
	}
}

func TestResolveWindowPlacementRestoresInsideScreen(t *testing.T) {
	primary := screenWorkArea{X: 0, Y: 0, Width: 1920, Height: 1040}
	saved := &config.WindowPlacement{X: 200, Y: 120, Width: 1100, Height: 760}
	got := resolveWindowPlacement(saved, []screenWorkArea{primary})
	want := restoredWindow{X: 200, Y: 120, Width: 1100, Height: 760}
	if got != want {
		t.Fatalf("屏幕内记录应原样恢复：got=%+v want=%+v", got, want)
	}
}

func TestResolveWindowPlacementClampsToWorkArea(t *testing.T) {
	primary := screenWorkArea{X: 0, Y: 0, Width: 1920, Height: 1040}
	saved := &config.WindowPlacement{X: 1500, Y: 900, Width: 1000, Height: 700}
	got := resolveWindowPlacement(saved, []screenWorkArea{primary})
	want := restoredWindow{X: 920, Y: 340, Width: 1000, Height: 700}
	if got != want {
		t.Fatalf("越界位置应夹回工作区：got=%+v want=%+v", got, want)
	}
}

func TestResolveWindowPlacementMovesFromDisconnectedMonitor(t *testing.T) {
	primary := screenWorkArea{X: 0, Y: 0, Width: 1920, Height: 1040}
	right := screenWorkArea{X: 1920, Y: 0, Width: 1920, Height: 1040}
	saved := &config.WindowPlacement{X: 5000, Y: 100, Width: 1000, Height: 700}
	got := resolveWindowPlacement(saved, []screenWorkArea{primary, right})
	want := restoredWindow{X: 2840, Y: 100, Width: 1000, Height: 700}
	if got != want {
		t.Fatalf("原显示器断开应迁到最近屏幕并保留尺寸：got=%+v want=%+v", got, want)
	}

	// 原位置在屏幕左侧之外时也应回到最近屏幕。
	farLeft := &config.WindowPlacement{X: -4000, Y: 100, Width: 1000, Height: 700}
	got = resolveWindowPlacement(farLeft, []screenWorkArea{primary, right})
	want = restoredWindow{X: 0, Y: 100, Width: 1000, Height: 700}
	if got != want {
		t.Fatalf("左侧屏外记录应夹到最近屏幕：got=%+v want=%+v", got, want)
	}
}

func TestResolveWindowPlacementShrinksForSmallerScreen(t *testing.T) {
	small := screenWorkArea{X: 0, Y: 0, Width: 1366, Height: 728}
	saved := &config.WindowPlacement{X: 100, Y: 80, Width: 1400, Height: 900}
	got := resolveWindowPlacement(saved, []screenWorkArea{small})
	want := restoredWindow{X: 0, Y: 0, Width: 1366, Height: 728}
	if got != want {
		t.Fatalf("工作区放不下时应缩小并夹紧：got=%+v want=%+v", got, want)
	}
}

func TestResolveWindowPlacementEnforcesMinimumSize(t *testing.T) {
	primary := screenWorkArea{X: 0, Y: 0, Width: 1920, Height: 1040}
	saved := &config.WindowPlacement{X: 100, Y: 80, Width: 500, Height: 400}
	got := resolveWindowPlacement(saved, []screenWorkArea{primary})
	want := restoredWindow{X: 100, Y: 80, Width: 720, Height: 500}
	if got != want {
		t.Fatalf("过小记录应提升到最小尺寸：got=%+v want=%+v", got, want)
	}

	tiny := screenWorkArea{X: 0, Y: 0, Width: 700, Height: 400}
	saved = &config.WindowPlacement{X: 200, Y: 100, Width: 1200, Height: 700}
	got = resolveWindowPlacement(saved, []screenWorkArea{tiny})
	want = restoredWindow{X: 0, Y: 0, Width: 720, Height: 500}
	if got != want {
		t.Fatalf("大于工作区时仍不应低于最小尺寸：got=%+v want=%+v", got, want)
	}
}

func TestResolveWindowPlacementFitsSmallScreenWithTaskbar(t *testing.T) {
	// 800×600 屏幕：任务栏在底部单行（Win11 约 48 px）或双行 / 在左右侧时的工作区都应完整容纳最小窗口。
	for _, area := range []screenWorkArea{
		{X: 0, Y: 0, Width: 800, Height: 552},
		{X: 0, Y: 0, Width: 800, Height: 520},
		{X: 0, Y: 0, Width: 720, Height: 600},
	} {
		saved := &config.WindowPlacement{X: 50, Y: 40, Width: 1000, Height: 700}
		got := resolveWindowPlacement(saved, []screenWorkArea{area})
		if got.X < area.X || got.Y < area.Y || got.X+got.Width > area.X+area.Width || got.Y+got.Height > area.Y+area.Height {
			t.Fatalf("工作区 %+v 应能完整容纳最小窗口：got=%+v", area, got)
		}
	}
}

func TestResolveWindowPlacementKeepsMaximisedFlag(t *testing.T) {
	primary := screenWorkArea{X: 0, Y: 0, Width: 1920, Height: 1040}
	saved := &config.WindowPlacement{X: 100, Y: 80, Width: 1000, Height: 700, Maximised: true}
	got := resolveWindowPlacement(saved, []screenWorkArea{primary})
	want := restoredWindow{X: 100, Y: 80, Width: 1000, Height: 700, Maximised: true}
	if got != want {
		t.Fatalf("应保留最大化标记与正常尺寸：got=%+v want=%+v", got, want)
	}
}

func TestResolveWindowPlacementNegativeMonitorAndOverlap(t *testing.T) {
	left := screenWorkArea{X: -1920, Y: 0, Width: 1920, Height: 1040}
	primary := screenWorkArea{X: 0, Y: 0, Width: 1920, Height: 1040}
	right := screenWorkArea{X: 1920, Y: 0, Width: 1920, Height: 1040}

	onLeft := &config.WindowPlacement{X: -1500, Y: 100, Width: 1000, Height: 700}
	got := resolveWindowPlacement(onLeft, []screenWorkArea{left, primary, right})
	want := restoredWindow{X: -1500, Y: 100, Width: 1000, Height: 700}
	if got != want {
		t.Fatalf("左侧副屏记录应原样恢复：got=%+v want=%+v", got, want)
	}

	straddling := &config.WindowPlacement{X: 1600, Y: 100, Width: 1000, Height: 700}
	got = resolveWindowPlacement(straddling, []screenWorkArea{primary, right})
	want = restoredWindow{X: 1920, Y: 100, Width: 1000, Height: 700}
	if got != want {
		t.Fatalf("跨屏记录应选择相交面积更大的屏幕：got=%+v want=%+v", got, want)
	}
}
