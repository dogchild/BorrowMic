// Package tray 实现纯 Go 的 Windows 系统托盘（隐藏窗口 + Shell_NotifyIcon），不依赖 Wails/WebView2。
package tray

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"borrowmic/internal/brandicon"
	"borrowmic/internal/win"
)

// MutexName 是托盘进程的单实例命名互斥量（当前登录会话内唯一）。
const MutexName = `Local\BorrowMicTray`

const (
	wmNull           = 0x0000
	wmClose          = 0x0010
	wmDestroy        = 0x0002
	wmCommand        = 0x0111
	wmApp            = 0x8000
	wmTrayCallback   = wmApp + 1
	wmLButtonDblClk  = 0x0203
	wmRButtonUp      = 0x0205
	wmContextMenu    = 0x007B
	niFMessage       = 0x00000001
	niFIcon          = 0x00000002
	niFTip           = 0x00000004
	niMAdd           = 0x00000000
	niMDelete        = 0x00000002
	mfString         = 0x00000000
	mfSeparator      = 0x00000800
	tpmRightButton   = 0x0002
	tpmBottomAlign   = 0x0020
	tpmReturnCmd     = 0x0100
	cmdOpen          = 1
	cmdExit          = 2
	mbOK             = 0x00000000
	mbIconError      = 0x00000010
	mbSetForeground  = 0x00010000
	synchronize      = 0x00100000
	iconResourceVer  = 0x00030000
	lrDefaultColor   = 0x00000000
	waitObject0      = 0x00000000
	windowStyleBasic = 0x00000000
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procLoadCursorW              = user32.NewProc("LoadCursorW")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	procAppendMenuW              = user32.NewProc("AppendMenuW")
	procTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	procDestroyMenu              = user32.NewProc("DestroyMenu")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procRegisterWindowMessageW   = user32.NewProc("RegisterWindowMessageW")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = user32.NewProc("DestroyIcon")
	procMessageBoxW              = user32.NewProc("MessageBoxW")
	procShellNotifyIconW         = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW         = kernel32.NewProc("GetModuleHandleW")
	procCreateMutexW             = kernel32.NewProc("CreateMutexW")
	procOpenMutexW               = kernel32.NewProc("OpenMutexW")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")

	current *trayApp
)

type wndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type point struct {
	x, y int32
}

type winMsg struct {
	hwnd     windows.HWND
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	pt       point
	lPrivate uint32
}

type notifyIconData struct {
	cbSize           uint32
	hWnd             windows.HWND
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            windows.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     windows.Handle
}

type trayApp struct {
	hwnd           windows.HWND
	uiExe          string
	hIcon          windows.Handle
	taskbarCreated uint32
}

// MutexExists 报告是否已有常驻实例持有单实例互斥量。
func MutexExists() bool {
	name, err := windows.UTF16PtrFromString(MutexName)
	if err != nil {
		return false
	}
	h, _, _ := procOpenMutexW.Call(synchronize, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return false
	}
	_ = windows.CloseHandle(windows.Handle(h))
	return true
}

// Instance 持有常驻实例的命名互斥量；程序退出时调用 Close 释放。
type Instance struct {
	handle windows.Handle
}

