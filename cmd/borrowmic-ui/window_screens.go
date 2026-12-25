package main

import (
	"strconv"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
)

// initialWorkAreas 返回创建窗口前可用的屏幕工作区（DIP 坐标）。
// Wails 在 application.New 时尚未枚举屏幕（要等 Run 内 newPlatformApp 才填充 ScreenManager），
// 因此这里按 Wails Windows 端的同一套逻辑预先设置 DPI 感知并填充 ScreenManager，
// 让启动选项能直接使用恢复的位置。
func initialWorkAreas(app *application.App) []screenWorkArea {
	if len(app.Screen.GetAll()) == 0 {
		ensureProcessDPIAwareness()
		if rawScreens, err := w32.GetAllScreens(); err == nil {
			screens := make([]*application.Screen, 0, len(rawScreens))
			for _, raw := range rawScreens {
				if raw == nil {
					continue
				}
				monitor := raw.MONITORINFOEX.RcMonitor
				work := raw.MONITORINFOEX.RcWork
				x := int(monitor.Left)
				y := int(monitor.Top)
				width := int(monitor.Right - monitor.Left)
				height := int(monitor.Bottom - monitor.Top)
				workArea := application.Rect{
					X:      int(work.Left),
					Y:      int(work.Top),
					Width:  int(work.Right - work.Left),
					Height: int(work.Bottom - work.Top),
				}
				bounds := application.Rect{X: x, Y: y, Width: width, Height: height}
				screens = append(screens, &application.Screen{
					ID:               strconv.Itoa(int(raw.HMonitor)),
					Name:             raw.Name,
					ScaleFactor:      raw.ScaleFactor,
					X:                x,
					Y:                y,
					Size:             application.Size{Width: width, Height: height},
					Bounds:           bounds,
					PhysicalBounds:   bounds,
					WorkArea:         workArea,
					PhysicalWorkArea: workArea,
					IsPrimary:        raw.IsPrimary,
					Rotation:         raw.Rotation,
				})
			}
			if len(screens) > 0 {
				_ = app.Screen.LayoutScreens(screens)
			}
		}
	}
	return collectWorkAreas(app.Screen.GetAll())
}

// ensureProcessDPIAwareness 与 Wails 启动时的设置保持一致，避免在 Wails 初始化平台前
// 枚举屏幕时被系统按 DPI 不感知虚拟化坐标；已设置过（如清单声明）时不重复调用。
func ensureProcessDPIAwareness() {
	if w32.HasGetThreadDpiAwarenessContextFunc() && w32.HasAreDpiAwarenessContextsEqualFunc() {
		ctx := w32.GetThreadDpiAwarenessContext()
		if !w32.AreDpiAwarenessContextsEqual(ctx, w32.DPI_AWARENESS_CONTEXT_UNAWARE) {
			return
		}
	} else if w32.HasGetProcessDpiAwarenessFunc() {
		if awareness, err := w32.GetProcessDpiAwareness(); err == nil && awareness != w32.PROCESS_DPI_UNAWARE {
			return
		}
	}
	if w32.HasSetProcessDpiAwarenessContextFunc() {
		_ = w32.SetProcessDpiAwarenessContext(w32.DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2)
		return
	}
	if w32.HasSetProcessDpiAwarenessFunc() {
		_ = w32.SetProcessDpiAwareness(w32.PROCESS_PER_MONITOR_DPI_AWARE)
		return
	}
	if w32.HasSetProcessDPIAwareFunc() {
		_ = w32.SetProcessDPIAware()
	}
}
