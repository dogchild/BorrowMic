package main

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"borrowmic/internal/adb"
	"borrowmic/internal/app"
	"borrowmic/internal/brandicon"
	"borrowmic/internal/config"
	"borrowmic/internal/settings"
	"borrowmic/internal/uibridge"
)

//go:embed all:web
var webAssets embed.FS

func init() {
	application.RegisterEvent[settings.PairStatus]("pair:update")
}

// checkBackendRunning 确认常驻后台的日志桥可访问；设置页依赖后台运行，后台不在时直接退出。
func checkBackendRunning(bridgePath string) error {
	client, err := uibridge.OpenClient(bridgePath, time.Second)
	if err != nil {
		return err
	}
	return client.Ping()
}

// loadSavedWindowPlacement 只读加载上次保存的窗口状态，不创建文件也不备份损坏的配置。
func loadSavedWindowPlacement(configPath string) *config.WindowPlacement {
	cfg, _ := config.LoadReadOnly(configPath, nil)
	if cfg == nil {
		return nil
	}
	return cfg.WindowPlacement
}

func main() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	root := filepath.Dir(exe)
	paths := app.ResolvePaths(root)
	if err := checkBackendRunning(paths.Bridge); err != nil {
		os.Exit(1)
	}
	adb.SetEnv(adb.ServerPort)

	svc := settings.New(settings.Options{
		Root:       root,
		AdbPath:    paths.Adb,
		ConfigPath: paths.Config,
		LockPath:   paths.Lock,
		BridgePath: paths.Bridge,
		Version:    app.Version,
	})

	assets, err := fs.Sub(webAssets, "web")
	if err != nil {
		os.Exit(1)
	}

	var (
		win   *application.WebviewWindow
		winMu sync.RWMutex
	)
	uiService := &UIService{svc: svc}
	wailsApp := application.New(application.Options{
		Name:        "借麦设置",
		Description: "BorrowMic 设置",
		Icon:        brandicon.ICO,
		Services: []application.Service{
			application.NewService(uiService),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.borrowmic.settings",
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				winMu.RLock()
				w := win
				winMu.RUnlock()
				if w != nil {
					// 只还原被最小化的窗口；不能用 Restore()，它会把已最大化的窗口降级为普通窗口。
					if w.IsMinimised() {
						w.UnMinimise()
					}
					w.Show()
					w.Focus()
				}
			},
		},
		OnShutdown: func() {
			svc.Shutdown()
		},
	})
	svc.SetEmitter(func(p settings.PairStatus) {
		wailsApp.Event.Emit("pair:update", p)
	})

	winMu.Lock()
	restore := resolveWindowPlacement(loadSavedWindowPlacement(paths.Config), initialWorkAreas(wailsApp))
	windowOptions := application.WebviewWindowOptions{
		Title:            "借麦 BorrowMic",
		Width:            restore.Width,
		Height:           restore.Height,
		MinWidth:         minWindowWidth,
		MinHeight:        minWindowHeight,
		Frameless:        true,
		EnableFileDrop:   true,
		BackgroundColour: application.NewRGB(26, 21, 50),
		Windows: application.WindowsWindow{
			Theme: application.Dark,
		},
		URL: "/",
	}
	if restore.Maximised {
		// 不能用 StartState=WindowStateMaximised：Wails v3.1 会在最大化后按初始位置再调 setPosition，
		// 把已最大化的窗口挪到 (X, Y) 导致错位。改为隐藏创建，等前端首屏数据渲染完成后由
		// attachWindowTracker 返回的 windowRevealer 先最大化再显示，避免窗口先出现、内容后填充的空白间隔。
		windowOptions.Hidden = true
	}
	if !restore.Centered {
		windowOptions.InitialPosition = application.WindowXY
		windowOptions.X = restore.X
		windowOptions.Y = restore.Y
	}
	win = wailsApp.Window.NewWithOptions(windowOptions)
	winMu.Unlock()
	uiService.dialogApp = wailsApp
	uiService.dialogWindow = win
	win.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		files := event.Context().DroppedFiles()
		details := event.Context().DropTargetDetails()
		wailsApp.Event.Emit("transfer:files-dropped", map[string]any{
			"files":   files,
			"details": details,
		})
	})

	var initialPlacement *config.WindowPlacement
	if !restore.Centered {
		initialPlacement = &config.WindowPlacement{
			X:         restore.X,
			Y:         restore.Y,
			Width:     restore.Width,
			Height:    restore.Height,
			Maximised: restore.Maximised,
		}
	}
	tracker := newWindowTracker(paths.Config, win, initialPlacement, windowPlacementSaveDelay)
	if revealer := attachWindowTracker(win, tracker, restore.Maximised); revealer != nil {
		uiService.onWindowReady = revealer.Reveal
	}

	err = wailsApp.Run()
	tracker.Flush()
	// Wails v3.1 在 Windows 关闭最后一个窗口时会直接退出消息循环，不触发 OnShutdown；
	// 这里补一次幂等清理，确保关闭窗口后临时拉起的 15037 ADB server 被结束。
	svc.Shutdown()
	if err != nil {
		os.Exit(1)
	}
}
