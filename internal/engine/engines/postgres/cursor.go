package postgres

import (
	"context"
	"fmt"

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
	begin := d.db.BeginTx
	if d.pinned != nil {
		begin = d.pinned.BeginTx
	}
	return engine.SQLReadOnly{Classifier: d, BeginTx: begin, IsViolation: func(err error) bool {
		code, _ := d.ErrorCode(err)
		return code == "25006"
	}}, nil
}

var _ cursor.QueryCursorDriver = (*Driver)(nil)

// StartQuery implements [cursor.QueryCursorDriver].
func (d *Driver) StartQuery(ctx context.Context, req cursor.QueryRequest) (cursor.QueryCursor, error) {
	// SQL is intentionally user-authored editor input and is permission-gated by the web layer.
	// codeql[go/sql-injection]
	rows, err := d.conn().QueryContext(ctx, req.SQL, req.Args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: start query: %w", err)
	}
	cursor, err := cursor.NewSQLRowsCursor(rows)
	if err != nil {
		return nil, fmt.Errorf("postgres: start query cursor: %w", err)
	}
	return cursor, nil
}
