package main

import (
	"math"

	"borrowmic/internal/config"
)

const (
	defaultWindowWidth  = 980
	defaultWindowHeight = 720
	// 最小 720×500：800×600 屏幕即使任务栏占 40–80 px（底部单/双行或左右侧）也能完整容纳。
	minWindowWidth  = 720
	minWindowHeight = 500
)

// screenWorkArea 是一个显示器可用工作区（DIP 坐标），窗口应完整落在其中。
type screenWorkArea struct {
	X      int
	Y      int
	Width  int
	Height int
}

// restoredWindow 是根据上次保存记录和当前屏幕布局计算出的启动窗口状态。
type restoredWindow struct {
	X         int
	Y         int
	Width     int
	Height    int
	Centered  bool
	Maximised bool
}

func defaultRestoredWindow() restoredWindow {
	return restoredWindow{
		Width:    defaultWindowWidth,
		Height:   defaultWindowHeight,
		Centered: true,
	}
}

// resolveWindowPlacement 把保存的窗口记录换算为当前屏幕布局下可用的启动位置。
// 没有有效记录或没有可用屏幕信息时返回默认 980×720 居中打开。
func resolveWindowPlacement(saved *config.WindowPlacement, workAreas []screenWorkArea) restoredWindow {
	if saved == nil || saved.Width <= 0 || saved.Height <= 0 {
		return defaultRestoredWindow()
	}
	areas := validWorkAreas(workAreas)
	if len(areas) == 0 {
		return defaultRestoredWindow()
	}

	target := chooseWorkArea(saved, areas)
	maxWidth := target.Width
	if maxWidth < minWindowWidth {
		maxWidth = minWindowWidth
	}
	maxHeight := target.Height
	if maxHeight < minWindowHeight {
		maxHeight = minWindowHeight
	}
	width := clampInt(saved.Width, minWindowWidth, maxWidth)
	height := clampInt(saved.Height, minWindowHeight, maxHeight)

	var x, y int
	if width >= target.Width {
		x = target.X
	} else {
		x = clampInt(saved.X, target.X, target.X+target.Width-width)
	}
	if height >= target.Height {
		y = target.Y
	} else {
		y = clampInt(saved.Y, target.Y, target.Y+target.Height-height)
	}
	return restoredWindow{
		X:         x,
		Y:         y,
		Width:     width,
		Height:    height,
		Maximised: saved.Maximised,
	}
}

func validWorkAreas(workAreas []screenWorkArea) []screenWorkArea {
	areas := make([]screenWorkArea, 0, len(workAreas))
	for _, area := range workAreas {
		if area.Width > 0 && area.Height > 0 {
			areas = append(areas, area)
		}
	}
	return areas
}

// chooseWorkArea 优先选择与保存窗口相交面积最大的工作区；完全不与任何屏幕相交时，
// 选择到保存窗口中心距离最近的工作区（例如原显示器已断开）。
func chooseWorkArea(saved *config.WindowPlacement, areas []screenWorkArea) screenWorkArea {
	savedRect := screenWorkArea{X: saved.X, Y: saved.Y, Width: saved.Width, Height: saved.Height}
	bestIndex := -1
	var bestArea int64
	for i, area := range areas {
		overlap := intersectionArea(savedRect, area)
		if overlap > bestArea {
			bestArea = overlap
			bestIndex = i
		}
	}
	if bestIndex >= 0 {
		return areas[bestIndex]
	}

	centerX := float64(saved.X) + float64(saved.Width)/2
	centerY := float64(saved.Y) + float64(saved.Height)/2
	bestDistance := math.Inf(1)
	for i, area := range areas {
		left := float64(area.X)
		top := float64(area.Y)
		right := left + float64(area.Width)
		bottom := top + float64(area.Height)
		nearestX := math.Min(math.Max(centerX, left), right)
		nearestY := math.Min(math.Max(centerY, top), bottom)
		dx := centerX - nearestX
		dy := centerY - nearestY
		distance := dx*dx + dy*dy
		if distance < bestDistance {
			bestDistance = distance
			bestIndex = i
		}
	}
	return areas[bestIndex]
}

func intersectionArea(a, b screenWorkArea) int64 {
	left := maxInt64(int64(a.X), int64(b.X))
	right := minInt64(int64(a.X)+int64(a.Width), int64(b.X)+int64(b.Width))
	top := maxInt64(int64(a.Y), int64(b.Y))
	bottom := minInt64(int64(a.Y)+int64(a.Height), int64(b.Y)+int64(b.Height))
	if right <= left || bottom <= top {
		return 0
	}
	return (right - left) * (bottom - top)
}

func clampInt(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
