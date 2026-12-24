package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"borrowmic/internal/adb"
)

type funcWorker struct {
	fn func(ctx context.Context, target deviceTarget) featureOutcome
}

func (w funcWorker) Run(ctx context.Context, target deviceTarget) featureOutcome {
	return w.fn(ctx, target)
}

func testTarget(serial string) deviceTarget {
	return deviceTarget{Device: adb.Device{Serial: serial}}
}

func TestFeatureControllerUnbindDoesNotBlockOnCleanup(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	rt := newFeatureRuntime(parent, []featureSpec{{
		ID: featureMic,
		NewWorker: func() featureWorker {
			return funcWorker{fn: func(ctx context.Context, _ deviceTarget) featureOutcome {
				started <- struct{}{}
				<-ctx.Done()
				<-release
				return featureOutcome{Kind: outcomeStopped}
			}}
		},
	}}, nil)
	defer rt.Close()

	rt.SetDesired(featureMic, true)
	rt.BindAll(testTarget("SERIAL-1"), 1)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker 未启动")
	}

	returned := make(chan struct{})
	go func() {
		rt.UnbindAll()
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("UnbindAll 不应等待 worker 清理")
	}

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer waitCancel()
	if err := rt.WaitAllCleanup(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("清理阻塞期间 WaitAllCleanup 应超时，err=%v", err)
	}
	close(release)
	waitCtx2, waitCancel2 := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel2()
	if err := rt.WaitAllCleanup(waitCtx2); err != nil {
		t.Fatalf("释放清理后 WaitAllCleanup 应成功：%v", err)
	}
}

func TestFeatureControllerSerializesGenerationRestart(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	var runs atomic.Int32
	firstStarted := make(chan struct{})
	secondStarted := make(chan struct{})
	release := make(chan struct{})
	rt := newFeatureRuntime(parent, []featureSpec{{
		ID: featureClipboard,
		NewWorker: func() featureWorker {
			return funcWorker{fn: func(ctx context.Context, target deviceTarget) featureOutcome {
				n := runs.Add(1)
				if n == 1 {
					close(firstStarted)
					<-ctx.Done()
					<-release
					return featureOutcome{Kind: outcomeStopped}
				}
				close(secondStarted)
				<-ctx.Done()
				return featureOutcome{Kind: outcomeStopped}
			}}
		},
	}}, nil)
	defer rt.Close()

	rt.SetDesired(featureClipboard, true)
	rt.BindAll(testTarget("OLD"), 1)
	<-firstStarted

	rt.BindAll(testTarget("NEW"), 2)
	select {
	case <-secondStarted:
		t.Fatal("旧代次清理完成前不应启动新代次")
	case <-time.After(120 * time.Millisecond):
	}
	close(release)
	select {
	case <-secondStarted:
	case <-time.After(time.Second):
		t.Fatal("旧代次清理完成后应启动新代次")
	}
}

func TestFeatureControllerSuppressesCanceledOutcome(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	sink := make(chan featureEvent, 4)
	rt := newFeatureRuntime(parent, []featureSpec{{
		ID: featureMic,
		NewWorker: func() featureWorker {
			return funcWorker{fn: func(ctx context.Context, _ deviceTarget) featureOutcome {
				close(started)
				<-ctx.Done()
				return featureOutcome{Kind: outcomeDeviceLost, Err: errors.New("canceled race")}
			}}
		},
	}}, func(ev featureEvent) { sink <- ev })
	defer rt.Close()

	rt.SetDesired(featureMic, true)
	rt.BindAll(testTarget("OLD"), 1)
	<-started
	rt.UnbindAll()
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel()
	if err := rt.WaitAllCleanup(waitCtx); err != nil {
		t.Fatalf("清理失败：%v", err)
	}
	select {
	case ev := <-sink:
		t.Fatalf("已取消代次不应上报事件：%+v", ev)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestFeatureControllerFatalWaitsForToggleAndEmitsOnce(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	var runs atomic.Int32
	started := make(chan struct{}, 4)
	sink := make(chan featureEvent, 4)
	rt := newFeatureRuntime(parent, []featureSpec{{
		ID: featureMic,
		NewWorker: func() featureWorker {
			return funcWorker{fn: func(_ context.Context, _ deviceTarget) featureOutcome {
				if runs.Add(1) == 1 {
					return featureOutcome{Kind: outcomeFatal, Err: errors.New("boom")}
				}
				started <- struct{}{}
				<-time.After(50 * time.Millisecond)
				return featureOutcome{Kind: outcomeStopped}
			}}
		},
	}}, func(ev featureEvent) { sink <- ev })
	defer rt.Close()

	rt.SetDesired(featureMic, true)
	rt.BindAll(testTarget("S1"), 1)
	select {
	case ev := <-sink:
		if ev.Outcome.Kind != outcomeFatal {
			t.Fatalf("事件类型异常：%+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("未收到 fatal 事件")
	}
	time.Sleep(120 * time.Millisecond)
	if got := runs.Load(); got != 1 {
		t.Fatalf("fatal 后期望状态不变时不应自动重启，runs=%d", got)
	}
	rt.SetDesired(featureMic, false)
	rt.SetDesired(featureMic, true)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("开关切换后应重新启动功能")
	}
}

func TestFeatureRuntimeAnyRunnableTracksFatalAndBind(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	rt := newFeatureRuntime(parent, []featureSpec{{
		ID: featureMic,
		NewWorker: func() featureWorker {
			return funcWorker{fn: func(ctx context.Context, _ deviceTarget) featureOutcome {
				close(started)
				select {
				case <-ctx.Done():
				case <-release:
				}
				return featureOutcome{Kind: outcomeStopped}
			}}
		},
	}}, nil)
	defer rt.Close()

	if rt.AnyRunnable() {
		t.Fatal("未开启功能时不应可运行")
	}
	rt.SetDesired(featureMic, true)
	if rt.AnyRunnable() {
		t.Fatal("未绑定设备时不应可运行")
	}
	rt.BindAll(testTarget("S1"), 1)
	if !rt.AnyRunnable() {
		t.Fatal("已开启并绑定设备时应可运行")
	}
	<-started
	rt.UnbindAll()
	if rt.AnyRunnable() {
		t.Fatal("解绑后不应可运行")
	}
	close(release)
}