// AcquireInstance 尝试抢占单实例互斥量；already=true 表示已有常驻实例在运行。
func AcquireInstance() (inst *Instance, already bool, err error) {
	name, err := windows.UTF16PtrFromString(MutexName)
	if err != nil {
		return nil, false, err
	}
	r, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if r == 0 {
		return nil, false, fmt.Errorf("创建托盘互斥量失败：%v", callErr)
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == windows.ERROR_ALREADY_EXISTS {
		return &Instance{handle: windows.Handle(r)}, true, nil
	}
	return &Instance{handle: windows.Handle(r)}, false, nil
}

func (i *Instance) Close() {
	if i != nil && i.handle != 0 {
		_ = windows.CloseHandle(i.handle)
		i.handle = 0
	}
}

// Run 启动托盘消息循环并阻塞，直到用户从托盘菜单选择“退出”。
// 退出时先优雅关闭设置窗口，再调用 onExit 执行后台清理（可传 nil）。
func Run(uiExePath string, onExit func()) error {
	// 隐藏窗口及其消息队列与创建它的 OS 线程绑定；必须锁住当前线程，
	// 否则 goroutine 在系统调用返回后迁移到其他 OS 线程，窗口会永久收不到托盘消息。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	className, err := windows.UTF16PtrFromString("BorrowMicTrayHiddenWindow")
	if err != nil {
		return err
	}
	windowTitle, err := windows.UTF16PtrFromString("BorrowMic Tray")
	if err != nil {
		return err
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	cursor, _, _ := procLoadCursorW.Call(0, 32512) // IDC_ARROW

	wc := wndClassEx{
		cbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     windows.Handle(hInstance),
		hCursor:       windows.Handle(cursor),
		lpszClassName: className,
	}
	if atom, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		return errors.New("注册托盘窗口类失败")
	}
	hwnd, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(windowTitle)),
		windowStyleBasic,
		0, 0, 0, 0,
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("创建托盘窗口失败：%v", createErr)
	}

	app := &trayApp{hwnd: windows.HWND(hwnd), uiExe: uiExePath}
	if msgName, e := windows.UTF16PtrFromString("TaskbarCreated"); e == nil {
		if m, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(msgName))); m != 0 {
			app.taskbarCreated = uint32(m)
		}
	}
	current = app
	app.addIcon()
	defer func() {
		app.removeIcon()
		current = nil
	}()

	var msg winMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
	app.stopUI()
	if onExit != nil {
		onExit()
	}
	return nil
}

func wndProc(hwnd, umsg, wParam, lParam uintptr) uintptr {
	app := current
	if app != nil && app.hwnd == windows.HWND(hwnd) {
		switch uint32(umsg) {
		case wmTrayCallback:
			event := uint32(lParam) & 0xFFFF
			switch event {
			case wmLButtonDblClk:
				app.openUI()
			case wmRButtonUp, wmContextMenu:
				app.showMenu()
			}
			return 0
		case wmCommand:
			switch uint32(wParam) & 0xFFFF {
			case cmdOpen:
				app.openUI()
			case cmdExit:
				procDestroyWindow.Call(hwnd)
			}
			return 0
		case wmClose:
			procDestroyWindow.Call(hwnd)
			return 0
		case wmDestroy:
			app.removeIcon()
			procPostQuitMessage.Call(0)
			return 0
		default:
			if app.taskbarCreated != 0 && uint32(umsg) == app.taskbarCreated {
				app.addIcon()
				return 0
			}
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, umsg, wParam, lParam)
	return r
}

func (a *trayApp) addIcon() {
	if a.hIcon == 0 {
		if h, err := createIconFromPNG(brandicon.TrayPNG); err == nil {
			a.hIcon = h
		}
	}
	var nid notifyIconData
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = a.hwnd
	nid.uID = 1
	nid.uFlags = niFMessage | niFIcon | niFTip
	nid.uCallbackMessage = wmTrayCallback
	nid.hIcon = a.hIcon
	copyUTF16(nid.szTip[:], "借麦 - 双击打开设置")
	procShellNotifyIconW.Call(niMAdd, uintptr(unsafe.Pointer(&nid)))
}

func (a *trayApp) removeIcon() {
	var nid notifyIconData
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = a.hwnd
	nid.uID = 1
	procShellNotifyIconW.Call(niMDelete, uintptr(unsafe.Pointer(&nid)))
	if a.hIcon != 0 {
		procDestroyIcon.Call(uintptr(a.hIcon))
		a.hIcon = 0
	}
}

func (a *trayApp) showMenu() {
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)
	openText, _ := windows.UTF16PtrFromString("打开设置")
	exitText, _ := windows.UTF16PtrFromString("退出")
	procAppendMenuW.Call(menu, mfString, cmdOpen, uintptr(unsafe.Pointer(openText)))
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	procAppendMenuW.Call(menu, mfString, cmdExit, uintptr(unsafe.Pointer(exitText)))
	procSetForegroundWindow.Call(uintptr(a.hwnd))
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightButton|tpmBottomAlign|tpmReturnCmd, uintptr(pt.x), uintptr(pt.y), 0, uintptr(a.hwnd), 0)
	procPostMessageW.Call(uintptr(a.hwnd), wmNull, 0, 0)
	switch cmd {
	case cmdOpen:
		a.openUI()
	case cmdExit:
		procDestroyWindow.Call(uintptr(a.hwnd))
	}
}

