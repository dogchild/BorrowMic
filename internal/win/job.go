package win

import (
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// KillOnCloseJob 是一个带 JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE 的 Job Object。
// 关闭最后一个句柄（包括主进程被强杀时由系统关闭句柄）会终止 Job 内所有进程。
type KillOnCloseJob struct {
	mu     sync.Mutex
	handle windows.Handle
}

func createKillOnCloseHandle() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil || job == 0 {
		if err == nil {
			err = fmt.Errorf("CreateJobObject returned zero handle")
		}
		return 0, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	ok, err := windows.SetInformationJobObject(
		job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)),
	)
	if err != nil || ok == 0 {
		_ = windows.CloseHandle(job)
		if err == nil {
			err = fmt.Errorf("SetInformationJobObject failed")
		}
		return 0, err
	}
	return job, nil
}

func assignPIDToJob(job windows.Handle, pid uint32) error {
	h, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION,
		false, pid,
	)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.AssignProcessToJobObject(job, h)
}

func NewKillOnCloseJob() (*KillOnCloseJob, error) {
	h, err := createKillOnCloseHandle()
	if err != nil {
		return nil, err
	}
	return &KillOnCloseJob{handle: h}, nil
}

// Assign 把一个已存在的进程加入 Job。
func (j *KillOnCloseJob) Assign(pid uint32) error {
	if j == nil {
		return fmt.Errorf("nil job")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return fmt.Errorf("job is closed")
	}
	return assignPIDToJob(j.handle, pid)
}

// Close 关闭 Job 句柄；若 Job 中仍有进程，系统会立即终止它们。
func (j *KillOnCloseJob) Close() {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle != 0 {
		_ = windows.CloseHandle(j.handle)
		j.handle = 0
	}
}
