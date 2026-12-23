package sqlserver

import (
	"context"
	"fmt"

	"github.com/sqlwarden/internal/engine/cursor"
)

var _ cursor.QueryCursorDriver = (*Driver)(nil)

// StartQuery implements [cursor.QueryCursorDriver].
func (d *Driver) StartQuery(ctx context.Context, req cursor.QueryRequest) (cursor.QueryCursor, error) {
	// SQL is intentionally user-authored editor input and is permission-gated by the web layer.
	// codeql[go/sql-injection]
	rows, err := d.conn().QueryContext(ctx, req.SQL, req.Args...)
	if err != nil {
		return nil, fmt.Errorf("sqlserver: start query: %w", err)
	}
	c, err := cursor.NewSQLRowsCursorClosing(rows, d.rowsCloser(ctx, req.SQL))
	if err != nil {
		return nil, fmt.Errorf("sqlserver: start query cursor: %w", err)
	}
	return c, nil
}
