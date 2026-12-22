package clipbridge

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEncodeSetClipboard(t *testing.T) {
	payload, truncated := EncodeSetClipboard("hi")
	if truncated {
		t.Fatal("short text must not be truncated")
	}
	want := []byte{ControlTypeSetClipboard, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 'h', 'i'}
	if !bytes.Equal(payload, want) {
		t.Fatalf("payload=%v want %v", payload, want)
	}
}

func TestEncodeSetClipboardTruncatesAtUTF8Boundary(t *testing.T) {
	text := strings.Repeat("你", MaxSetClipboardText) // 3 bytes each, exceeds limit
	payload, truncated := EncodeSetClipboard(text)
	if !truncated {
		t.Fatal("expected truncated=true")
	}
	if len(payload) != 14+MaxSetClipboardText-MaxSetClipboardText%3 {
		t.Fatalf("unexpected payload length %d", len(payload))
	}
	body := payload[14:]
	if len(body) > MaxSetClipboardText {
		t.Fatalf("body length %d exceeds max %d", len(body), MaxSetClipboardText)
	}
	if !utf8.Valid(body) {
		t.Fatal("truncated body must remain valid UTF-8")
	}
	if got := binary.BigEndian.Uint32(payload[10:14]); int(got) != len(body) {
		t.Fatalf("length prefix=%d body=%d", got, len(body))
	}
}

func TestTruncateUTF8(t *testing.T) {
	cases := []struct {
		in   string
		max  int
		want string
	}{
		{"abc", 3, "abc"},
		{"abc", 2, "ab"},
		{"你好", 2, ""},
		{"你好", 3, "你"},
		{"你好", 4, "你"},
		{"你好", 6, "你好"},
		{"你好", 0, ""},
		{"a你好", 4, "a你"},
	}
	for _, c := range cases {
		if got := TruncateUTF8(c.in, c.max); got != c.want {
			t.Errorf("TruncateUTF8(%q,%d)=%q want %q", c.in, c.max, got, c.want)
		}
	}
}

func TestReadDeviceMessageClipboard(t *testing.T) {
	var buf bytes.Buffer
	text := "手机剪贴板"
	buf.WriteByte(DeviceTypeClipboard)
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(text)))
	buf.Write(n[:])
	buf.WriteString(text)
	msg, err := ReadDeviceMessage(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Type != DeviceTypeClipboard || msg.Text != text {
		t.Fatalf("unexpected message: %+v", msg)
	}
}

func TestReadDeviceMessageAckAndUhid(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteByte(DeviceTypeAckClipboard)
	var seq [8]byte
	binary.BigEndian.PutUint64(seq[:], 0x0102030405060708)
	buf.Write(seq[:])
	msg, err := ReadDeviceMessage(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Type != DeviceTypeAckClipboard || msg.Sequence != 0x0102030405060708 {
		t.Fatalf("unexpected ack: %+v", msg)
	}

	var ubuf bytes.Buffer
	ubuf.Write([]byte{DeviceTypeUhidOutput, 0x00, 0x07, 0x00, 0x02, 0xAA, 0xBB})
	umsg, err := ReadDeviceMessage(&ubuf)
	if err != nil {
		t.Fatal(err)
	}
	if umsg.Type != DeviceTypeUhidOutput || umsg.UhidID != 7 || !bytes.Equal(umsg.UhidData, []byte{0xAA, 0xBB}) {
		t.Fatalf("unexpected uhid: %+v", umsg)
	}
}

func TestReadDeviceMessageErrors(t *testing.T) {
	if _, err := ReadDeviceMessage(bytes.NewReader(nil)); err == nil {
		t.Fatal("expected EOF error")
	}
	if _, err := ReadDeviceMessage(bytes.NewReader([]byte{DeviceTypeClipboard, 0, 0})); err == nil {
		t.Fatal("expected error for truncated header")
	}
	// 超长文本应被拒绝而不是尝试分配内存
	var big bytes.Buffer
	big.WriteByte(DeviceTypeClipboard)
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], MaxDeviceClipboardText+1)
	big.Write(n[:])
	if _, err := ReadDeviceMessage(&big); err == nil {
		t.Fatal("expected error for oversized clipboard message")
	}
	if _, err := ReadDeviceMessage(bytes.NewReader([]byte{99})); err == nil {
		t.Fatal("expected error for unknown device message")
	}
}

func TestEncodeGetClipboard(t *testing.T) {
	if got := EncodeGetClipboard(0); !bytes.Equal(got, []byte{ControlTypeGetClipboard, 0}) {
		t.Fatalf("unexpected get clipboard payload: %v", got)
	}
}

func TestBuildServerArgs(t *testing.T) {
	args := buildServerArgs("serial-1", "5.1", "0a0b0c0d", DefaultDeviceJarPath)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-s serial-1 shell",
		"CLASSPATH=" + DefaultDeviceJarPath,
		"app_process / com.genymobile.scrcpy.Server 5.1",
		"scid=0a0b0c0d",
		"video=false",
		"audio=false",
		"control=true",
		"tunnel_forward=false",
		"send_device_meta=false",
		"send_dummy_byte=false",
		"clipboard_autosync=true",
		"cleanup=false",
		"power_on=false",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("server args missing %q: %s", want, joined)
		}
	}
	for _, bad := range []string{"video=true", "audio=true", "cleanup=true", "power_on=true"} {
		if strings.Contains(joined, bad) {
			t.Errorf("server args must not contain %q: %s", bad, joined)
		}
	}
}

func TestParseScrcpyVersion(t *testing.T) {
	cases := map[string]string{
		"scrcpy 5.1 <https://github.com/Genymobile/scrcpy>\n  built with ...\n": "5.1",
		"scrcpy 5.1-mock\n": "5.1",
		"scrcpy 6.2.1\n":    "6.2.1",
		"unknown\n":         DefaultServerVersion,
		"":                  DefaultServerVersion,
	}
	for in, want := range cases {
		if got := parseScrcpyVersion([]byte(in)); got != want {
			t.Errorf("parseScrcpyVersion(%q)=%q want %q", in, got, want)
		}
	}
}

var _ io.Reader = (*bytes.Reader)(nil)
