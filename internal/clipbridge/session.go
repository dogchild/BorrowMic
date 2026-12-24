package clipbridge

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"time"
	"unicode/utf8"
)

// Clipboard 抽象本机剪贴板的纯文本读写，便于单元测试替换为内存实现。
type Clipboard interface {
	Text() (string, error)
	SetText(text string) error
	Sequence() uint32
}

type Direction int

const (
	FromPhone Direction = iota
	ToPhone
)

type Event struct {
	Direction Direction
	Chars     int
	Bytes     int
	Truncated bool
}

// Reporter 收集同步过程中的状态与事件回调；任一回调为空表示忽略。
type Reporter struct {
	Info  func(string)
	Warn  func(string)
	Event func(Event)
}

func (r Reporter) info(text string) {
	if r.Info != nil {
		r.Info(text)
	}
}

func (r Reporter) warn(text string) {
	if r.Warn != nil {
		r.Warn(text)
	}
}

func (r Reporter) event(ev Event) {
	if r.Event != nil {
		r.Event(ev)
	}
}

type incoming struct {
	msg DeviceMessage
	err error
}

// syncLoop 在已建立的控制连接上双向同步剪贴板，直到 ctx 取消、连接断开或写入失败。
// “电脑 → 手机”通过轮询剪贴板序列号感知变化；“手机 → 电脑”通过读取控制通道消息感知变化。
func syncLoop(ctx context.Context, conn net.Conn, clip Clipboard, poll time.Duration, rep Reporter) error {
	loopDone := make(chan struct{})
	readerDone := make(chan struct{})
	incomingCh := make(chan incoming, 16)

	go func() {
		defer close(readerDone)
		r := bufio.NewReader(conn)
		for {
			msg, err := ReadDeviceMessage(r)
			select {
			case incomingCh <- incoming{msg: msg, err: err}:
			case <-loopDone:
				return
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	// ctx 取消时关闭连接，解除 reader 在 Read 上的阻塞。
	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-loopDone:
		}
		close(watchDone)
	}()
	defer func() {
		close(loopDone)
		_ = conn.Close()
		<-watchDone
		<-readerDone
	}()

	lastSeq := clip.Sequence()
	lastText := ""

	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	for {
		// ctx 取消会同时触发 watcher 关闭连接，reader 可能把连接关闭错误发到 incomingCh；
		// select 可能随机选中任一就绪分支，因此先检查并统一返回 ctx.Err()。
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case inc := <-incomingCh:
			if inc.err != nil {
				if err := ctx.Err(); err != nil {
					return err
				}
				return fmt.Errorf("剪贴板控制连接已断开：%w", inc.err)
			}
			switch inc.msg.Type {
			case DeviceTypeClipboard:
				text := inc.msg.Text
				if text == "" {
					continue
				}
				// 如果本机剪贴板已经是相同文本（例如刚由本程序写入或用户恰好复制了同样内容），不再回写。
				if cur, err := clip.Text(); err == nil && cur == text {
					lastText = text
					continue
				}
				if err := clip.SetText(text); err != nil {
					rep.warn("写入 Windows 剪贴板失败：" + err.Error())
					continue
				}
				lastText = text
				// 这里故意不更新 lastSeq：下一轮轮询会发现序列号变化，但文本等于 lastText，从而静默跳过；
				// 若用户在 SetText 与 Sequence 之间又复制了新内容，下一轮也能正常发往手机，不会被吞掉。
				rep.event(Event{
					Direction: FromPhone,
					Chars:     utf8.RuneCountInString(text),
					Bytes:     len(text),
				})
			case DeviceTypeAckClipboard, DeviceTypeUhidOutput:
				// 本程序不请求 ACK，也没有 UHID 设备，忽略即可。
			}
		case <-ticker.C:
			seq := clip.Sequence()
			if seq == lastSeq {
				continue
			}
			text, err := clip.Text()
			if err != nil {
				// 剪贴板被其他程序占用：保留旧 lastSeq，下一轮重试。
				continue
			}
			lastSeq = seq
			if text == "" || text == lastText {
				continue
			}
			payload, truncated := EncodeSetClipboard(text)
			if err := writeAll(conn, payload); err != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return ctxErr
				}
				return fmt.Errorf("向手机发送剪贴板内容失败：%w", err)
			}
			sent := TruncateUTF8(text, MaxSetClipboardText)
			lastText = sent
			rep.event(Event{
				Direction: ToPhone,
				Chars:     utf8.RuneCountInString(sent),
				Bytes:     len(sent),
				Truncated: truncated,
			})
		}
	}
}

func writeAll(conn net.Conn, data []byte) error {
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	defer conn.SetWriteDeadline(time.Time{})
	for len(data) > 0 {
		n, err := conn.Write(data)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}
