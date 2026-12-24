package win

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// childWaitDelay 在子进程已退出、但孙进程仍继承并占用输出管道时，限制主程序等待管道关闭的时间。
const childWaitDelay = time.Second

type lineWriter struct {
	lines   chan<- string
	closing <-chan struct{}
	buf     []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	data := p
	if len(w.buf) > 0 {
		w.buf = append(w.buf, p...)
		data = w.buf
	}
	start := 0
	for {
		idx := bytes.IndexByte(data[start:], '\n')
		if idx < 0 {
			break
		}
		end := start + idx
		w.emit(strings.TrimSuffix(string(data[start:end]), "\r"))
		start = end + 1
	}
	remaining := len(data) - start
	if remaining == 0 {
		if cap(w.buf) > 64*1024 {
			w.buf = nil
		} else {
			w.buf = w.buf[:0]
		}
	} else if remaining <= cap(w.buf) {
		copy(w.buf[:remaining], data[start:])
		w.buf = w.buf[:remaining]
	} else {
		w.buf = append([]byte(nil), data[start:]...)
	}
	return len(p), nil
}

func (w *lineWriter) emit(line string) {
	select {
	case w.lines <- line:
	case <-w.closing:
	}
}

func (w *lineWriter) Flush() {
	if len(w.buf) == 0 {
		return
	}
	line := strings.TrimSuffix(string(w.buf), "\r")
	w.buf = nil
	if line != "" {
		w.emit(line)
	}
}

type ChildProcess struct {
	cmd      *exec.Cmd
	pid      int
	job      windows.Handle
	jobMu    sync.Mutex
	jobErr   error
	lines    chan string
	done     chan struct{}
	closing  chan struct{}
	mu       sync.Mutex
	exited   bool
	exitCode int
	waitErr  error
	closeOne sync.Once
}

func StartChildProcess(exe, dir string, args []string) (*ChildProcess, error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	// 先以挂起状态创建，纳入独立 Job 后再恢复主线程，避免子进程在纳管前抢先派生进程或退出后漏管。
	cmd.SysProcAttr = &windows.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_SUSPENDED,
	}
	lines := make(chan string, 256)
	closing := make(chan struct{})
	stdout := &lineWriter{lines: lines, closing: closing}
	stderr := &lineWriter{lines: lines, closing: closing}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = childWaitDelay
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	child := &ChildProcess{
		cmd:     cmd,
		pid:     cmd.Process.Pid,
		lines:   lines,
		done:    make(chan struct{}),
		closing: closing,
	}
	child.job, child.jobErr = assignKillOnCloseJob(uint32(child.pid))
	if err := resumeProcessThreads(uint32(child.pid)); err != nil {
		if child.job != 0 {
			_ = windows.TerminateJobObject(child.job, 1)
			_ = windows.CloseHandle(child.job)
			child.job = 0
		} else {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
		return nil, fmt.Errorf("恢复挂起的子进程失败：%w", err)
	}

	go func() {
		err := cmd.Wait()
		stdout.Flush()
		stderr.Flush()
		close(child.lines)
		code := -1
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		child.mu.Lock()
		child.exited = true
		child.exitCode = code
		child.waitErr = err
		child.mu.Unlock()
		close(child.done)
	}()

	return child, nil
}

func assignKillOnCloseJob(pid uint32) (windows.Handle, error) {
	job, err := createKillOnCloseHandle()
	if err != nil {
		return 0, fmt.Errorf("创建 Job 失败：%w", err)
	}
	if err := assignPIDToJob(job, pid); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("把进程加入 Job 失败：%w", err)
	}
	return job, nil
}

// resumeProcessThreads 恢复 CREATE_SUSPENDED 创建的主线程。Go 的 os/exec 不暴露主线程句柄，
// 这里按 PID 枚举线程后用 OpenThread + ResumeThread 恢复。
func resumeProcessThreads(pid uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)

	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Thread32First(snap, &entry); err != nil {
		return err
	}
	resumed := 0
	var firstErr error
	for {
		if entry.OwnerProcessID == pid {
			h, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				_, rerr := windows.ResumeThread(h)
				_ = windows.CloseHandle(h)
				if rerr != nil {
					if firstErr == nil {
						firstErr = rerr
					}
				} else {
					resumed++
				}
			}
		}
		if err := windows.Thread32Next(snap, &entry); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return err
		}
	}
	if firstErr != nil {
		return firstErr
	}
	if resumed == 0 {
		return fmt.Errorf("未找到 PID %d 的线程", pid)
	}
	return nil
}

func (c *ChildProcess) PID() int              { return c.pid }
func (c *ChildProcess) Lines() <-chan string  { return c.lines }
func (c *ChildProcess) Done() <-chan struct{} { return c.done }

// JobError 返回子进程未能纳入退出清理 Job 的原因；nil 表示已成功纳管。
func (c *ChildProcess) JobError() error { return c.jobErr }

func (c *ChildProcess) HasExited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *ChildProcess) WaitForExit(timeout time.Duration) bool {
	if timeout < 0 {
		<-c.done
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-c.done:
		return true
	case <-timer.C:
		return false
	}
}

func (c *ChildProcess) ExitCode() int {
	<-c.done
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exitCode
}

func (c *ChildProcess) Kill() {
	c.jobMu.Lock()
	job := c.job
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
		c.jobMu.Unlock()
		return
	}
	c.jobMu.Unlock()
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
}

func (c *ChildProcess) Close() {
	c.closeOne.Do(func() {
		close(c.closing)
		if !c.HasExited() {
			c.Kill()
		}
		c.jobMu.Lock()
		if c.job != 0 {
			_ = windows.TerminateJobObject(c.job, 1)
			_ = windows.CloseHandle(c.job)
			c.job = 0
		}
		c.jobMu.Unlock()
		if !c.WaitForExit(3 * time.Second) {
			if c.cmd != nil && c.cmd.Process != nil {
				_ = c.cmd.Process.Kill()
			}
			c.WaitForExit(1 * time.Second)
		}
	})
}
