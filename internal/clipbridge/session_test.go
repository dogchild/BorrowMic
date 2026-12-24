package clipbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

type fakeClipboard struct {
	mu       sync.Mutex
	text     string
	seq      uint32
	sets     int
	seqCalls int
}

func (f *fakeClipboard) Text() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text, nil
}

func (f *fakeClipboard) SetText(text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.text = text
	f.seq++
	f.sets++
	return nil
}

func (f *fakeClipboard) Sequence() uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seqCalls++
	return f.seq
}

func (f *fakeClipboard) sequenceCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seqCalls
}

func (f *fakeClipboard) userCopy(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.text = text
	f.seq++
}

func (f *fakeClipboard) current() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text
}

func (f *fakeClipboard) setCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sets
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", desc)
}

func readControlFrame(r io.Reader) ([]byte, error) {
	var typ [1]byte
	if _, err := io.ReadFull(r, typ[:]); err != nil {
		return nil, err
	}
	if typ[0] != ControlTypeSetClipboard {
		return nil, errors.New("unexpected control message type")
	}
	hdr := make([]byte, 13)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[9:13])
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	frame := make([]byte, 0, 14+len(body))
	frame = append(frame, typ[0])
	frame = append(frame, hdr...)
	frame = append(frame, body...)
	return frame, nil
}

func writeDeviceClipboard(w io.Writer, text string) error {
	hdr := make([]byte, 5)
	hdr[0] = DeviceTypeClipboard
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(text)))
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	if len(text) > 0 {
		if _, err := io.WriteString(w, text); err != nil {
			return err
		}
	}
	return nil
}

func startSync(t *testing.T, clip *fakeClipboard, events chan Event) (net.Conn, context.CancelFunc, <-chan error) {
	t.Helper()
	client, server := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	rep := Reporter{Event: func(ev Event) {
		select {
		case events <- ev:
		default:
		}
	}}
	go func() { done <- syncLoop(ctx, client, clip, 10*time.Millisecond, rep) }()
	// 等 syncLoop 记录初始序列号后再由测试制造剪贴板变化，避免变化被初始快照吞掉。
	waitUntil(t, 2*time.Second, func() bool { return clip.sequenceCalls() > 0 }, "syncLoop initial sequence snapshot")
	t.Cleanup(func() {
		cancel()
		_ = server.Close()
	})
	return server, cancel, done
}

func TestSyncLoopComputerToPhone(t *testing.T) {
	clip := &fakeClipboard{}
	events := make(chan Event, 8)
	server, cancel, done := startSync(t, clip, events)
	defer server.Close()

	type result struct {
		frame []byte
		err   error
	}
	frames := make(chan result, 4)
	go func() {
		for {
			f, err := readControlFrame(server)
			frames <- result{frame: f, err: err}
			if err != nil {
				return
			}
		}
	}()

	clip.userCopy("你好，手机")
	select {
	case r := <-frames:
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.frame[0] != ControlTypeSetClipboard {
			t.Fatalf("type=%d", r.frame[0])
		}
		for i := 1; i < 9; i++ {
			if r.frame[i] != 0 {
				t.Fatalf("sequence must be 0 (no ACK), got %v", r.frame[1:9])
			}
		}
		if r.frame[9] != 0 {
			t.Fatalf("paste must be false, got %d", r.frame[9])
		}
		if got := string(r.frame[14:]); got != "你好，手机" {
			t.Fatalf("text=%q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for SET_CLIPBOARD")
	}
	select {
	case ev := <-events:
		if ev.Direction != ToPhone || ev.Chars != 5 || ev.Truncated {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing ToPhone event")
	}

	// 序列号再次变化但文本相同（例如用户重复复制同一段内容），不应重复发送。
	clip.userCopy("你好，手机")
	select {
	case r := <-frames:
		t.Fatalf("duplicate text should not be sent again, got %q (err=%v)", r.frame, r.err)
	case <-time.After(100 * time.Millisecond):
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err=%v want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("syncLoop did not exit on cancel")
	}
}

func TestSyncLoopCancelReturnsContextCanceled(t *testing.T) {
	for i := 0; i < 20; i++ {
		clip := &fakeClipboard{}
		server, cancel, done := startSync(t, clip, make(chan Event, 1))
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				server.Close()
				t.Fatalf("第 %d 次取消：err=%v want context.Canceled", i+1, err)
			}
		case <-time.After(2 * time.Second):
			server.Close()
			t.Fatalf("第 %d 次取消：syncLoop 未退出", i+1)
		}
		_ = server.Close()
	}
}

