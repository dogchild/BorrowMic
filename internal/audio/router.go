package audio

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"borrowmic/internal/win"
)

const (
	MmdevapiToken          = `\\?\SWD#MMDEVAPI#`
	RenderInterfaceSuffix  = "#{e6327cad-dcec-4949-ae8a-991e976a79d2}"
	CaptureInterfaceSuffix = "#{2eef81be-33fa-4800-9670-1cd474972c3f}"
)

var (
	clsidMMDeviceEnumerator = mustGUID("{BCDE0395-E52F-467C-8E3D-C4579291692E}")
	iidIMMDeviceEnumerator  = mustGUID("{A95664D2-9614-4F35-A746-DE8DB63617E6}")
	clsidPolicyConfigClient = mustGUID("{870AF99C-171D-4F9E-AF0D-E63DF40C2BC9}")
	iidIPolicyConfig        = mustGUID("{F8679F50-850A-41CF-9C72-430F290290C8}")
	iidAudioPolicyWin10     = mustGUID("{2A59116D-6C4F-45E0-A74F-707E3FEF9258}")
	iidAudioPolicyWin11     = mustGUID("{AB3D4648-E242-459F-B02F-541C70306324}")

	comOnce   sync.Once
	comWorker chan func()
)

func mustGUID(s string) windows.GUID {
	g, err := windows.GUIDFromString(s)
	if err != nil {
		panic(err)
	}
	return g
}

func startCOMWorker() {
	comWorker = make(chan func())
	ready := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		_ = win.CoInitializeEx()
		_ = win.RoInitialize()
		close(ready)
		for fn := range comWorker {
			fn()
		}
	}()
	<-ready
}

func onCOM(fn func()) {
	comOnce.Do(startCOMWorker)
	done := make(chan struct{})
	comWorker <- func() {
		defer close(done)
		defer func() { _ = recover() }()
		fn()
	}
	<-done
}

func PackEndpointID(endpointID string, flow int) string {
	suffix := RenderInterfaceSuffix
	if flow != 0 {
		suffix = CaptureInterfaceSuffix
	}
	return MmdevapiToken + endpointID + suffix
}

func UnpackEndpointID(packed string, flow int) string {
	if packed == "" {
		return packed
	}
	suffix := RenderInterfaceSuffix
	if flow != 0 {
		suffix = CaptureInterfaceSuffix
	}
	s := packed
	if strings.HasPrefix(strings.ToLower(s), strings.ToLower(MmdevapiToken)) {
		s = s[len(MmdevapiToken):]
	}
	if strings.HasSuffix(strings.ToLower(s), strings.ToLower(suffix)) {
		s = s[:len(s)-len(suffix)]
	}
	return s
}

func GetDefaultRenderID(role int) (string, error) {
	return getDefaultID(0, role)
}

func GetDefaultCaptureID(role int) (string, error) {
	return getDefaultID(1, role)
}

func SetDefaultRenderID(deviceID string, role int) int32 {
	return setDefaultID(deviceID, role)
}

func SetDefaultCaptureID(deviceID string, role int) int32 {
	return setDefaultID(deviceID, role)
}

func getDefaultID(dataFlow, role int) (string, error) {
	var result string
	var resultErr error
	onCOM(func() {
		obj, err := win.CoCreateInstance(clsidMMDeviceEnumerator, iidIMMDeviceEnumerator)
		if err != nil {
			resultErr = err
			return
		}
		defer win.ComRelease(obj)
		var device unsafe.Pointer
		r := win.ComCall(obj, 4, uintptr(dataFlow), uintptr(role), uintptr(unsafe.Pointer(&device)))
		runtime.KeepAlive(&device)
		if hr := win.HRESULT(r); hr < 0 {
			resultErr = fmt.Errorf("GetDefaultAudioEndpoint failed: %s", win.FormatHR(hr))
			return
		}
		if device == nil {
			resultErr = errors.New("GetDefaultAudioEndpoint returned nil")
			return
		}
		defer win.ComRelease(device)
		var pwstr unsafe.Pointer
		r = win.ComCall(device, 5, uintptr(unsafe.Pointer(&pwstr)))
		runtime.KeepAlive(&pwstr)
		if hr := win.HRESULT(r); hr < 0 {
			resultErr = fmt.Errorf("IMMDevice.GetId failed: %s", win.FormatHR(hr))
			return
		}
		if pwstr != nil {
			result = win.UTF16PtrToString(pwstr)
			win.CoTaskMemFree(pwstr)
		}
	})
	return result, resultErr
}

func setDefaultID(deviceID string, role int) int32 {
	var result int32
	onCOM(func() {
		obj, err := win.CoCreateInstance(clsidPolicyConfigClient, iidIPolicyConfig)
		if err != nil {
			result = int32(-2147467259) // E_FAIL
			return
		}
		defer win.ComRelease(obj)
		ptr, err := windows.UTF16PtrFromString(deviceID)
		if err != nil {
			result = int32(-2147467259)
			return
		}
		r := win.ComCall(obj, 13, uintptr(unsafe.Pointer(ptr)), uintptr(role))
		runtime.KeepAlive(ptr)
		result = win.HRESULT(r)
	})
	return result
}

func getAppPolicyFactory() (unsafe.Pointer, error) {
	build := windows.RtlGetVersion().BuildNumber
	iid := iidAudioPolicyWin10
	if build >= 21390 {
		iid = iidAudioPolicyWin11
	}
	hClass, err := win.NewHString("Windows.Media.Internal.AudioPolicyConfig")
	if err != nil {
		return nil, err
	}
	defer hClass.Delete()
	return win.RoGetActivationFactory(hClass, iid)
}

// SetAppEndpoint 把进程的音频会话单独路由到 endpointID；endpointID 为空时清除该应用路由。
// flow: 0=输出/Render，1=输入/Capture；role: 0=Console，1=Multimedia，2=Communications。
func SetAppEndpoint(processID, flow, role int, endpointID string) int32 {
	var result int32
	onCOM(func() {
		factory, err := getAppPolicyFactory()
		if err != nil {
			result = int32(-2147467259)
			return
		}
		defer win.ComRelease(factory)
		var hs win.HString
		if endpointID != "" {
			hs, err = win.NewHString(PackEndpointID(endpointID, flow))
			if err != nil {
				result = int32(-2147467259)
				return
			}
			defer hs.Delete()
		}
		r := win.ComCall(factory, 25, uintptr(uint32(processID)), uintptr(flow), uintptr(role), uintptr(hs))
		result = win.HRESULT(r)
	})
	return result
}

func GetAppEndpoint(processID, flow, role int) string {
	var result string
	onCOM(func() {
		factory, err := getAppPolicyFactory()
		if err != nil {
			return
		}
		defer win.ComRelease(factory)
		var hs uintptr
		r := win.ComCall(factory, 26, uintptr(uint32(processID)), uintptr(flow), uintptr(role), uintptr(unsafe.Pointer(&hs)))
		runtime.KeepAlive(&hs)
		if hr := win.HRESULT(r); hr < 0 || hs == 0 {
			return
		}
		h := win.HString(hs)
		packed := h.String()
		h.Delete()
		result = UnpackEndpointID(packed, flow)
	})
	return result
}
