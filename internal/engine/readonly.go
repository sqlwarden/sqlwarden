package engine

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
)

// rollbackTimeout bounds how long a target that no longer answers can hold up the
// end of a read-only transaction. A driver that ignores its context can take longer.
const rollbackTimeout = 5 * time.Second

// ErrReadOnlyUnsupported means the engine does not support read-only mode for this action.
var ErrReadOnlyUnsupported = errors.New("read-only execution is not supported for this action")

// ErrReadOnlyTransactionOpen refuses to share a manual transaction with a read-only action.
var ErrReadOnlyTransactionOpen = errors.New("cannot start a read-only action inside an open transaction")

// ErrReadOnlyViolation means the engine or database refused a change in read-only mode.
var ErrReadOnlyViolation = errors.New("a change was refused in read-only mode")

// ErrStatementProtection marks a failure setting up or cleaning up safeguards around a statement.
var ErrStatementProtection = errors.New("statement protection failed")

// ReadOnlyDriver supplies a runner for one statement outside a manual transaction.
// An engine whose database has no read-only mode only checks the statement and
// rolls back an ordinary transaction, which does not stop every change.
type ReadOnlyDriver interface {
	// ReadOnly refuses an open transaction without changing it.
	ReadOnly() (ReadOnlyQueries, error)
}

// ReadOnlyQueries runs one statement under the engine's read-only protections.
// A cursor owns the transaction until it ends. Neither path commits.
type ReadOnlyQueries interface {
	cursor.QueryCursorDriver
	// QueryWithOptions buffers the result within opts and ends the transaction.
	QueryWithOptions(context.Context, string, cursor.ScanOptions, ...any) (*result.ResultSet, error)
}

// ReadOnlyPlanner can return a bounded estimated plan without executing the read.
type ReadOnlyPlanner interface {
	ReadOnlyDriver
	// CheckPlainPlan validates a single bare read without opening a connection.
	CheckPlainPlan(context.Context, string) error
	// QueryPlainPlan repeats the check and owns the read-only protections and
	// cleanup. It returns no rows on error and reports ErrPlanStopUnconfirmed
	// when the target may still be running the statement.
	QueryPlainPlan(context.Context, string, cursor.ScanOptions) (*result.ResultSet, error)
}

// ErrPlanStopUnconfirmed means the plan request may still be running on the target.
var ErrPlanStopUnconfirmed = errors.New("plan stop not confirmed by the target")

// SQLReadOnly runs a prepared statement with the engine's read-only protections.
type SQLReadOnly struct {
	// Classifier excludes transaction control and statements with implicit commits.
	Classifier classifier.Classifier
	// BeginTx must use the connection chosen for statement cancellation.
	BeginTx func(context.Context, *sql.TxOptions) (*sql.Tx, error)
	// PrepareReadOnly replaces BeginTx for drivers that need a cancellable
	// rollback. On success the caller must finish after closing the rows.
	PrepareReadOnly func(context.Context, string) (stmt *sql.Stmt, finish func() error, err error)
	// IsViolation, when set, identifies a refusal from the target, including during Fetch.
	IsViolation func(error) bool
}

func (q SQLReadOnly) mapError(err error) error {
	if err != nil && q.IsViolation != nil && q.IsViolation(err) {
		return ErrReadOnlyViolation
	}
	return err
}

// begin starts a transaction that ctx can end only while it starts. After that
// only the statement reacts to ctx: an automatic rollback could race the driver's
// interrupt and release its connection too early.
func (q SQLReadOnly) begin(ctx context.Context) (tx *sql.Tx, rollback func() error, err error) {
	txCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	detach := context.AfterFunc(ctx, cancel)
	tx, err = q.BeginTx(txCtx, &sql.TxOptions{ReadOnly: true})
	detach()
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return tx, func() error {
		defer cancel()
		defer time.AfterFunc(rollbackTimeout, cancel).Stop()
		return tx.Rollback()
	}, nil
}

func (q SQLReadOnly) prepare(ctx context.Context, query string) (*sql.Stmt, func() error, error) {
	if q.PrepareReadOnly != nil {
		stmt, finish, err := q.PrepareReadOnly(ctx, query)
		return stmt, finish, q.mapError(err)
	}
	tx, rollback, err := q.begin(ctx)
	if err != nil {
		return nil, nil, errors.Join(ErrStatementProtection, err)
	}
	// SQLWarden runs SQL written by its users; open admits only a single read.
	// codeql[go/sql-injection]
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		_ = rollback()
		return nil, nil, q.mapError(err)
	}
	return stmt, rollback, nil
}

func (q SQLReadOnly) open(ctx context.Context, req cursor.QueryRequest) (*sql.Rows, func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	classification, err := q.Classifier.Classify(ctx, classifier.Request{SQL: req.SQL})
	if err != nil {
		return nil, nil, err
	}
	if classification.Kind != classifier.KindDQL {
		return nil, nil, ErrReadOnlyUnsupported
	}
	// Drivers without server-side preparation must reject scripts themselves.
	stmt, rollback, err := q.prepare(ctx, req.SQL)
	if err != nil {
		return nil, nil, err
	}
	rows, err := stmt.QueryContext(ctx, req.Args...)
	if err != nil {
		_ = rollback()
		return nil, nil, q.mapError(err)
	}
	return rows, rollback, nil
}

// QueryWithOptions implements [ReadOnlyQueries].
func (q SQLReadOnly) QueryWithOptions(ctx context.Context, query string, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	rows, rollback, err := q.open(ctx, cursor.QueryRequest{SQL: query, Args: args})
	if err != nil {
		return nil, err
	}
	rs, err := cursor.ScanRows(rows, opts)
	rollbackErr := rollback()
	if err != nil {
		return nil, q.mapError(err)
	}
	if rollbackErr != nil {
		return nil, errors.Join(ErrStatementProtection, rollbackErr)
	}
	return rs, nil
}

// StartQuery implements [cursor.QueryCursorDriver].
func (q SQLReadOnly) StartQuery(ctx context.Context, req cursor.QueryRequest) (cursor.QueryCursor, error) {
	rows, rollback, err := q.open(ctx, req)
	if err != nil {
		return nil, err
	}
	c, err := cursor.NewSQLRowsCursorClosing(rows, func(rows *sql.Rows) error {
		closeErr := rows.Close()
		rollbackErr := rollback()
		if closeErr != nil {
			return q.mapError(closeErr)
		}
		if rollbackErr != nil {
			return errors.Join(ErrStatementProtection, rollbackErr)
		}
		return nil
	})
	if err != nil {
		_ = rollback()
		return nil, q.mapError(err)
	}
	return readOnlyCursor{c, q}, nil
}

type readOnlyCursor struct {
	cursor.QueryCursor
	query SQLReadOnly
}

// Fetch implements [cursor.QueryCursor].
func (c readOnlyCursor) Fetch(ctx context.Context, opts cursor.ScanOptions) (*result.ResultSet, cursor.QueryCursorState, error) {
	rs, state, err := c.QueryCursor.Fetch(ctx, opts)
	if err != nil {
		_ = c.Close()
	}
	return rs, state, c.query.mapError(err)
}
