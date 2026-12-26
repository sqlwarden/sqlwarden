// Package cancel defines the optional engine capability for interrupting the
// statement a database session is running without giving up its connection
// or its open transaction. It follows the same optional-capability pattern as
// internal/engine/transaction and internal/engine/cursor.
package cancel

import (
	"context"
	"errors"
	"time"
)

// StatementCanceler is implemented by drivers that, when the context of a
// running statement is done, interrupt only that statement on the target and
// leave the connection and any open transaction usable (subject to the
// engine's own rules about what a failed statement does to a transaction; the
// session layer wraps statements in savepoints in manual commit mode for that
// reason).
//
// A driver without this capability reacts to a done context in a
// driver-specific way that may close the physical connection or leave the
// statement running on the target, so callers must treat such a database
// session's state as unknown after a cancellation.
type StatementCanceler interface {
	// StatementContext derives the context one statement must run under from
	// ctx. Cancelling ctx interrupts the statement, also while its rows are
	// being read. release must be called exactly once, after the statement and
	// the reading of its result have finished and before the next statement on
	// the same connection starts. When ctx is done, release reports whether the
	// target is known to have stopped the statement. A driver whose interrupt
	// can cost the connection or the transaction must first check Gentle.
	StatementContext(ctx context.Context) (stmtCtx context.Context, release func() (stopped bool))
}

// WaitingStatementCancelRisk marks a StatementCanceler whose interrupt can miss
// a waiting statement and cost the connection and its open transaction.
type WaitingStatementCancelRisk interface {
	StatementCanceler
	// CanMissWaitingStatement is a marker only and is never called.
	CanMissWaitingStatement()
}

// Passthrough returns ctx unchanged and a release that always reports a
// confirmed stop, for statements that cannot be interrupted or whose driver
// returns only after the target has stopped them.
func Passthrough(ctx context.Context) (context.Context, func() bool) {
	return ctx, func() bool { return true }
}

// gentleCause is a cancellation cause that asks drivers to keep the connection.
type gentleCause struct {
	error
	until context.Context
}

// Unwrap returns the wrapped cause.
func (c *gentleCause) Unwrap() error { return c.error }

// Gently returns a cause for cancelling the context of a statement whose
// connection is worth more than a quick stop, such as one in a transaction with
// uncommitted changes. Until until is done, the driver must not give up the
// connection or its transaction when it cannot interrupt the statement without
// that: it keeps trying, and the statement may run to its end. The returned
// error matches cause.
func Gently(until context.Context, cause error) error {
	return &gentleCause{error: cause, until: until}
}

// Gentle reports whether ctx was cancelled with a cause from Gently, and
// returns the channel that is closed when the driver may give up the connection
// and its transaction.
func Gentle(ctx context.Context) (until <-chan struct{}, ok bool) {
	var cause *gentleCause
	if !errors.As(context.Cause(ctx), &cause) {
		return nil, false
	}
	return cause.until.Done(), true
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
