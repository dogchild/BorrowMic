package win

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32   = windows.NewLazySystemDLL("ole32.dll")
	combase = windows.NewLazySystemDLL("combase.dll")

	procCoInitializeEx         = ole32.NewProc("CoInitializeEx")
	procCoCreateInstance       = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree          = ole32.NewProc("CoTaskMemFree")
	procRoInitialize           = combase.NewProc("RoInitialize")
	procWindowsCreateString    = combase.NewProc("WindowsCreateString")
	procWindowsDeleteString    = combase.NewProc("WindowsDeleteString")
	procWindowsGetStringBuf    = combase.NewProc("WindowsGetStringRawBuffer")
	procRoGetActivationFactory = combase.NewProc("RoGetActivationFactory")
)

const (
	COINIT_MULTITHREADED        = 0x0
	CLSCTX_INPROC_SERVER        = 0x1
	RPC_E_CHANGED_MODE   uint32 = 0x80010106
	S_OK                 uint32 = 0
	S_FALSE              uint32 = 1
)

func HRESULT(r uintptr) int32 {
	return int32(uint32(r))
}

func FormatHR(hr int32) string {
	return fmt.Sprintf("0x%08X", uint32(hr))
}

func CoInitializeEx() error {
	r, _, _ := procCoInitializeEx.Call(0, COINIT_MULTITHREADED)
	hr := uint32(r)
	if hr == S_OK || hr == S_FALSE || hr == RPC_E_CHANGED_MODE {
		return nil
	}
	return fmt.Errorf("CoInitializeEx failed: 0x%08X", hr)
}

func RoInitialize() error {
	// RO_INIT_MULTITHREADED = 1
	r, _, _ := procRoInitialize.Call(1)
	hr := uint32(r)
	if hr == S_OK || hr == S_FALSE || hr == RPC_E_CHANGED_MODE {
		return nil
	}
	return fmt.Errorf("RoInitialize failed: 0x%08X", hr)
}

func CoCreateInstance(clsid, iid windows.GUID) (unsafe.Pointer, error) {
	var obj unsafe.Pointer
	r, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsid)), 0, CLSCTX_INPROC_SERVER,
		uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&obj)),
	)
	runtime.KeepAlive(&clsid)
	runtime.KeepAlive(&iid)
	if hr := HRESULT(r); hr < 0 {
		return nil, fmt.Errorf("CoCreateInstance failed: %s", FormatHR(hr))
	}
	if obj == nil {
		return nil, errors.New("CoCreateInstance returned nil")
	}
	return obj, nil
}

func CoTaskMemFree(ptr unsafe.Pointer) {
	if ptr != nil {
		procCoTaskMemFree.Call(uintptr(ptr))
	}
}

func ComCall(obj unsafe.Pointer, index int, args ...uintptr) uintptr {
	if obj == nil {
		return 0x80004003 // E_POINTER
	}
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, uintptr(index)*unsafe.Sizeof(uintptr(0))))
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(obj))
	all = append(all, args...)
	r1, _, _ := syscall.SyscallN(fn, all...)
	runtime.KeepAlive(obj)
	return r1
}

func ComRelease(obj unsafe.Pointer) {
	if obj != nil {
		ComCall(obj, 2)
	}
}

type HString uintptr

func NewHString(s string) (HString, error) {
	u := utf16.Encode([]rune(s))
	var h uintptr
	var ptr uintptr
	if len(u) > 0 {
		ptr = uintptr(unsafe.Pointer(&u[0]))
	}
	r, _, _ := procWindowsCreateString.Call(ptr, uintptr(len(u)), uintptr(unsafe.Pointer(&h)))
	runtime.KeepAlive(u)
	if hr := HRESULT(r); hr < 0 {
		return 0, fmt.Errorf("WindowsCreateString failed: %s", FormatHR(hr))
	}
	return HString(h), nil
}

func (h HString) Delete() {
	if h != 0 {
		procWindowsDeleteString.Call(uintptr(h))
	}
}

func (h HString) String() string {
	if h == 0 {
		return ""
	}
	var length uint32
	raw, _, _ := procWindowsGetStringBuf.Call(uintptr(h), uintptr(unsafe.Pointer(&length)))
	buf := *(*unsafe.Pointer)(unsafe.Pointer(&raw))
	if buf == nil || length == 0 {
		return ""
	}
	chars := unsafe.Slice((*uint16)(buf), int(length))
	return string(utf16.Decode(chars))
}

func RoGetActivationFactory(classID HString, iid windows.GUID) (unsafe.Pointer, error) {
	var factory unsafe.Pointer
	r, _, _ := procRoGetActivationFactory.Call(
		uintptr(classID), uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&factory)),
	)
	runtime.KeepAlive(&iid)
	if hr := HRESULT(r); hr < 0 {
		return nil, fmt.Errorf("RoGetActivationFactory(AudioPolicyConfig) failed: %s", FormatHR(hr))
	}
	if factory == nil {
		return nil, errors.New("RoGetActivationFactory returned nil")
	}
	return factory, nil
}

func UTF16Ptr(s string) (*uint16, error) {
	return windows.UTF16PtrFromString(s)
}

func UTF16PtrToString(ptr unsafe.Pointer) string {
	if ptr == nil {
		return ""
	}
	return windows.UTF16PtrToString((*uint16)(ptr))
}

func MoveFileNoReplace(from, to string) error {
	f, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(f, t, 0)
}

func MoveFileReplace(from, to string) error {
	f, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(f, t, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
