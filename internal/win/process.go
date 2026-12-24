package win

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	dotNetTicksAtUnixEpochOffset  int64 = 504911232000000000
	processCommandLineInformation       = 60
	afInet                              = 2
	tcpTableOwnerPIDListener            = 3
)

var (
	ntdll                         = windows.NewLazySystemDLL("ntdll.dll")
	iphlpapi                      = windows.NewLazySystemDLL("iphlpapi.dll")
	procNtQueryInformationProcess = ntdll.NewProc("NtQueryInformationProcess")
	procGetExtendedTcpTable       = iphlpapi.NewProc("GetExtendedTcpTable")
)

type ProcInfo struct {
	PID  uint32
	PPID uint32
	Name string
}

type ServerProc struct {
	ID                int
	StartTimeUtcTicks int64
}

func ListProcesses() ([]ProcInfo, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, err
	}
	var out []ProcInfo
	for {
		out = append(out, ProcInfo{
			PID:  entry.ProcessID,
			PPID: entry.ParentProcessID,
			Name: windows.UTF16ToString(entry.ExeFile[:]),
		})
		err := windows.Process32Next(snap, &entry)
		if err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return out, err
		}
	}
	return out, nil
}

func FullPath(pid uint32) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return "", err
	}
	if size == 0 {
		return "", errors.New("empty process path")
	}
	return windows.UTF16ToString(buf[:size]), nil
}

func ProcessStartTicks(pid uint32) (int64, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0, err
	}
	ft := int64(uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime))
	return ft + dotNetTicksAtUnixEpochOffset, nil
}

func ProcessCommandLine(pid uint32) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)

	var needed uint32
	status, _, _ := procNtQueryInformationProcess.Call(
		uintptr(h), processCommandLineInformation, 0, 0, uintptr(unsafe.Pointer(&needed)),
	)
	if needed == 0 {
		return "", fmt.Errorf("NtQueryInformationProcess failed: 0x%08X", uint32(status))
	}
	buf := make([]byte, needed)
	status, _, _ = procNtQueryInformationProcess.Call(
		uintptr(h), processCommandLineInformation,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(needed), uintptr(unsafe.Pointer(&needed)),
	)
	runtime.KeepAlive(buf)
	if int32(uint32(status)) < 0 {
		return "", fmt.Errorf("NtQueryInformationProcess failed: 0x%08X", uint32(status))
	}
	if len(buf) < 2 {
		return "", nil
	}
	length := *(*uint16)(unsafe.Pointer(&buf[0]))
	if length == 0 {
		return "", nil
	}
	ptrOffset := 8
	if unsafe.Sizeof(uintptr(0)) == 4 {
		ptrOffset = 4
	}
	if len(buf) < ptrOffset+int(unsafe.Sizeof(uintptr(0))) {
		return "", nil
	}
	strPtr := *(*unsafe.Pointer)(unsafe.Pointer(&buf[ptrOffset]))
	if strPtr == nil {
		return "", nil
	}
	// 内核返回的 UNICODE_STRING.Buffer 必须落在本次查询缓冲区范围内，避免畸形/异常结果导致越界读取。
	base := uintptr(unsafe.Pointer(&buf[0]))
	end := base + uintptr(len(buf))
	addr := uintptr(strPtr)
	if addr < base || addr >= end {
		return "", errors.New("command line buffer out of range")
	}
	charCount := int(length) / 2
	maxChars := int((end - addr) / 2)
	if charCount > maxChars {
		charCount = maxChars
	}
	if charCount <= 0 {
		return "", nil
	}
	chars := unsafe.Slice((*uint16)(strPtr), charCount)
	result := windows.UTF16ToString(chars)
	runtime.KeepAlive(buf)
	return result, nil
}

func IsProcessAlive(pid uint32) bool {
	if pid == 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	event, _ := windows.WaitForSingleObject(h, 0)
	return event == uint32(windows.WAIT_TIMEOUT)
}

func TerminatePID(pid uint32) error {
	if pid == 0 {
		return errors.New("invalid pid")
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}

func SamePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA == nil {
		a = aa
	}
	if errB == nil {
		b = bb
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func FindListeningPID(port uint16) (uint32, error) {
	var size uint32
	r1, _, _ := procGetExtendedTcpTable.Call(
		0, uintptr(unsafe.Pointer(&size)), 0, afInet, tcpTableOwnerPIDListener, 0,
	)
	if uint32(r1) != 122 && r1 != 0 {
		return 0, fmt.Errorf("GetExtendedTcpTable size query failed: %d", uint32(r1))
	}
	if size == 0 {
		return 0, errors.New("empty tcp table size")
	}
	buf := make([]byte, size)
	if len(buf) < 4 {
		return 0, errors.New("tcp table too small")
	}
	r1, _, _ = procGetExtendedTcpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, afInet, tcpTableOwnerPIDListener, 0,
	)
	runtime.KeepAlive(buf)
	if r1 != 0 {
		return 0, fmt.Errorf("GetExtendedTcpTable failed: %d", uint32(r1))
	}
	num := *(*uint32)(unsafe.Pointer(&buf[0]))
	const rowSize = 24
	offset := 4
	for i := uint32(0); i < num; i++ {
		start := offset + int(i)*rowSize
		if start+rowSize > len(buf) {
			break
		}
		localPortRaw := *(*uint32)(unsafe.Pointer(&buf[start+8]))
		owningPID := *(*uint32)(unsafe.Pointer(&buf[start+20]))
		p := uint16((localPortRaw&0xff)<<8) | uint16((localPortRaw>>8)&0xff)
		if p == port {
			return owningPID, nil
		}
	}
	return 0, errors.New("port not listening")
}

func SortServerProcsByStartDesc(procs []ServerProc) {
	sort.Slice(procs, func(i, j int) bool {
		return procs[i].StartTimeUtcTicks > procs[j].StartTimeUtcTicks
	})
}
