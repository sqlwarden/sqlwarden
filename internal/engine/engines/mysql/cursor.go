package mysql

import (
	"context"
	"database/sql"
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
	if d.InTransaction() {
		return nil, engine.ErrReadOnlyTransactionOpen
	}
	return engine.SQLReadOnly{Classifier: d, BeginTx: func(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
		if conn, ok := ctx.Value(pinnedConnKey{}).(*sql.Conn); ok {
			return conn.BeginTx(ctx, opts)
		}
		return d.db.BeginTx(ctx, opts)
	}, IsViolation: func(err error) bool {
		var target *mysqlconfig.MySQLError
		return errors.As(err, &target) && (target.Number == 1792 || string(target.SQLState[:]) == "25006")
	}}, nil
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