func (a *trayApp) openUI() {
	OpenUI(a.uiExe)
}

// OpenUI 按需拉起设置窗口程序；若设置窗口已打开，Wails 单实例会聚焦现有窗口。
func OpenUI(uiExe string) {
	if strings.TrimSpace(uiExe) == "" {
		return
	}
	if _, err := os.Stat(uiExe); err != nil {
		ShowMessageBox("未找到设置界面程序：\n"+uiExe+"\n\n请确认 BorrowMicUI.exe 与 BorrowMic.exe 在同一目录。", "借麦")
		return
	}
	cmd := exec.Command(uiExe)
	// 设置页是 GUI 子系统程序，不显示控制台；不要设置 HideWindow/SW_HIDE，否则窗口会以隐藏状态启动。
	cmd.Dir = filepath.Dir(uiExe)
	if err := cmd.Start(); err != nil {
		ShowMessageBox("启动设置界面失败：\n"+err.Error(), "借麦")
		return
	}
	_ = cmd.Process.Release()
}

// StopUI 在托盘退出时结束仍在运行的设置窗口进程（按完整路径匹配，避免误伤其他程序）。
// 先给设置窗口发送 WM_CLOSE 让其正常退出并清理临时 ADB server，超时后再强制结束。
func StopUI(uiExe string) {
	target := strings.TrimSpace(uiExe)
	if target == "" {
		return
	}
	base := filepath.Base(target)
	procs, err := win.ListProcesses()
	if err != nil {
		return
	}
	var pids []uint32
	for _, p := range procs {
		if !strings.EqualFold(p.Name, base) {
			continue
		}
		path, err := win.FullPath(p.PID)
		if err != nil || !win.SamePath(path, target) {
			continue
		}
		pids = append(pids, p.PID)
		closeProcessWindows(p.PID)
	}
	if len(pids) == 0 {
		return
	}
	deadline := time.Now().Add(2500 * time.Millisecond)
	for time.Now().Before(deadline) {
		alive := false
		for _, pid := range pids {
			if win.IsProcessAlive(pid) {
				alive = true
				break
			}
		}
		if !alive {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	for _, pid := range pids {
		if win.IsProcessAlive(pid) {
			_ = win.TerminatePID(pid)
		}
	}
}

var closeTargetPID uint32

func closeProcessWindows(pid uint32) {
	closeTargetPID = pid
	procEnumWindows.Call(syscall.NewCallback(enumCloseWindowProc), 0)
	closeTargetPID = 0
}

func enumCloseWindowProc(hwnd, _ uintptr) uintptr {
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == closeTargetPID {
		if visible, _, _ := procIsWindowVisible.Call(hwnd); visible != 0 {
			procPostMessageW.Call(hwnd, wmClose, 0, 0)
		}
	}
	return 1
}

func createIconFromPNG(pngData []byte) (windows.Handle, error) {
	if len(pngData) == 0 {
		return 0, errors.New("图标数据为空")
	}
	r, _, callErr := procCreateIconFromResourceEx.Call(
		uintptr(unsafe.Pointer(&pngData[0])),
		uintptr(len(pngData)),
		1, // fIcon
		iconResourceVer,
		32, 32,
		lrDefaultColor,
	)
	if r == 0 {
		return 0, fmt.Errorf("创建托盘图标失败：%v", callErr)
	}
	return windows.Handle(r), nil
}

func copyUTF16(dst []uint16, s string) {
	src, err := windows.UTF16FromString(s)
	if err != nil {
		return
	}
	n := len(src)
	if n > len(dst) {
		n = len(dst)
	}
	copy(dst[:n], src[:n])
	if n == len(dst) {
		dst[n-1] = 0
	}
}

func (a *trayApp) stopUI() {
	StopUI(a.uiExe)
}

func ShowMessageBox(text, title string) {
	t, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	c, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), mbOK|mbIconError|mbSetForeground)
}
