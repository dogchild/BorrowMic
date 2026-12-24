package winclip

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfUnicodeText = 13
	gmemMove      = 0x0002

	// 剪贴板经常被输入法、截图工具等短暂占用，OpenClipboard 失败时在这个时间窗内重试。
	openRetryWindow = 750 * time.Millisecond
	openRetryDelay  = 15 * time.Millisecond
)

var (
	user32                   = windows.NewLazySystemDLL("user32.dll")
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procOpenClipboard        = user32.NewProc("OpenClipboard")
	procCloseClipboard       = user32.NewProc("CloseClipboard")
	procEmptyClipboard       = user32.NewProc("EmptyClipboard")
	procGetClipboardData     = user32.NewProc("GetClipboardData")
	procSetClipboardData     = user32.NewProc("SetClipboardData")
	procIsClipboardFormat    = user32.NewProc("IsClipboardFormatAvailable")
	procGetClipboardSequence = user32.NewProc("GetClipboardSequenceNumber")
	procGlobalAlloc          = kernel32.NewProc("GlobalAlloc")
	procGlobalLock           = kernel32.NewProc("GlobalLock")
	procGlobalUnlock         = kernel32.NewProc("GlobalUnlock")
	procGlobalFree           = kernel32.NewProc("GlobalFree")
	procGlobalSize           = kernel32.NewProc("GlobalSize")
	// 用 RtlMoveMemory 在 Go 缓冲区与 GlobalLock 返回的地址之间拷贝，避免把 uintptr 转回 unsafe.Pointer。
	procRtlMoveMemory = kernel32.NewProc("RtlMoveMemory")
)

// 系统剪贴板（Windows 用户剪贴板）的只读写入口。
type System struct{}

func (System) Text() (string, error)     { return Text() }
func (System) SetText(text string) error { return SetText(text) }
func (System) Sequence() uint32          { return Sequence() }

// Sequence 返回 Windows 剪贴板序列号；剪贴板内容每次变化（包括其他程序写入）都会递增。
func Sequence() uint32 {
	r1, _, _ := procGetClipboardSequence.Call()
	return uint32(r1)
}

// Text 返回当前剪贴板的纯文本内容。剪贴板不含 Unicode 文本（例如只复制了图片）时返回空字符串。
func Text() (string, error) {
	// Windows 剪贴板与打开它的线程绑定，必须保证 Open/Get/Close 在同一 OS 线程执行。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if r1, _, _ := procIsClipboardFormat.Call(cfUnicodeText); r1 == 0 {
		return "", nil
	}
	if err := open(); err != nil {
		return "", err
	}
	defer procCloseClipboard.Call()

	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", nil
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return "", errors.New("锁定剪贴板内存失败")
	}
	defer procGlobalUnlock.Call(h)

	size, _, _ := procGlobalSize.Call(h)
	if size < 2 || size > 32<<20 {
		return "", nil
	}
	buf := make([]uint16, int(size)/2)
	procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), ptr, uintptr(len(buf))*2)
	runtime.KeepAlive(h)

	end := 0
	for end < len(buf) && buf[end] != 0 {
		end++
	}
	return string(utf16.Decode(buf[:end])), nil
}

// SetText 用 text 覆盖 Windows 剪贴板中的纯文本内容（会清空剪贴板里的其他格式）。
func SetText(text string) error {
	// 与 Text 相同：必须固定线程，确保 Open/Empty/Set/Close 在同一 OS 线程完成。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	units := utf16.Encode([]rune(text))
	// CF_UNICODETEXT 以 NUL 结尾；字符串中间的 NUL 之后的不可见内容直接截断。
	for i, u := range units {
		if u == 0 {
			units = units[:i]
			break
		}
	}
	buf := make([]uint16, len(units)+1)
	copy(buf, units)

	// 先分配并填充全局内存，再打开/清空剪贴板：分配失败时不会把用户原有剪贴板内容清空，
	// 也缩短了剪贴板被本进程占用的时间。
	hmem, _, e1 := procGlobalAlloc.Call(gmemMove, uintptr(len(buf))*2)
	if hmem == 0 {
		return fmt.Errorf("分配剪贴板内存失败：%s", winErrText(e1))
	}
	freeHmem := true
	defer func() {
		if freeHmem {
			procGlobalFree.Call(hmem)
		}
	}()
	ptr, _, e1 := procGlobalLock.Call(hmem)
	if ptr == 0 {
		return fmt.Errorf("锁定剪贴板内存失败：%s", winErrText(e1))
	}
	procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))*2)
	runtime.KeepAlive(buf)
	procGlobalUnlock.Call(hmem)

	if err := open(); err != nil {
		return err
	}
	defer procCloseClipboard.Call()

	if r1, _, e1 := procEmptyClipboard.Call(); r1 == 0 {
		return fmt.Errorf("清空剪贴板失败：%s", winErrText(e1))
	}
	if r1, _, e1 := procSetClipboardData.Call(cfUnicodeText, hmem); r1 == 0 {
		return fmt.Errorf("写入剪贴板失败：%s", winErrText(e1))
	}
	// 只有 SetClipboardData 成功时内存所有权才转交给系统，失败需要由 defer 自行释放。
	freeHmem = false
	return nil
}

func open() error {
	deadline := time.Now().Add(openRetryWindow)
	for {
		r1, _, e1 := procOpenClipboard.Call(0)
		if r1 != 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("剪贴板正被其他程序占用：%s", winErrText(e1))
		}
		time.Sleep(openRetryDelay)
	}
}

func winErrText(e error) string {
	if e == nil {
		return "未知错误"
	}
	msg := strings.TrimSpace(e.Error())
	if msg == "" {
		return "未知错误"
	}
	return msg
}
