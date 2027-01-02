package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/parser"
	"github.com/sqlwarden/internal/engine/transaction"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var _ transaction.ReadOnlySession = (*sqliteDriver)(nil)

// PinAgent implements [transaction.ReadOnlySession].
func (d *sqliteDriver) PinAgent(ctx context.Context) error {
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	d.pinned = conn
	return nil
}

// ReleaseLocks implements [transaction.ReadOnlySession]. SQLite frees the locks
// of a read with its statement. The probe fails when resetting query_only
// discarded the connection, so that the session ends.
func (d *sqliteDriver) ReleaseLocks(ctx context.Context) error {
	_, err := d.pinned.ExecContext(ctx, "SELECT 1")
	return err
}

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
	if parser.HasExtraAgentDelimiter(query) || sqliteHasNUL(query) {
		return nil, nil, engine.ErrReadOnlyUnsupported
	}
	conn, pinned := ctx.Value(pinnedConnKey{}).(*sql.Conn)
	if !pinned && d.pinned != nil {
		conn, pinned = d.pinned, true
	}
	if !pinned {
		var err error
		conn, err = d.db.Conn(ctx)
		if err != nil {
			return nil, nil, errors.Join(engine.ErrStatementProtection, err)
		}
	}
	var stmt *sql.Stmt
	finish := func() error {
		if stmt != nil {
			_ = stmt.Close()
		}
		if stop, ok := ctx.Value(stopInterruptKey{}).(func() bool); ok {
			stop()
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
	if err != nil {
		err = errors.Join(engine.ErrStatementProtection, err)
	} else {
		stmt, err = conn.PrepareContext(ctx, query)
	}
	if err != nil {
		_ = finish()
		return nil, nil, err
	}
	return stmt, finish, nil
}
