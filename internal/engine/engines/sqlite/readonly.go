package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"

	"github.com/sqlwarden/internal/engine"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ReadOnly implements [engine.ReadOnlyDriver].
func (d *sqliteDriver) ReadOnly() (engine.ReadOnlyQueries, error) {
	if d.InTransaction() {
		return nil, engine.ErrReadOnlyTransactionOpen
	}
	return engine.SQLReadOnly{Classifier: d, PrepareReadOnly: d.prepareReadOnly, IsViolation: func(err error) bool {
		var target *sqlite.Error
		return errors.As(err, &target) && target.Code()&0xff == sqlite3.SQLITE_READONLY
	}}, nil
}

func sqliteScript(query string) bool {
	return strings.Contains(strings.TrimSuffix(strings.TrimSpace(query), ";"), ";")
}

// sqliteHasNUL reports a NUL byte. SQLite stops reading SQL there, but rqlite/sql
// reads on, so a classification would not describe what SQLite runs.
func sqliteHasNUL(query string) bool {
	return strings.Contains(query, "\x00")
}

func (d *sqliteDriver) prepareReadOnly(ctx context.Context, query string) (*sql.Stmt, func() error, error) {
	// modernc prepares scripts too. A second statement could reset query_only.
	if sqliteScript(query) || sqliteHasNUL(query) {
		return nil, nil, engine.ErrReadOnlyUnsupported
	}
	conn, pinned := ctx.Value(pinnedConnKey{}).(*sql.Conn)
	if !pinned {
		var err error
		conn, err = d.db.Conn(ctx)
		if err != nil {
			return nil, nil, err
		}
	}
	var stmt *sql.Stmt
	finish := func() error {
		if stmt != nil {
			_ = stmt.Close()
		}
		if pinned {
			ctx.Value(stopInterruptKey{}).(func() bool)()
		}
		_, err := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA query_only=OFF")
		if err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		if !pinned {
			_ = conn.Close()
		}
		return err
	}
	_, err := conn.ExecContext(ctx, "PRAGMA query_only=ON")
	if err == nil {
		stmt, err = conn.PrepareContext(ctx, query)
	}
	if err != nil {
		_ = finish()
		return nil, nil, err
	}
	return stmt, finish, nil
}
