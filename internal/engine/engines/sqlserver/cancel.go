package sqlserver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"sync/atomic"
	"time"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/classifier"
)

var _ cancel.StatementCanceler = (*Driver)(nil)

// cancelAnswerTimeout bounds how long a cancelled statement may keep its
// connection while the server does not answer. Past it the connection is
// closed, and any transaction on it is lost.
const cancelAnswerTimeout = 5 * time.Second

type stopOutcomeKey struct{}

// stopOutcome records whether a cancelled statement lost its connection before
// the server answered.
type stopOutcome struct {
	unanswered atomic.Bool
}

// StatementContext relies on go-mssqldb, which sends an attention when a
// context is done. The attention aborts only the running request, and the
// driver reads up to its confirmation, so it cannot hit a later statement. The
// returned context carries the outcome back, because database/sql replaces the
// driver's error with the context's.
//
// The returned context is cancelled separately from ctx for two reasons.
// go-mssqldb discards its connection when a context ends by its deadline. And
// while XACT_ABORT is on, an attention rolls back the whole transaction, so a
// cancel.Gently cause is not passed on, and the statement runs to its end.
func (d *Driver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	if ctx.Done() == nil {
		return cancel.Passthrough(ctx)
	}
	if d.manual != nil {
		// An interrupted managed action must not leave a committable session.
		return ctx, d.manual.watch(ctx)
	}
	outcome := &stopOutcome{}
	stmtCtx, cancelStmt := context.WithCancelCause(context.WithValue(context.WithoutCancel(ctx), stopOutcomeKey{}, outcome))
	abortsTx := d.stopAbortsTx()
	released := make(chan struct{})
	unwatch := context.AfterFunc(ctx, func() {
		if !abortsTx || awaitGentle(ctx, released) {
			cancelStmt(context.Cause(ctx))
		}
	})
	return stmtCtx, func() bool {
		close(released)
		unwatch()
		cancelStmt(nil)
		return !outcome.unanswered.Load()
	}
}

// awaitGentle waits until a statement may be ended at the cost of its
// transaction, which is at once unless ctx has a cancel.Gently cause. It
// reports false when the statement is released first.
func awaitGentle(ctx context.Context, released <-chan struct{}) bool {
	until, gentle := cancel.Gentle(ctx)
	if !gentle {
		return true
	}
	select {
	case <-until:
		return true
	case <-released:
		return false
	}
}

// stopAbortsTx reports whether stopping a statement now rolls back the open
// transaction.
func (d *Driver) stopAbortsTx() bool {
	return d.currentTx != nil && d.xactAbort
}

// rowsCloser returns how to close the rows of query. go-mssqldb stops the
// request when its rows are closed early, which undoes a write that returns
// rows and, while XACT_ABORT is on, the open transaction. In both cases the
// rest is read first, unless ctx is done.
func (d *Driver) rowsCloser(ctx context.Context, query string) func(*sql.Rows) error {
	abortsTx := d.stopAbortsTx()
	return func(rows *sql.Rows) error {
		if _, err := rows.Columns(); err != nil {
			return nil // already closed after the last row
		}
		if !abortsTx && d.onlyReads(query) {
			return rows.Close()
		}
		for more := true; more; more = rows.NextResultSet() {
			for rows.Next() {
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		return rows.Close()
	}
}

// onlyReads reports whether query changes nothing.
func (d *Driver) onlyReads(query string) bool {
	classified, err := d.Classify(context.Background(), classifier.Request{SQL: query})
	return err == nil && classified.Kind == classifier.KindDQL
}

// connector opens connections whose statements give up when the server does not
// answer a cancel. go-mssqldb itself waits for the answer without a limit.
type connector struct {
	*mssql.Connector
	abort func() // optional socket-only abort, safe alongside driver I/O
}

// Connect implements [driver.Connector].
func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	opened, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	inner, ok := opened.(*mssql.Conn)
	if !ok {
		return opened, nil
	}
	return &conn{Conn: inner, abort: c.abort}, nil
}

type conn struct {
	*mssql.Conn
	abort func()
	// lost is set when the state of the connection is unknown. go-mssqldb does
	// not mark its connection as bad when closing rows fails.
	lost atomic.Bool
}

// PrepareContext implements [driver.ConnPrepareContext].
func (c *conn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if c.lost.Load() {
		return nil, driver.ErrBadConn
	}
	prepared, err := c.Conn.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	inner, ok := prepared.(*mssql.Stmt)
	if !ok {
		return prepared, nil
	}
	return &stmt{Stmt: inner, conn: c}, nil
}

// ResetSession implements [driver.SessionResetter].
func (c *conn) ResetSession(ctx context.Context) error {
	if c.lost.Load() {
		return driver.ErrBadConn
	}
	return c.Conn.ResetSession(ctx)
}

// IsValid implements [driver.Validator].
func (c *conn) IsValid() bool {
	return !c.lost.Load() && c.Conn.IsValid()
}

// watch closes the connection when the server does not answer in time after ctx
// is done. After a cancel.Gently cause the time starts when the transaction may
// be lost. The returned function must be called once, with any error of closing
// the rows, after the driver is done with the statement.
func (c *conn) watch(ctx context.Context) func(closeErr error) {
	released := make(chan struct{})
	finished := make(chan struct{})
	unwatch := context.AfterFunc(ctx, func() {
		defer close(finished)
		if !awaitGentle(ctx, released) {
			return
		}
		timeout := time.NewTimer(cancelAnswerTimeout)
		defer timeout.Stop()
		select {
		case <-released:
		case <-timeout.C:
			c.lost.Store(true)
			if c.abort != nil {
				c.abort()
			} else {
				_ = c.Close()
			}
		}
	})
	return func(closeErr error) {
		close(released)
		if !unwatch() {
			<-finished
		}
		if closeErr != nil {
			c.lost.Store(true)
		}
		if outcome, ok := ctx.Value(stopOutcomeKey{}).(*stopOutcome); ok && !c.IsValid() {
			outcome.unanswered.Store(true)
		}
	}
}

type stmt struct {
	*mssql.Stmt
	conn *conn
}

// ExecContext implements [driver.StmtExecContext].
func (s *stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	release := s.conn.watch(ctx)
	defer release(nil)
	return s.Stmt.ExecContext(ctx, args)
}

// QueryContext implements [driver.StmtQueryContext].
func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	release := s.conn.watch(ctx)
	opened, err := s.Stmt.QueryContext(ctx, args)
	if err != nil {
		release(nil)
		return nil, err
	}
	switch inner := opened.(type) {
	case *mssql.Rows:
		return &rows{sqlServerRows: inner, release: release}, nil
	case *mssql.Rowsq:
		return &rows{sqlServerRows: inner, release: release}, nil
	default:
		release(nil)
		return opened, nil
	}
}

type sqlServerRows interface {
	driver.RowsNextResultSet
	driver.RowsColumnTypeDatabaseTypeName
	driver.RowsColumnTypeLength
	driver.RowsColumnTypeNullable
	driver.RowsColumnTypePrecisionScale
	driver.RowsColumnTypeScanType
}

type rows struct {
	sqlServerRows
	release func(closeErr error)
}

// Close implements [driver.Rows]. It returns after the server has finished or
// stopped the request.
func (r *rows) Close() error {
	err := r.sqlServerRows.Close()
	r.release(err)
	return err
}
