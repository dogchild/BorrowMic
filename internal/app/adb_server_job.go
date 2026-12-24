package app

import (
	"context"
	"fmt"
	"sync"
	"time"

	"borrowmic/internal/adb"
	"borrowmic/internal/console"
	"borrowmic/internal/win"
)

// adbServerJob 管理本工具专用 ADB server 的退出清理 Job。
// 它必须是独立于 scrcpy 的 Job：scrcpy 正常退出或重连时不能把 ADB server 一起结束。
type adbServerJob struct {
	mu         sync.Mutex
	job        *win.KillOnCloseJob
	pid        int
	startTicks int64
	inJob      bool
}

func newAdbServerJob() (*adbServerJob, error) {
	job, err := win.NewKillOnCloseJob()
	if err != nil {
		return nil, err
	}
	return &adbServerJob{job: job}, nil
}

func (s *adbServerJob) matchesLocked(pid int, ticks int64) bool {
	return s != nil && s.pid > 0 && s.pid == pid && s.startTicks == ticks
}

// protected 表示当前 server 已成功纳入退出清理 Job（强关时也能由内核结束）。
func (s *adbServerJob) protected() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.job != nil && s.inJob
}

func (s *adbServerJob) trackLocked(proc *win.ServerProc, inJob bool) {
	if s == nil || proc == nil {
		return
	}
	s.pid = proc.ID
	s.startTicks = proc.StartTimeUtcTicks
	s.inJob = inJob
}

func (s *adbServerJob) track(proc *win.ServerProc, inJob bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trackLocked(proc, inJob)
}

func (s *adbServerJob) assignWithRetryLocked(paths Paths, proc *win.ServerProc, con *console.Console) *win.ServerProc {
	if proc == nil {
		return nil
	}
	if s.job == nil {
		// 创建 Job 失败时仍记录 PID，正常退出时显式结束 server；强关无法自动清理。
		s.trackLocked(proc, false)
		return proc
	}
	if err := s.job.Assign(uint32(proc.ID)); err == nil {
		s.trackLocked(proc, true)
		return proc
	} else {
		con.Warn(fmt.Sprintf("未能将专用 ADB 服务（PID %d）纳入退出清理 Job（%v），正在重启 ADB 服务后重试……", proc.ID, err))
	}
	proc = adb.RestartAdbServer(paths.Adb, paths.Marker, adb.ServerPort, con)
	if proc == nil {
		return nil
	}
	if err := s.job.Assign(uint32(proc.ID)); err != nil {
		con.Warn(fmt.Sprintf("重启后的专用 ADB 服务（PID %d）仍无法纳入退出清理 Job（%v）；正常退出时会显式结束它，但强关时可能残留该 ADB 服务。", proc.ID, err))
		s.trackLocked(proc, false)
		return proc
	}
	s.trackLocked(proc, true)
	return proc
}

// start 初始化专用 ADB server 并将其纳入退出清理 Job。返回（server 是否可用于继续运行, 是否执行过重启）。
func (s *adbServerJob) start(paths Paths, con *console.Console) (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	proc, restarted := adb.EnsureAdbServerMdnsOff(paths.Adb, paths.Marker, adb.ServerPort, con)
	if proc == nil {
		return false, restarted
	}
	assigned := s.assignWithRetryLocked(paths, proc, con)
	if assigned == nil {
		return false, restarted
	}
	if assigned.ID != proc.ID || assigned.StartTimeUtcTicks != proc.StartTimeUtcTicks {
		restarted = true
	}
	return true, restarted
}

// restart 在 ctx 限定的时间内重启专用 ADB server，并把新进程重新纳入当前退出清理 Job。
// 重启失败（未发现新 server）返回 false；纳管 Job 失败时仍记录新 PID 并告警，由正常退出显式结束兜底。
// 这里不调用 assignWithRetryLocked，避免一次重连周期内因纳管失败再次发起无界重启。
func (s *adbServerJob) restart(ctx context.Context, paths Paths, con *console.Console) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	proc := adb.RestartAdbServerContext(ctx, paths.Adb, paths.Marker, adb.ServerPort, con)
	if proc == nil {
		return false
	}
	if s.job != nil {
		if err := s.job.Assign(uint32(proc.ID)); err == nil {
			s.trackLocked(proc, true)
			return true
		} else if con != nil {
			con.Warn(fmt.Sprintf("重启后的专用 ADB 服务（PID %d）无法纳入退出清理 Job（%v）；正常退出时会显式结束它，但强关时可能残留该 ADB 服务。", proc.ID, err))
		}
	}
	s.trackLocked(proc, false)
	return true
}

// verify 在每次启动/重启 scrcpy 前确认当前专用 ADB server 仍是已跟踪的那一个；
// 若运行期间 server 意外消失或被替换，则重新初始化并跟踪。
func (s *adbServerJob) verify(paths Paths, con *console.Console) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if adb.TestAdbServerMdnsOff(paths.Adb, paths.Marker, adb.ServerPort) {
		if m, err := adb.ReadServerMarker(paths.Marker); err == nil && s.matchesLocked(m.PID, m.StartTimeUtcTicks) {
			return
		}
	}
	con.Warn("检测到专用 ADB 服务已变化，正在重新初始化并纳入退出清理 Job……")
	proc, _ := adb.EnsureAdbServerMdnsOff(paths.Adb, paths.Marker, adb.ServerPort, con)
	if proc == nil {
		return
	}
	_ = s.assignWithRetryLocked(paths, proc, con)
}

func waitProcessExit(pid uint32, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !win.IsProcessAlive(pid) {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return !win.IsProcessAlive(pid)
}

// close 关闭 Job 句柄并结束 15037 专用 ADB server，等待其退出后再返回。
// 若 server 未能成功纳入 Job（或 Job 创建失败），则显式 TerminatePID 作为正常退出的兜底。
func (s *adbServerJob) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pid := s.pid
	inJob := s.inJob && s.job != nil
	if s.job != nil {
		s.job.Close()
	}
	if pid > 0 {
		if inJob {
			waitProcessExit(uint32(pid), 2*time.Second)
		}
		if win.IsProcessAlive(uint32(pid)) {
			_ = win.TerminatePID(uint32(pid))
			waitProcessExit(uint32(pid), time.Second)
		}
	}
	s.pid = 0
	s.startTicks = 0
	s.inJob = false
}
