package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type fakeSlot struct {
	stop    chan struct{}
	running *atomic.Int32
	peak    *atomic.Int32
	stopped *atomic.Int32
}

func (f *fakeSlot) Run() {
	n := f.running.Add(1)
	for {
		p := f.peak.Load()
		if n <= p || f.peak.CompareAndSwap(p, n) {
			break
		}
	}
	<-f.stop
	f.running.Add(-1)
}

func (f *fakeSlot) Stop(ctx context.Context) {
	f.stopped.Add(1)
	close(f.stop)
}

func TestRunAllRunsSlotsAtTheSameTimeAndReturnsAfterStop(t *testing.T) {
	var running, peak, stopped atomic.Int32
	var slots []slot
	for i := 0; i < 4; i++ {
		slots = append(slots, &fakeSlot{stop: make(chan struct{}), running: &running, peak: &peak, stopped: &stopped})
	}

	done := make(chan struct{})
	go func() { runAll(slots); close(done) }()

	deadline := time.After(2 * time.Second)
	for running.Load() != 4 {
		select {
		case <-deadline:
			t.Fatalf("only %d of 4 slots running", running.Load())
		case <-time.After(5 * time.Millisecond):
		}
	}
	select {
	case <-done:
		t.Fatal("runAll returned while slots were still running")
	default:
	}

	stopAll(context.Background(), slots)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runAll did not return after every slot was stopped")
	}
	if got := stopped.Load(); got != 4 {
		t.Fatalf("stopped %d slots, want 4", got)
	}
	if got := peak.Load(); got != 4 {
		t.Fatalf("peak concurrency %d, want 4", got)
	}
}

type slowStop struct{ d time.Duration }

func (s slowStop) Run()                     {}
func (s slowStop) Stop(ctx context.Context) { time.Sleep(s.d) }

func TestStopAllStopsSlotsInParallel(t *testing.T) {
	slots := []slot{slowStop{200 * time.Millisecond}, slowStop{200 * time.Millisecond}, slowStop{200 * time.Millisecond}}
	start := time.Now()
	stopAll(context.Background(), slots)
	if took := time.Since(start); took > 450*time.Millisecond {
		t.Fatalf("stopping 3 slots took %s, they should stop together (about 200ms)", took)
	}
}
