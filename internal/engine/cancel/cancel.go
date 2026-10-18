// Package cancel defines the optional engine capability for interrupting the
// statement a session is running without giving up the session's connection
// or its open transaction. It follows the same optional-capability pattern as
// internal/engine/transaction and internal/engine/cursor.
package cancel

import "context"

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
	// ctx. Cancelling ctx interrupts the statement. release must be called
	// once the statement and the reading of its result have finished, and
	// before the next statement on the same connection starts.
	StatementContext(ctx context.Context) (stmtCtx context.Context, release func())
}

// noop is the release func for drivers whose native context handling is
// already statement-scoped.
func noop() {}

// Passthrough returns ctx unchanged with a no-op release, for drivers whose
// own context handling already interrupts only the running statement.
func Passthrough(ctx context.Context) (context.Context, func()) {
	return ctx, noop
}