func TestSyncLoopPhoneToComputer(t *testing.T) {
	clip := &fakeClipboard{}
	events := make(chan Event, 8)
	server, cancel, done := startSync(t, clip, events)
	defer server.Close()

	if err := writeDeviceClipboard(server, "手机复制的文字"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 2*time.Second, func() bool { return clip.current() == "手机复制的文字" }, "clipboard applied from phone")
	if calls := clip.setCalls(); calls != 1 {
		t.Fatalf("SetText calls=%d want 1", calls)
	}
	select {
	case ev := <-events:
		if ev.Direction != FromPhone || ev.Chars != 7 || ev.Truncated {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing FromPhone event")
	}

	// 不应把刚从手机同步过来的文本再回环发回手机。
	_ = server.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	var one [1]byte
	if _, err := server.Read(one[:]); err == nil {
		t.Fatal("unexpected echo back to phone")
	} else if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
		t.Fatalf("expected read timeout while checking echo, got %v", err)
	}
	_ = server.SetReadDeadline(time.Time{})

	// 之后电脑端复制新内容，手机端应收到。
	frameCh := make(chan []byte, 1)
	errCh := make(chan error, 1)
	go func() {
		f, err := readControlFrame(server)
		if err != nil {
			errCh <- err
			return
		}
		frameCh <- f
	}()
	clip.userCopy("电脑新复制的内容")
	select {
	case f := <-frameCh:
		if got := string(f[14:]); got != "电脑新复制的内容" {
			t.Fatalf("text=%q", got)
		}
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for follow-up SET_CLIPBOARD")
	}

	cancel()
	<-done
}

func TestSyncLoopPhoneTextSameAsComputerIsDeduplicated(t *testing.T) {
	clip := &fakeClipboard{text: "相同的文本"}
	events := make(chan Event, 8)
	server, cancel, done := startSync(t, clip, events)
	defer server.Close()

	if err := writeDeviceClipboard(server, "相同的文本"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if calls := clip.setCalls(); calls != 0 {
		t.Fatalf("SetText calls=%d want 0 when text already matches", calls)
	}
	select {
	case ev := <-events:
		t.Fatalf("unexpected event: %+v", ev)
	default:
	}
	cancel()
	<-done
}

func TestSyncLoopTruncatesLongComputerText(t *testing.T) {
	clip := &fakeClipboard{}
	events := make(chan Event, 8)
	server, cancel, done := startSync(t, clip, events)
	defer server.Close()

	frameCh := make(chan []byte, 1)
	errCh := make(chan error, 1)
	go func() {
		f, err := readControlFrame(server)
		if err != nil {
			errCh <- err
			return
		}
		frameCh <- f
	}()
	long := make([]byte, 0, MaxSetClipboardText+10)
	for len(long) < MaxSetClipboardText+10 {
		long = append(long, "你"...)
	}
	clip.userCopy(string(long))
	select {
	case f := <-frameCh:
		body := f[14:]
		if len(body) > MaxSetClipboardText {
			t.Fatalf("body length=%d exceeds %d", len(body), MaxSetClipboardText)
		}
		if len(body) == 0 {
			t.Fatal("empty body")
		}
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for truncated SET_CLIPBOARD")
	}
	select {
	case ev := <-events:
		if ev.Direction != ToPhone || !ev.Truncated {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing truncated event")
	}
	cancel()
	<-done
}

func TestSyncLoopWriteErrorExits(t *testing.T) {
	clip := &fakeClipboard{}
	events := make(chan Event, 8)
	server, cancel, done := startSync(t, clip, events)
	defer cancel()
	_ = server.Close() // 断开“手机”端
	waitUntil(t, 2*time.Second, func() bool {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("expected error when phone side disconnects")
			}
			return true
		default:
			return false
		}
	}, "syncLoop to exit after peer disconnect")
}
