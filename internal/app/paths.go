package app

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"borrowmic/internal/console"
	"borrowmic/internal/win"
)

type Paths struct {
	Root       string
	ScrcpyDir  string
	Adb        string
	Scrcpy     string
	Config     string
	BinDir     string
	AudioState string
	Lock       string
	Marker     string
	Bridge     string
}

func ResolvePaths(root string) Paths {
	scrcpyDir := filepath.Join(root, "scrcpy")
	binDir := filepath.Join(root, "bin")
	return Paths{
		Root:       root,
		ScrcpyDir:  scrcpyDir,
		Adb:        filepath.Join(scrcpyDir, "adb.exe"),
		Scrcpy:     filepath.Join(scrcpyDir, "scrcpy.exe"),
		Config:     filepath.Join(root, "config.json"),
		BinDir:     binDir,
		AudioState: filepath.Join(binDir, "audio-state.json"),
		Lock:       filepath.Join(binDir, "session.lock"),
		Marker:     filepath.Join(binDir, "adb-server.json"),
		Bridge:     filepath.Join(binDir, "ui-bridge.json"),
	}
}

// stopStaleScrcpyProcesses 结束本项目 scrcpy\scrcpy.exe 的残留进程，以及本项目 adb.exe 启动但父进程已退出的 scrcpy-server shell 客户端。
// 只按可执行文件完整路径精确匹配，不会动其他目录的 scrcpy/adb；必须在已确认没有活动会话后调用。
func stopStaleScrcpyProcesses(p Paths, con *console.Console) {
	procs, err := win.ListProcesses()
	if err != nil {
		return
	}
	killedScrcpy := map[uint32]bool{}
	var killedScrcpyList []string
	for _, proc := range procs {
		if !strings.EqualFold(proc.Name, "scrcpy.exe") {
			continue
		}
		path, err := win.FullPath(proc.PID)
		if err != nil || !win.SamePath(path, p.Scrcpy) {
			continue
		}
		if err := win.TerminatePID(proc.PID); err == nil {
			killedScrcpy[proc.PID] = true
			killedScrcpyList = append(killedScrcpyList, strconv.Itoa(int(proc.PID)))
		}
	}
	if len(killedScrcpyList) > 0 {
		con.Warn(fmt.Sprintf("检测到上次异常退出残留的 scrcpy 进程（PID %s），已结束。", strings.Join(killedScrcpyList, ", ")))
		time.Sleep(300 * time.Millisecond)
	}

	var killedAdbList []string
	for _, proc := range procs {
		if !strings.EqualFold(proc.Name, "adb.exe") {
			continue
		}
		// 先按完整路径过滤，只对本项目 scrcpy\adb.exe 读取命令行。
		exe, err := win.FullPath(proc.PID)
		if err != nil || !win.SamePath(exe, p.Adb) {
			continue
		}
		cmdline, err := win.ProcessCommandLine(proc.PID)
		if err != nil || !strings.Contains(cmdline, "com.genymobile.scrcpy.Server") {
			continue
		}
		parentAlive := proc.PPID != 0 && win.IsProcessAlive(proc.PPID)
		if killedScrcpy[proc.PPID] || !parentAlive {
			if err := win.TerminatePID(proc.PID); err == nil {
				killedAdbList = append(killedAdbList, strconv.Itoa(int(proc.PID)))
			}
		}
	}
	if len(killedAdbList) > 0 {
		con.Warn(fmt.Sprintf("检测到残留的 scrcpy adb 客户端进程（PID %s），已结束。", strings.Join(killedAdbList, ", ")))
	}
}
