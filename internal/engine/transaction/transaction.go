// Package transaction defines the optional engine capability for
// manual-commit transaction control, following the same optional-capability
// pattern as internal/engine/cursor and internal/engine/ddl.
package transaction

import (
	"context"
	"errors"
	"fmt"

	"github.com/sqlwarden/internal/engine/classifier"
)

// ErrNoOpenTransaction is returned by Commit/Rollback/Savepoint operations
// when no transaction is open.
var ErrNoOpenTransaction = errors.New("no open transaction")

// ErrAlreadyEnded is returned by Rollback when the target had ended the
// transaction before the call. If no statement in it could commit, the target
// rolled it back.
var ErrAlreadyEnded = errors.New("transaction already ended on the target")

// Controller is implemented by drivers that support manual-commit
// transactions. A driver without SavepointController still supports manual
// commit mode; it just loses per-statement failure isolation.
type Controller interface {
	// BeginTx starts a transaction that later statements on the driver join.
	BeginTx(ctx context.Context) error
	// Commit commits the transaction, or returns ErrNoOpenTransaction. The
	// transaction is over even when the commit fails.
	Commit(ctx context.Context) error
	// Rollback discards the transaction, or returns ErrNoOpenTransaction. An
	// engine that can tell returns ErrAlreadyEnded.
	Rollback(ctx context.Context) error
	// InTransaction reports whether a transaction is open.
	InTransaction() bool
}

// ReadOnlySession is implemented by drivers that can reuse one pinned
// connection for a series of protected reads. Each read needs its own native
// protection from engine.ReadOnlyDriver. It allows no writable session.
type ReadOnlySession interface {
	// PinAgent reserves a single physical connection until driver close.
	PinAgent(context.Context) error
	// ReleaseLocks clears session locks after a protected read or fails closed.
	ReleaseLocks(context.Context) error
	// ClassifySession rejects unsupported forms for the given manual commit flag.
	ClassifySession(context.Context, string, bool) (classifier.Result, error)
}

// ReadOnlySessionPreflight marks reusable protected reads that require target
// privileges or configuration beyond the normal one-shot read path. PinAgent
// checks those prerequisites before publishing the database session.
type ReadOnlySessionPreflight interface {
	ReadOnlySession
	// RequiresReadOnlySessionPreflight marks support as conditional in discovery.
	RequiresReadOnlySessionPreflight()
}

// AutoCommitSession opts an engine into named writable agent sessions without
// requiring manual transactions, savepoints or protected reads.
type AutoCommitSession interface {
	// PinAutoCommit reserves a physical connection until driver close and checks
	// that it can run statements in auto-commit mode.
	PinAutoCommit(context.Context) error
	// CheckAutoCommit verifies that the pinned connection can be reused in
	// auto-commit mode. It must not commit or repair an unexpected transaction.
	// It also releases session locks that a statement may have acquired.
	CheckAutoCommit(context.Context) error
	// ClassifyAutoCommit admits one supported read, row change or schema change
	// without accessing the target. It rejects transaction and session controls.
	ClassifyAutoCommit(context.Context, string) (classifier.Result, error)
}

// ManualCommitSession opts an engine into named manual-commit agent sessions
// independently of the legacy writable session form. Support is conditional on
// the target preflight in PinManualCommit.
type ManualCommitSession interface {
	SavepointController
	// PinManualCommit verifies that the target can start a managed transaction
	// and reserves its physical connection until the driver closes.
	PinManualCommit(context.Context) error
	// ClassifyManualCommit admits one statement without accessing the target.
	ClassifyManualCommit(context.Context, string) (classifier.Result, error)
}

// Interactive extends ReadOnlySession to legacy writable sessions and manual mode.
type Interactive interface {
	ReadOnlySession
	SavepointController
	// WritableSession does nothing; it marks the driver. Without it a driver with
	// transactions for the editor would qualify through ReadOnlySession alone.
	WritableSession()
}

// TransactionalDDL marks interactive engines that admit some schema changes
// in manual commit mode. ClassifySession decides each statement. An AtomicBatch
// engine without it admits no schema changes in a batch.
type TransactionalDDL interface {
	Interactive
	// TransactionalDDL does nothing; it marks the driver.
	TransactionalDDL()
}

// AtomicBatch opts an engine into delegated batches for statement forms
// whose local table and schema changes participate in the transaction.
type AtomicBatch interface {
	Controller
	// ClassifyBatchEntry returns KindUnknown unless sql is a single change
	// that the engine can roll back. It must not access the target.
	ClassifyBatchEntry(ctx context.Context, sql string) (classifier.Result, error)
}

// SavepointController is implemented by drivers that additionally support
// SAVEPOINT / ROLLBACK TO SAVEPOINT for per-statement failure isolation
// inside an open transaction.
type SavepointController interface {
	Controller
	// Savepoint sets a savepoint in the open transaction. The driver quotes
	// name.
	Savepoint(ctx context.Context, name string) error
	// RollbackToSavepoint undoes everything after the savepoint and keeps the
	// transaction open.
	RollbackToSavepoint(ctx context.Context, name string) error
}

// DDLCommitter is implemented by drivers whose target commits the open
// transaction when a DDL statement runs in it. SQLWarden asks before a cancel
// that would roll changes back, and must not count changes that are already
// committed. That question exists only for a driver without
// cancel.StatementCanceler, so other drivers need not implement it.
type DDLCommitter interface {
	// CommitsOnDDL does nothing; it marks the driver.
	CommitsOnDDL()
}

// NewSavepointName returns a generated, inert savepoint identifier. Callers
// must never derive a savepoint name from user input.
func NewSavepointName(n int) string {
	return fmt.Sprintf("sqlwarden_sp_%d", n)
}
