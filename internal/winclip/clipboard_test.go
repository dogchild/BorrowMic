package winclip

import (
	"os"
	"strings"
	"testing"
)

// TestClipboardRoundTripLive 会读写当前用户的真实剪贴板，默认跳过；
// 仅在显式设置 BORROWMIC_LIVE_CLIPBOARD_TEST=1 时运行，结束后尽量恢复原文本。
func TestClipboardRoundTripLive(t *testing.T) {
	if os.Getenv("BORROWMIC_LIVE_CLIPBOARD_TEST") != "1" {
		t.Skip("设置 BORROWMIC_LIVE_CLIPBOARD_TEST=1 后才读写真实剪贴板")
	}
	orig, err := Text()
	if err != nil {
		t.Fatalf("read original clipboard: %v", err)
	}
	if orig != "" {
		t.Cleanup(func() { _ = SetText(orig) })
	}

	cases := []string{
		"BorrowMic clipboard test",
		"你好，世界！这里是 BorrowMic 剪贴板测试。",
		"emoji 😀 and 中文 mixed 123",
		strings.Repeat("长文本", 500),
	}
	for _, text := range cases {
		before := Sequence()
		if err := SetText(text); err != nil {
			t.Fatalf("SetText(%q): %v", truncateForLog(text), err)
		}
		got, err := Text()
		if err != nil {
			t.Fatalf("Text(): %v", err)
		}
		if got != text {
			t.Fatalf("roundtrip mismatch: got %d bytes, want %d bytes", len(got), len(text))
		}
		if after := Sequence(); after == before {
			t.Fatalf("clipboard sequence did not advance: %d", before)
		}
	}
}

func truncateForLog(s string) string {
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}
