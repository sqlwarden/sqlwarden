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

func TestGentlyKeepsTheCause(t *testing.T) {
	cause := errors.New("cause")
	until, abandon := context.WithCancel(context.Background())
	defer abandon()
	ctx, cancelCtx := context.WithCancelCause(context.Background())
	if _, gentle := Gentle(ctx); gentle {
		t.Fatal("Gentle() before the context is done")
	}
	cancelCtx(Gently(until, cause))
	derived, cancelDerived := context.WithCancel(ctx)
	defer cancelDerived()
	done, gentle := Gentle(derived)
	if !gentle || !errors.Is(context.Cause(derived), cause) {
		t.Fatalf("Gentle() = %v, cause = %v, want a gentle cancel that matches its cause", gentle, context.Cause(derived))
	}
	abandon()
	<-done

	plain, cancelPlain := context.WithCancelCause(context.Background())
	cancelPlain(cause)
	if _, gentle := Gentle(plain); gentle {
		t.Fatal("Gentle() after a plain cancel")
	}
}
