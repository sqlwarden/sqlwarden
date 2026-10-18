package sqlite

import (
	"context"

	"github.com/sqlwarden/internal/engine/cancel"
)

var _ cancel.StatementCanceler = (*sqliteDriver)(nil)

// StatementContext returns ctx unchanged: modernc.org/sqlite calls
// sqlite3_interrupt when a statement's context is done and keeps the
// connection. SQLite itself decides what an interrupt does to an explicit
// transaction: an interrupted read only aborts the statement, while an
// interrupted INSERT, UPDATE or DELETE rolls the whole transaction back.
func (d *sqliteDriver) StatementContext(ctx context.Context) (context.Context, func()) {
	return cancel.Passthrough(ctx)
}
