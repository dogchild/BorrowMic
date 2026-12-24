package main

import (
	"os"
	"path/filepath"
	"strings"

	"borrowmic/internal/app"
	"borrowmic/internal/cli"
	"borrowmic/internal/console"
)

func pauseOnErrorFromRawArgs(args []string) bool {
	pause := true
	want := "pauseonerror"
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "" || !strings.HasPrefix(a, "-") {
			continue
		}
		key := strings.ToLower(strings.TrimLeft(a, "-"))
		if idx := strings.IndexAny(key, "=:"); idx >= 0 {
			val := key[idx+1:]
			key = key[:idx]
			if key == want {
				pause = !isFalseLiteral(val)
			}
			continue
		}
		if key == want {
			if i+1 < len(args) && isBoolWord(args[i+1]) {
				pause = !isFalseLiteral(args[i+1])
				i++
			} else {
				pause = true
			}
		}
	}
	return pause
}

func isBoolWord(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "false", "1", "0", "yes", "no", "on", "off":
		return true
	default:
		return false
	}
}

func isFalseLiteral(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "false", "0", "no", "off":
		return true
	default:
		return false
	}
}

func main() {
	os.Exit(run())
}

func isVersionArg(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch strings.ToLower(args[0]) {
	case "--version", "-version", "/version", "-v", "--v":
		return true
	default:
		return false
	}
}

func run() int {
	args := os.Args[1:]
	if isVersionArg(args) {
		console.EnsureConsole()
		con := console.New()
		con.Plain("BorrowMic " + app.Version + " (Go)")
		return 0
	}
	opts, err := cli.Parse(args)
	if err != nil {
		console.EnsureConsole()
		con := console.New()
		con.Bad(err.Error())
		con.Plain(cli.Usage())
		if pauseOnErrorFromRawArgs(args) {
			con.Plain("")
			con.Color("按 Enter 键关闭窗口……", console.AttrYellow)
			_, _ = con.ReadLine("")
		}
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		console.EnsureConsole()
		console.New().Bad("无法确定程序所在目录：" + err.Error())
		return 1
	}
	root := filepath.Dir(exe)
	// 无参数/仅 -Tray 走无窗口桌面模式（GUI 子系统构建下不会创建控制台）。
	if cli.IsDesktop(&opts) {
		return app.Run(&opts, root)
	}
	console.EnsureConsole()
	if opts.Help {
		console.New().Plain(cli.Usage())
		return 0
	}
	return app.Run(&opts, root)
}
