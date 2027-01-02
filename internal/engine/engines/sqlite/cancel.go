package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"sync"
	"time"

	"github.com/sqlwarden/internal/engine/cancel"
	sqlite3 "modernc.org/sqlite/lib"
)

var _ cancel.StatementCanceler = (*sqliteDriver)(nil)

// interruptInterval is the pause before sqlite3_interrupt is repeated for a
// statement that has not stopped.
const interruptInterval = 50 * time.Millisecond

var errNoHandle = errors.New("sqlite: connection handle unavailable")

type pinnedConnKey struct{}
type stopInterruptKey struct{}

// StatementContext interrupts the statement with sqlite3_interrupt when ctx is
// done. modernc.org/sqlite does the same on its own, but only until the first
// row, so reading the later rows of a slow query would run to the end.
//
// SQLite itself decides what an interrupt does to an explicit transaction: an
// interrupted read only aborts the statement, while an interrupted INSERT,
// UPDATE or DELETE rolls the whole transaction back.
//
// Outside a transaction the statement is pinned to one pooled connection,
// carried by the returned context, so that its handle is known. A reusable
// session always uses its own connection.
func (d *sqliteDriver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	if ctx.Done() == nil {
		return cancel.Passthrough(ctx)
	}
	if d.currentTx != nil {
		return ctx, interruptOnDone(ctx, d.txHandle)
	}
	conn := d.pinned
	if conn == nil {
		var err error
		if conn, err = d.db.Conn(ctx); err != nil {
			if ctx.Err() != nil {
				return cancel.Passthrough(ctx) // the statement cannot start
			}
			return ctx, func() bool { return false }
		}
	}
	// Read-only cleanup must stop interrupts before it can discard the handle.
	release := sync.OnceValue(interruptOnDone(ctx, connHandle(conn)))
	ctx = context.WithValue(ctx, stopInterruptKey{}, release)
	return context.WithValue(ctx, pinnedConnKey{}, conn), func() bool {
		stopped := release()
		if ctx.Err() != nil {
			// The interrupt flag stays set until the next statement starts, and
			// the pool drops a connection that still has it, together with its
			// temporary tables or in-memory database.
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "SELECT 1")
		}
		if conn != d.pinned {
			_ = conn.Close()
		}
		return stopped
	}
}

func interruptOnDone(ctx context.Context, handle uintptr) func() bool {
	return cancel.Watch(ctx, interruptInterval, func() error {
		if handle == 0 {
			return errNoHandle
		}
		sqlite3.Xsqlite3_interrupt(nil, handle)
		return nil
	})
}

// connHandle returns the sqlite3* handle of conn, or 0 when it cannot be read.
// modernc.org/sqlite exports neither the handle nor an interrupt call, so the
// handle is read from its connection type. The handle is valid while conn is
// held, and sqlite3_interrupt may be called from any thread.
func connHandle(conn *sql.Conn) uintptr {
	var handle uintptr
	_ = conn.Raw(func(driverConn any) error {
		value := reflect.ValueOf(driverConn)
		if value.Kind() != reflect.Pointer || value.Elem().Kind() != reflect.Struct {
			return errNoHandle
		}
		if field := value.Elem().FieldByName("db"); field.Kind() == reflect.Uintptr {
			handle = uintptr(field.Uint())
		}
		return nil
	})
	return handle
}
