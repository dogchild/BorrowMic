package app

import (
	"testing"

	"borrowmic/internal/clipbridge"
)

func TestClipboardScreenReady(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "awake and unlocked",
			out:  "  mWakefulness=Awake\n    mShowingDream=false mDreamingLockscreen=false\n  mKeyguardShowing=false\n",
			want: true,
		},
		{
			name: "screen dozing",
			out:  "  mWakefulness=Dozing\n",
			want: false,
		},
		{
			name: "screen asleep",
			out:  "  mWakefulness=Asleep\n",
			want: false,
		},
		{
			name: "keyguard showing",
			out:  "  mWakefulness=Awake\n  mKeyguardShowing=true\n",
			want: false,
		},
		{
			name: "dreaming lockscreen",
			out:  "  mWakefulness=Awake\n    mShowingDream=false mDreamingLockscreen=true\n",
			want: false,
		},
		{
			name: "unknown output",
			out:  "",
			want: true,
		},
		{
			name: "unrelated output",
			out:  "grep: /system/bin/dumpsys: inaccessible\n",
			want: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := clipboardScreenReady(tc.out); got != tc.want {
				t.Fatalf("clipboardScreenReady(%q)=%v, want %v", tc.out, got, tc.want)
			}
		})
	}
}

func TestShouldReportClipboardEvent(t *testing.T) {
	locked := func() bool { return false }
	unlocked := func() bool { return true }
	toPhone := clipbridge.Event{Direction: clipbridge.ToPhone}
	fromPhone := clipbridge.Event{Direction: clipbridge.FromPhone}

	if shouldReportClipboardEvent(toPhone, locked) {
		t.Fatal("电脑 → 手机事件在锁屏/息屏时不应打印成功日志")
	}
	if !shouldReportClipboardEvent(toPhone, unlocked) {
		t.Fatal("电脑 → 手机事件在亮屏解锁时应打印日志")
	}
	if !shouldReportClipboardEvent(toPhone, nil) {
		t.Fatal("未提供设备状态检查时应保留日志")
	}
	if !shouldReportClipboardEvent(fromPhone, locked) {
		t.Fatal("手机 → 电脑事件不应被电脑 → 手机的状态检查吞掉")
	}
}

func TestClipboardToPhoneReadyEmptySerial(t *testing.T) {
	if !clipboardToPhoneReady("", "") {
		t.Fatal("空序列号无法查询状态时应默认允许提示")
	}
}
