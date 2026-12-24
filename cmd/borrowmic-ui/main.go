package main

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"

	"borrowmic/internal/adb"
	"borrowmic/internal/app"
	"borrowmic/internal/brandicon"
	"borrowmic/internal/settings"
)

//go:embed all:web
var webAssets embed.FS

func init() {
	application.RegisterEvent[settings.PairStatus]("pair:update")
}

func main() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	root := filepath.Dir(exe)
	paths := app.ResolvePaths(root)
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
	wailsApp := application.New(application.Options{
		Name:        "借麦设置",
		Description: "BorrowMic 设置",
		Icon:        brandicon.ICO,
		Services: []application.Service{
			application.NewService(&UIService{svc: svc}),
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
					w.Restore()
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
	win = wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "借麦设置",
		Width:            860,
		Height:           860,
		DisableResize:    true,
		BackgroundColour: application.NewRGB(245, 247, 251),
		URL:              "/",
	})
	winMu.Unlock()

	err = wailsApp.Run()
	// Wails v3.1 在 Windows 关闭最后一个窗口时会直接退出消息循环，不触发 OnShutdown；
	// 这里补一次幂等清理，确保关闭窗口后临时拉起的 15037 ADB server 被结束。
	svc.Shutdown()
	if err != nil {
		os.Exit(1)
	}
}
