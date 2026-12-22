package adb

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"borrowmic/internal/console"
	"borrowmic/internal/win"
)

type ServerMarker struct {
	PID               int   `json:"pid"`
	StartTimeUtcTicks int64 `json:"startTimeUtcTicks"`
	Port              int   `json:"port"`
}

func ReadServerMarker(markerPath string) (*ServerMarker, error) {
	data, err := os.ReadFile(markerPath)
	if err != nil {
		return nil, err
	}
	var m ServerMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func TestAdbServerMdnsOff(adbPath, markerPath string, port int) bool {
	m, err := ReadServerMarker(markerPath)
	if err != nil || m.Port != port || m.PID <= 0 {
		return false
	}
	path, err := win.FullPath(uint32(m.PID))
	if err != nil || !win.SamePath(path, adbPath) {
		return false
	}
	if !strings.EqualFold(filepath.Base(path), "adb.exe") {
		return false
	}
	ticks, err := win.ProcessStartTicks(uint32(m.PID))
	if err != nil || ticks != m.StartTimeUtcTicks {
		return false
	}
	return true
}

func GetAdbServerProcesses(adbPath string, port int) []win.ServerProc {
	procs, err := win.ListProcesses()
	var result []win.ServerProc
	if err == nil {
		forkRe := regexp.MustCompile(`(?i)(^|[\s"])fork-server([\s"]|$)`)
		portRe := regexp.MustCompile(`(?i)(^|[\s"])tcp:(?:[^:\s"]+:)?` + strconv.Itoa(port) + `([\s"]|$)`)
		for _, p := range procs {
			if !strings.EqualFold(p.Name, "adb.exe") {
				continue
			}
			path, err := win.FullPath(p.PID)
			if err != nil || !win.SamePath(path, adbPath) {
				continue
			}
			cmdline, err := win.ProcessCommandLine(p.PID)
			if err != nil || cmdline == "" {
				continue
			}
			if !forkRe.MatchString(cmdline) || !portRe.MatchString(cmdline) {
				continue
			}
			ticks, err := win.ProcessStartTicks(p.PID)
			if err != nil {
				continue
			}
			result = append(result, win.ServerProc{ID: int(p.PID), StartTimeUtcTicks: ticks})
		}
	}
	if len(result) == 0 {
		if pid, err := win.FindListeningPID(uint16(port)); err == nil && pid > 0 {
			path, err := win.FullPath(pid)
			if err == nil && win.SamePath(path, adbPath) && strings.EqualFold(filepath.Base(path), "adb.exe") {
				if ticks, err := win.ProcessStartTicks(pid); err == nil {
					result = append(result, win.ServerProc{ID: int(pid), StartTimeUtcTicks: ticks})
				}
			}
		}
	}
	win.SortServerProcsByStartDesc(result)
	return result
}

func writeServerMarker(markerPath string, port int, server *win.ServerProc, con *console.Console) {
	marker := ServerMarker{PID: server.ID, StartTimeUtcTicks: server.StartTimeUtcTicks, Port: port}
	data, err := json.Marshal(marker)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(markerPath), 0o755)
	}
	if err == nil {
		err = writeFileAtomic(markerPath, data)
	}
	if err != nil && con != nil {
		con.Warn(fmt.Sprintf("ADB 服务已重启，但写入标记失败：%v", err))
	}
}

// writeFileAtomic 用同目录临时文件 + 覆盖 Move 原子替换目标文件，避免崩溃时留下半截内容。
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.%d.%s.tmp", filepath.Base(path), os.Getpid(), hex.EncodeToString(suffix[:])))
	defer os.Remove(tmp)
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return win.MoveFileReplace(tmp, path)
}

// RestartAdbServer 只重启本工具的专用端口 ADB server，成功后写入 marker 并返回新进程信息。
func RestartAdbServer(adbPath, markerPath string, port int, con *console.Console) *win.ServerProc {
	oldKeys := map[string]bool{}
	for _, s := range GetAdbServerProcesses(adbPath, port) {
		oldKeys[fmt.Sprintf("%d:%d", s.ID, s.StartTimeUtcTicks)] = true
	}
	_, _, _ = Run(adbPath, "kill-server")
	_, _, _ = Run(adbPath, "start-server")
	var server *win.ServerProc
	deadline := time.Now().Add(2500 * time.Millisecond)
	for time.Now().Before(deadline) {
		candidates := GetAdbServerProcesses(adbPath, port)
		for i := range candidates {
			key := fmt.Sprintf("%d:%d", candidates[i].ID, candidates[i].StartTimeUtcTicks)
			if !oldKeys[key] {
				s := candidates[i]
				server = &s
				break
			}
		}
		if server != nil {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if server == nil {
		if con != nil {
			if len(GetAdbServerProcesses(adbPath, port)) > 0 {
				con.Warn(fmt.Sprintf("未能重启本工具专用 ADB 服务（端口 %d，旧服务仍在运行）；运行期间可能被 mDNS 自动重连产生额外连接。", port))
			} else {
				con.Warn(fmt.Sprintf("未能确认本工具专用 ADB 服务（端口 %d）已按“禁止 mDNS 自动重连”模式启动；运行期间可能被 mDNS 自动重连产生额外连接。", port))
			}
		}
		return nil
	}
	writeServerMarker(markerPath, port, server, con)
	return server
}

// EnsureAdbServerMdnsOff 确保本工具专用 ADB server 存在且带“禁止 mDNS 自动重连”标记；
// 返回当前 server 进程信息，以及是否执行过重启。
func EnsureAdbServerMdnsOff(adbPath, markerPath string, port int, con *console.Console) (*win.ServerProc, bool) {
	if TestAdbServerMdnsOff(adbPath, markerPath, port) {
		if m, err := ReadServerMarker(markerPath); err == nil && m.PID > 0 && m.Port == port {
			return &win.ServerProc{ID: m.PID, StartTimeUtcTicks: m.StartTimeUtcTicks}, false
		}
	}
	return RestartAdbServer(adbPath, markerPath, port, con), true
}

// InitializeAdbServerMdnsOff 保留原有布尔接口：仅在本次确实重启并确认新 server 时返回 true。
func InitializeAdbServerMdnsOff(adbPath, markerPath string, port int, con *console.Console) bool {
	server, restarted := EnsureAdbServerMdnsOff(adbPath, markerPath, port, con)
	return restarted && server != nil
}
