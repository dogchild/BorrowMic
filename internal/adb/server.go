package adb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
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

var (
	reAdbForkServer = regexp.MustCompile(`(?i)(^|[\s"])fork-server([\s"]|$)`)
	adbPortRegexps  sync.Map // map[int]*regexp.Regexp
)

func adbPortRegexp(port int) *regexp.Regexp {
	if v, ok := adbPortRegexps.Load(port); ok {
		return v.(*regexp.Regexp)
	}
	re := regexp.MustCompile(`(?i)(^|[\s"])tcp:(?:[^:\s"]+:)?` + strconv.Itoa(port) + `([\s"]|$)`)
	actual, _ := adbPortRegexps.LoadOrStore(port, re)
	return actual.(*regexp.Regexp)
}

func GetAdbServerProcesses(adbPath string, port int) []win.ServerProc {
	var result []win.ServerProc
	// 快速路径：专用端口通常只有一个监听中的 adb.exe，先按监听端口定位 PID 并校验路径/启动时间，
	// 避免每次状态查询或清理检查都枚举全部进程。查不到时再回退全量扫描。
	if pid, err := win.FindListeningPID(uint16(port)); err == nil && pid > 0 {
		if path, err := win.FullPath(pid); err == nil && win.SamePath(path, adbPath) && strings.EqualFold(filepath.Base(path), "adb.exe") {
			if ticks, err := win.ProcessStartTicks(pid); err == nil {
				return []win.ServerProc{{ID: int(pid), StartTimeUtcTicks: ticks}}
			}
		}
	}
	procs, err := win.ListProcesses()
	if err == nil {
		portRe := adbPortRegexp(port)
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
			if !reAdbForkServer.MatchString(cmdline) || !portRe.MatchString(cmdline) {
				continue
			}
			ticks, err := win.ProcessStartTicks(p.PID)
			if err != nil {
				continue
			}
			result = append(result, win.ServerProc{ID: int(p.PID), StartTimeUtcTicks: ticks})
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

const (
	restartAdbServerDefaultTimeout = 8 * time.Second
	restartAdbServerWaitTimeout    = 2500 * time.Millisecond
)

// RestartAdbServer 只重启本工具的专用端口 ADB server，成功后写入 marker 并返回新进程信息。
// 保留无 ctx 接口给启动、纳管重试等既有调用方；内部同样有超时，避免卡死。
func RestartAdbServer(adbPath, markerPath string, port int, con *console.Console) *win.ServerProc {
	ctx, cancel := context.WithTimeout(context.Background(), restartAdbServerDefaultTimeout)
	defer cancel()
	return RestartAdbServerContext(ctx, adbPath, markerPath, port, con)
}

// RestartAdbServerContext 在 ctx 限制内重启本工具的专用端口 ADB server。
// kill-server、start-server 与等待新进程都受同一个 ctx 约束；成功后原子写入 marker。
func RestartAdbServerContext(ctx context.Context, adbPath, markerPath string, port int, con *console.Console) *win.ServerProc {
	if ctx == nil {
		ctx = context.Background()
	}
	oldKeys := map[string]bool{}
	for _, s := range GetAdbServerProcesses(adbPath, port) {
		oldKeys[fmt.Sprintf("%d:%d", s.ID, s.StartTimeUtcTicks)] = true
	}
	findNew := func() *win.ServerProc {
		candidates := GetAdbServerProcesses(adbPath, port)
		for i := range candidates {
			key := fmt.Sprintf("%d:%d", candidates[i].ID, candidates[i].StartTimeUtcTicks)
			if !oldKeys[key] {
				s := candidates[i]
				return &s
			}
		}
		return nil
	}
	_, _, _ = RunContext(ctx, adbPath, "kill-server")
	if ctx.Err() != nil && findNew() == nil {
		if con != nil {
			con.Warn(fmt.Sprintf("重启专用 ADB 服务超时或被取消（端口 %d，kill-server 阶段）。", port))
		}
		return nil
	}
	_, _, _ = RunContext(ctx, adbPath, "start-server")
	// start-server 可能已经拉起新 server 而客户端恰好在返回前被超时取消；先查一次，避免留下未登记的进程。
	server := findNew()
	if server == nil && ctx.Err() != nil {
		if con != nil {
			con.Warn(fmt.Sprintf("重启专用 ADB 服务超时或被取消（端口 %d，start-server 阶段）。", port))
		}
		return nil
	}
	deadline := time.Now().Add(restartAdbServerWaitTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
waitLoop:
	for server == nil && time.Now().Before(deadline) && ctx.Err() == nil {
		server = findNew()
		if server != nil {
			break
		}
		timer := time.NewTimer(150 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			break waitLoop
		case <-timer.C:
		}
	}
	if server == nil {
		// 超时边界上再做最后一次同步查找，确保已启动的 server 尽量被登记进 marker 和退出清理。
		server = findNew()
	}
	if server == nil {
		if ctx.Err() != nil {
			if con != nil {
				con.Warn(fmt.Sprintf("重启专用 ADB 服务超时或被取消（端口 %d）。", port))
			}
			return nil
		}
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
