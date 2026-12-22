// Package cursor is the database/sql layer for streaming query results: the
// QueryCursor interface for forward-only, page-at-a-time reads, its default
// database/sql-backed implementation (SQLRowsCursor), and the shared row-scanning
// helpers (ScanRows, NormalizeValue) every engine uses to turn driver rows into a
// normalized result.ResultSet. An engine opts into server-side cursors by
// implementing QueryCursorDriver.
package cursor

import (
	"context"

	"github.com/sqlwarden/internal/engine/result"
)

// QueryRequest is a single SQL statement plus positional arguments to open a
// streaming cursor for.
type QueryRequest struct {
	SQL  string
	Args []any
}

// QueryCursorState is the per-page progress reported by a cursor Fetch.
type QueryCursorState struct {
	Exhausted     bool
	RowsReturned  int
	BytesReturned int64
}

// QueryCursor is a forward-only, page-at-a-time result stream. SQLRowsCursor is
// the default database/sql-backed implementation.
type QueryCursor interface {
	// Columns returns the columns of the result.
	Columns() []result.Column
	// Fetch returns the next rows within opts. The state reports when no rows
	// are left.
	Fetch(ctx context.Context, opts ScanOptions) (*result.ResultSet, QueryCursorState, error)
	// Close releases the rows. Closing twice is not an error.
	Close() error
}

// QueryCursorDriver is the optional interface a driver implements to open
// server-side cursors. Capability discovery type-asserts against it.
type QueryCursorDriver interface {
	// StartQuery runs the statement and returns its cursor, which the caller
	// must close. The context must stay valid for the life of the cursor.
	StartQuery(ctx context.Context, req QueryRequest) (QueryCursor, error)
}

// ResultLimitDriver lets callers apply policy limits per operation instead of
// freezing them when a long-lived target connection is opened.
type ResultLimitDriver interface {
	// QueryWithOptions is Driver.Query with the limits in opts.
	QueryWithOptions(ctx context.Context, query string, opts ScanOptions, args ...any) (*result.ResultSet, error)
	// ExecuteWithOptions is Driver.Execute with the limits in opts. A driver
	// that never returns rows from Execute ignores them.
	ExecuteWithOptions(ctx context.Context, query string, opts ScanOptions, args ...any) (*result.ResultSet, error)
}
