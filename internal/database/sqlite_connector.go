package database

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"

	"github.com/uptrace/bun/driver/sqliteshim"
)

// defaultSQLiteBusyTimeoutMS is how long a statement waits for a lock held by
// another process when the DSN does not configure busy_timeout.
const defaultSQLiteBusyTimeoutMS = 5000

// sqliteConnector opens the connections of a SQLite application database.
// foreign_keys and busy_timeout belong to one connection, and database/sql
// replaces connections after a cancelled query and at the pool limits, so they
// are set on each new connection. They are set with statements because the two
// drivers behind sqliteshim spell the equivalent DSN parameters differently.
type sqliteConnector struct {
	dsn string
}

// Connect implements [driver.Connector]. The driver applies the parameters in
// the DSN first. Foreign keys are then enforced whatever the DSN says, and a
// busy_timeout other than 0 from the DSN is kept.
func (c sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Driver().Open(c.dsn)
	if err != nil {
		return nil, err
	}
	if err := configureSQLiteConn(ctx, conn); err != nil {
		return nil, errors.Join(fmt.Errorf("configure SQLite connection: %w", err), conn.Close())
	}
	return conn, nil
}

// Driver implements [driver.Connector].
func (sqliteConnector) Driver() driver.Driver { return sqliteshim.Driver() }

func configureSQLiteConn(ctx context.Context, conn driver.Conn) error {
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		return fmt.Errorf("driver connection %T cannot execute statements", conn)
	}
	if _, err := execer.ExecContext(ctx, "PRAGMA foreign_keys = ON", nil); err != nil {
		return err
	}
	busyTimeout, err := sqliteBusyTimeout(ctx, conn)
	if err != nil || busyTimeout > 0 {
		return err
	}
	_, err = execer.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout = %d", defaultSQLiteBusyTimeoutMS), nil)
	return err
}

func sqliteBusyTimeout(ctx context.Context, conn driver.Conn) (timeout int64, err error) {
	queryer, ok := conn.(driver.QueryerContext)
	if !ok {
		return 0, fmt.Errorf("driver connection %T cannot run queries", conn)
	}
	rows, err := queryer.QueryContext(ctx, "PRAGMA busy_timeout", nil)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	values := make([]driver.Value, len(rows.Columns()))
	if err := rows.Next(values); err != nil {
		return 0, fmt.Errorf("read busy_timeout: %w", err)
	}
	timeout, ok = values[0].(int64)
	if !ok {
		return 0, fmt.Errorf("read busy_timeout: unexpected type %T", values[0])
	}
	return timeout, nil
}
