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

var procSetConsoleTextAttribute = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleTextAttribute")

type Console struct {
	mu          sync.Mutex
	out         windows.Handle
	isConsole   bool
	reader      *bufio.Reader
	readerReady bool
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
		return
	}
	_, _ = io.WriteString(os.Stdout, text)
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
