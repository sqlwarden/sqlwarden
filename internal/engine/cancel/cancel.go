// Package cancel defines the optional engine capability for interrupting the
// statement a session is running without giving up the session's connection
// or its open transaction. It follows the same optional-capability pattern as
// internal/engine/transaction and internal/engine/cursor.
package cancel

import (
	"context"
	"time"
)

// StatementCanceler is implemented by drivers that, when the context of a
// running statement is done, interrupt only that statement on the target and
// leave the connection and any open transaction usable (subject to the
// engine's own rules about what a failed statement does to a transaction; the
// session layer wraps manual-mode statements in savepoints for that reason).
//
// A driver without this capability reacts to a done context in a
// driver-specific way that may close the physical connection or leave the
// statement running on the target, so callers must treat such a session's
// state as unknown after a cancellation.
type StatementCanceler interface {
	// StatementContext derives the context one statement must run under from
	// ctx. Cancelling ctx interrupts the statement, also while its rows are
	// being read. release must be called exactly once, after the statement and
	// the reading of its result have finished and before the next statement on
	// the same connection starts. When ctx is done, release reports whether the
	// target is known to have stopped the statement.
	StatementContext(ctx context.Context) (stmtCtx context.Context, release func() (stopped bool))
}

// Passthrough returns ctx unchanged and a release that always reports a
// confirmed stop, for statements that cannot be interrupted or whose driver
// returns only after the target has stopped them.
func Passthrough(ctx context.Context) (context.Context, func() bool) {
	return ctx, func() bool { return true }
}

// Watch calls interrupt when ctx is done and repeats it every interval until
// the returned release is called, because an interrupt that reaches the target
// just before the statement does has no effect. An interrupt that fails is not
// repeated, and release then reports that the stop is not confirmed. release
// waits for a running interrupt, so none can hit a later statement.
func Watch(ctx context.Context, interval time.Duration, interrupt func() error) (release func() bool) {
	stop := make(chan struct{})
	done := make(chan struct{})
	stopped := true
	go func() {
		defer close(done)
		select {
		case <-stop:
			return
		case <-ctx.Done():
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if err := interrupt(); err != nil {
				stopped = false
				return
			}
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
		}
	}()
	return func() bool {
		close(stop)
		<-done
		return stopped
	}
}
