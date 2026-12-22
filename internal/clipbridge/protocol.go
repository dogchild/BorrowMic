package clipbridge

import (
	"encoding/binary"
	"fmt"
	"io"
	"unicode/utf8"
)

// scrcpy v5.1 控制协议中与剪贴板相关的消息类型与长度上限（见 scrcpy 源码 control_msg.h / device_msg.h）。
const (
	ControlTypeGetClipboard = 8
	ControlTypeSetClipboard = 9

	DeviceTypeClipboard    = 0
	DeviceTypeAckClipboard = 1
	DeviceTypeUhidOutput   = 2

	messageMaxSize         = 1 << 18
	MaxSetClipboardText    = messageMaxSize - 14
	MaxDeviceClipboardText = messageMaxSize - 5
)

// DeviceMessage 是 scrcpy-server 通过控制通道发往电脑的一条消息。
type DeviceMessage struct {
	Type     uint8
	Text     string
	Sequence uint64
	UhidID   uint16
	UhidData []byte
}

// EncodeGetClipboard 构造 TYPE_GET_CLIPBOARD 请求；copyKey 0 表示不注入 COPY/CUT 按键。
func EncodeGetClipboard(copyKey byte) []byte {
	return []byte{ControlTypeGetClipboard, copyKey}
}

// EncodeSetClipboard 构造 TYPE_SET_CLIPBOARD 请求：sequence=0（不需要 ACK）、paste=false（只同步剪贴板）。
// 超长文本按 UTF-8 字符边界截断并返回 truncated=true。
func EncodeSetClipboard(text string) (payload []byte, truncated bool) {
	if len(text) > MaxSetClipboardText {
		text = TruncateUTF8(text, MaxSetClipboardText)
		truncated = true
	}
	b := make([]byte, 14+len(text))
	b[0] = ControlTypeSetClipboard
	// b[1:9] sequence = 0（SEQUENCE_INVALID，设备端不回 ACK）
	// b[9] paste = false
	binary.BigEndian.PutUint32(b[10:14], uint32(len(text)))
	copy(b[14:], text)
	return b, truncated
}

// ReadDeviceMessage 从控制通道读取一条完整的设备消息。
func ReadDeviceMessage(r io.Reader) (DeviceMessage, error) {
	var typ [1]byte
	if _, err := io.ReadFull(r, typ[:]); err != nil {
		return DeviceMessage{}, err
	}
	msg := DeviceMessage{Type: typ[0]}
	switch msg.Type {
	case DeviceTypeClipboard:
		var hdr [4]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return DeviceMessage{}, err
		}
		n := binary.BigEndian.Uint32(hdr[:])
		if n > MaxDeviceClipboardText {
			return DeviceMessage{}, fmt.Errorf("设备剪贴板消息过长：%d 字节", n)
		}
		if n > 0 {
			buf := make([]byte, n)
			if _, err := io.ReadFull(r, buf); err != nil {
				return DeviceMessage{}, err
			}
			msg.Text = string(buf)
		}
		return msg, nil
	case DeviceTypeAckClipboard:
		var seq [8]byte
		if _, err := io.ReadFull(r, seq[:]); err != nil {
			return DeviceMessage{}, err
		}
		msg.Sequence = binary.BigEndian.Uint64(seq[:])
		return msg, nil
	case DeviceTypeUhidOutput:
		var hdr [4]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return DeviceMessage{}, err
		}
		msg.UhidID = binary.BigEndian.Uint16(hdr[0:2])
		n := int(binary.BigEndian.Uint16(hdr[2:4]))
		if n > 0 {
			buf := make([]byte, n)
			if _, err := io.ReadFull(r, buf); err != nil {
				return DeviceMessage{}, err
			}
			msg.UhidData = buf
		}
		return msg, nil
	default:
		return DeviceMessage{}, fmt.Errorf("未知设备消息类型：%d", msg.Type)
	}
}

// TruncateUTF8 返回不超过 maxBytes 且不截断多字节 UTF-8 字符的前缀。
func TruncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
