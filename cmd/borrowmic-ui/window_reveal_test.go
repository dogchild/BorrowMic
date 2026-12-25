package main

import (
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestWindowRevealerRevealsOnceInOrder(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	record := func(name string) {
		mu.Lock()
		calls = append(calls, name)
		mu.Unlock()
	}
	r := newWindowRevealer(
		func() { record("maximise") },
		func() { record("show") },
		func() { record("arm") },
		time.Hour,
	)

	r.Reveal()
	r.Reveal()

	mu.Lock()
	got := append([]string(nil), calls...)
	mu.Unlock()
	want := []string{"maximise", "show", "arm"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Reveal 调用顺序或次数不符合预期：got=%v want=%v", got, want)
	}
}

func TestWindowRevealerFallbackRevealsOnce(t *testing.T) {
	armed := make(chan struct{}, 2)
	r := newWindowRevealer(
		func() {},
		func() {},
		func() { armed <- struct{}{} },
		20*time.Millisecond,
	)
	r.MarkReady()

	select {
	case <-armed:
	case <-time.After(time.Second):
		t.Fatal("超时后未兜底显示窗口")
	}

	// 兜底显示后前端再通知不应重复显示或重复启用跟踪。
	r.Reveal()
	select {
	case <-armed:
		t.Fatal("Reveal 应只执行一次")
	case <-time.After(30 * time.Millisecond):
	}
}

func TestWindowRevealerFallbackWaitsUntilReady(t *testing.T) {
	armed := make(chan struct{}, 2)
	r := newWindowRevealer(
		func() {},
		func() {},
		func() { armed <- struct{}{} },
		20*time.Millisecond,
	)

	// 兜底计时已到点但窗口尚未就绪（平台还没创建窗口）：不得调用显示。
	select {
	case <-armed:
		t.Fatal("窗口未就绪时不应兜底显示")
	case <-time.After(60 * time.Millisecond):
	}

	// 就绪信号一到立即显示，不再重新等待一个 fallback 周期。
	r.MarkReady()
	select {
	case <-armed:
	case <-time.After(time.Second):
		t.Fatal("窗口就绪后应立即兜底显示")
	}
}
