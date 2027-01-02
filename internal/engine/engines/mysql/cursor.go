package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"

	mysqlconfig "github.com/go-sql-driver/mysql"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
)

// Only the registered engine opts in. Compatible engines embed Driver.
type registeredDriver struct{ Driver }

// ReadOnly implements [engine.ReadOnlyDriver].
func (d *registeredDriver) ReadOnly() (engine.ReadOnlyQueries, error) {
	return ReadOnlyQueries(&d.Driver)
}

// ReadOnlyQueries runs agent actions in read-only transactions and refuses an open transaction.
func ReadOnlyQueries(d *Driver) (engine.ReadOnlyQueries, error) {
	if d.InTransaction() {
		return nil, engine.ErrReadOnlyTransactionOpen
	}
	return engine.SQLReadOnly{Classifier: d, PrepareReadOnly: d.prepareReadOnly, IsViolation: func(err error) bool {
		var target *mysqlconfig.MySQLError
		return errors.As(err, &target) && (target.Number == 1792 || string(target.SQLState[:]) == "25006")
	}}, nil
}

func (d *Driver) prepareReadOnly(ctx context.Context, query string) (*sql.Stmt, func() error, error) {
	return d.PrepareAgentAction(ctx, query, true)
}

// PrepareAgentAction starts a transaction on the connection chosen for cancellation.
// On success the caller must close the rows and call finish to roll back.
// Without readOnly, only the caller's statement checks restrict changes.
//
// mysqlTx.Rollback ignores the transaction context. Run both commands on
// one connection so ROLLBACK itself has a deadline, even without a cancel.
func (d *Driver) PrepareAgentAction(ctx context.Context, query string, readOnly bool) (*sql.Stmt, func() error, error) {
	conn, pinned := ctx.Value(pinnedConnKey{}).(*sql.Conn)
	if d.pinned != nil {
		conn, pinned = d.pinned, true
	}
	if !pinned {
		var err error
		conn, err = d.db.Conn(ctx)
		if err != nil {
			return nil, nil, errors.Join(engine.ErrStatementProtection, err)
		}
	}
	start := "START TRANSACTION"
	if readOnly {
		start += " READ ONLY"
	}
	if _, err := conn.ExecContext(ctx, start); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return nil, nil, errors.Join(engine.ErrStatementProtection, err)
	}
	stmt, err := conn.PrepareContext(ctx, query)
	finish := func() error {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), killTimeout)
		defer cancel()
		_, err := conn.ExecContext(rollbackCtx, "ROLLBACK")
		if err != nil {
			// Never return a connection with an unknown transaction to the pool.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		if stmt != nil {
			_ = stmt.Close()
		}
		if !pinned {
			_ = conn.Close()
		}
		return err
	}
	if err != nil {
		_ = finish()
		return nil, nil, err
	}
	return stmt, finish, nil
}

var _ cursor.QueryCursorDriver = (*Driver)(nil)

// StartQuery implements [cursor.QueryCursorDriver].
func (d *Driver) StartQuery(ctx context.Context, req cursor.QueryRequest) (cursor.QueryCursor, error) {
	// SQL is intentionally user-authored editor input and is permission-gated by the web layer.
	// codeql[go/sql-injection]
	rows, err := d.conn(ctx).QueryContext(ctx, req.SQL, req.Args...)
	if err != nil {
		return nil, fmt.Errorf("mysql: start query: %w", err)
	}
	cursor, err := cursor.NewSQLRowsCursor(rows)
	if err != nil {
		return nil, fmt.Errorf("mysql: start query cursor: %w", err)
	}
	return cursor, nil
}
