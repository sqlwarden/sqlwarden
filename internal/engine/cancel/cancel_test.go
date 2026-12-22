package cancel

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWatchDoesNotInterruptAFinishedStatement(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	release := Watch(ctx, time.Millisecond, func() error { calls++; return nil })
	if !release() {
		t.Fatal("a statement that was never interrupted must not be reported as unconfirmed")
	}
	cancel()
	time.Sleep(10 * time.Millisecond)
	if calls != 0 {
		t.Fatalf("interrupts after release = %d, want 0", calls)
	}
}

func TestWatchRepeatsInterruptUntilRelease(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := make(chan struct{}, 100)
	release := Watch(ctx, time.Millisecond, func() error { calls <- struct{}{}; return nil })
	cancel()
	for range 3 {
		select {
		case <-calls:
		case <-time.After(5 * time.Second):
			t.Fatal("the interrupt was not repeated")
		}
	}
	if !release() {
		t.Fatal("successful interrupts must confirm the stop")
	}
}

func TestWatchReportsAFailedInterrupt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := make(chan struct{}, 100)
	release := Watch(ctx, time.Millisecond, func() error { calls <- struct{}{}; return errors.New("unreachable") })
	cancel()
	<-calls
	if release() {
		t.Fatal("a failed interrupt must not confirm the stop")
	}
	if len(calls) != 0 {
		t.Fatal("a failed interrupt must not be repeated")
	}
}
