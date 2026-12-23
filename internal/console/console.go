package console

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
)

const (
	AttrDefault  uint16 = 7
	AttrDarkGray uint16 = 8
	AttrGreen    uint16 = 10
	AttrCyan     uint16 = 11
	AttrRed      uint16 = 12
	AttrYellow   uint16 = 14
)

var (
	procSetConsoleTextAttribute = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleTextAttribute")
	procAttachConsole           = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
	procGetConsoleWindow        = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")
)

// EnsureConsole 供 GUI 子系统构建的命令行模式调用：尝试附加到父进程控制台并补齐标准句柄。
// 标准输出已被重定向（管道/文件）时保留原句柄，不破坏脚本或测试的输出捕获。
func EnsureConsole() {
	out, _ := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE)
	outUsable := out != 0 && out != windows.InvalidHandle
	var mode uint32
	if outUsable && windows.GetConsoleMode(out, &mode) == nil {
		return
	}
	if hwnd, _, _ := procGetConsoleWindow.Call(); hwnd == 0 {
		_, _, _ = procAttachConsole.Call(uintptr(0xFFFFFFFF)) // ATTACH_PARENT_PROCESS
	}
	if !outUsable {
		if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			_ = windows.SetStdHandle(windows.STD_OUTPUT_HANDLE, windows.Handle(f.Fd()))
			os.Stdout = f
		}
	}
	in, _ := windows.GetStdHandle(windows.STD_INPUT_HANDLE)
	if in == 0 || in == windows.InvalidHandle {
		if f, err := os.OpenFile("CONIN$", os.O_RDONLY, 0); err == nil {
			_ = windows.SetStdHandle(windows.STD_INPUT_HANDLE, windows.Handle(f.Fd()))
			os.Stdin = f
		}
	}
}

// Sink 接收控制台输出的完整行（kind 为 info/ok/warn/error/muted），供桌面模式收集到 UI 日志。
type Sink func(kind, text string)

type Console struct {
	mu          sync.Mutex
	out         windows.Handle
	isConsole   bool
	reader      *bufio.Reader
	readerReady bool
	sink        Sink
	partial     string
	silent      bool
	desktop     bool
}

func New() *Console {
	h, _ := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE)
	c := &Console{
		out: h,
	}
	var mode uint32
	if err := windows.GetConsoleMode(c.out, &mode); err == nil {
		c.isConsole = true
	}
	return c
}

// NewWithSink 创建一个同时把每行日志转发给 sink 的控制台。
func NewWithSink(sink Sink) *Console {
	c := New()
	c.sink = sink
	return c
}

// NewLogOnly 创建一个不写控制台/标准输出、只把日志交给 sink 的控制台，供无窗口后台模式使用。
func NewLogOnly(sink Sink) *Console {
	return &Console{sink: sink, silent: true, desktop: true}
}

// IsDesktopMode 报告当前是否运行在无窗口桌面模式下（日志文案据此提示从托盘退出而非 Ctrl+C）。
func (c *Console) IsDesktopMode() bool { return c != nil && c.desktop }

func kindForAttr(attr uint16) string {
	switch attr {
	case AttrYellow:
		return "warn"
	case AttrRed:
		return "error"
	case AttrGreen:
		return "ok"
	case AttrDarkGray:
		return "muted"
	default:
		return "info"
	}
}

func (c *Console) IsConsole() bool { return c.isConsole }

func (c *Console) setAttr(attr uint16) {
	if procSetConsoleTextAttribute.Find() == nil {
		_, _, _ = procSetConsoleTextAttribute.Call(uintptr(c.out), uintptr(attr))
	}
}

func (c *Console) write(text string, attr uint16) {
	if text == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.silent {
		if c.sink != nil {
			c.emitLocked(text, attr)
		}
		return
	}
	if c.isConsole {
		if attr != 0 {
			c.setAttr(attr)
			defer c.setAttr(AttrDefault)
		}
		u, err := windows.UTF16FromString(text)
		if err == nil && len(u) > 1 {
			var written uint32
			_ = windows.WriteConsole(c.out, &u[0], uint32(len(u)-1), &written, nil)
		}
	} else {
		_, _ = io.WriteString(os.Stdout, text)
	}
	if c.sink != nil {
		c.emitLocked(text, attr)
	}
}

func (c *Console) emitLocked(text string, attr uint16) {
	data := c.partial + text
	lines := strings.Split(data, "\n")
	if strings.HasSuffix(data, "\n") {
		c.partial = ""
		lines = lines[:len(lines)-1]
	} else {
		c.partial = lines[len(lines)-1]
		lines = lines[:len(lines)-1]
	}
	kind := kindForAttr(attr)
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		c.sink(kind, line)
	}
}

func (c *Console) Plain(text string)          { c.write(text+"\n", 0) }
func (c *Console) PrintNoNewline(text string) { c.write(text, 0) }
func (c *Console) Info(text string)           { c.write(text+"\n", 0) }
func (c *Console) Step(text string)           { c.write("  "+text+"\n", 0) }
func (c *Console) Warn(text string)           { c.write("[注意] "+text+"\n", AttrYellow) }
func (c *Console) Ok(text string)             { c.write("[OK] "+text+"\n", AttrGreen) }
func (c *Console) Bad(text string)            { c.write("[错误] "+text+"\n", AttrRed) }

func (c *Console) Color(text string, attr uint16) {
	c.write(text+"\n", attr)
}

func (c *Console) Title(text string) {
	c.write("\n", 0)
	c.Color("=== "+text+" ===", AttrCyan)
}

func (c *Console) Printf(format string, args ...any) {
	c.write(fmt.Sprintf(format, args...)+"\n", 0)
}

func (c *Console) Colorf(attr uint16, format string, args ...any) {
	c.write(fmt.Sprintf(format, args...)+"\n", attr)
}

func (c *Console) ReadLine(prompt string) (string, error) {
	if prompt != "" {
		c.write(prompt, 0)
	}
	c.mu.Lock()
	if !c.readerReady {
		c.reader = bufio.NewReader(os.Stdin)
		c.readerReady = true
	}
	r := c.reader
	c.mu.Unlock()
	line, err := r.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && line != "" {
			return strings.TrimRight(line, "\r\n"), nil
		}
		return strings.TrimRight(line, "\r\n"), err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
