package mysql

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"time"

	mysqlconfig "github.com/go-sql-driver/mysql"
)

// PinDedicatedSession pins a connection on a dedicated direct TCP transport
// until Close and disposes of the original pool. dial controls that transport.
// The dedicated connection never enables batches.
func PinDedicatedSession(ctx context.Context, d *Driver, dial func(context.Context, string, string) (net.Conn, error)) error {
	if d.db == nil || d.native || d.pinned != nil || d.currentTx != nil || d.netName != "" {
		return errNotAutoCommit
	}
	cfg, err := mysqlconfig.ParseDSN(d.dsn)
	if err != nil {
		return err
	}
	if cfg.Net != "tcp" {
		return errors.New("mysql: dedicated session requires a direct TCP endpoint")
	}
	cfg.DialFunc = dial
	cfg.MultiStatements, cfg.AllowAllFiles = false, false
	// Closing a healthy connection sends COM_QUIT without a context.
	if cfg.WriteTimeout == 0 || cfg.WriteTimeout > 5*time.Second {
		cfg.WriteTimeout = 5 * time.Second
	}
	connector, err := mysqlconfig.NewConnector(cfg)
	if err != nil {
		return err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	c, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return err
	}
	_ = d.db.Close()
	d.db, d.pinned = db, c
	return nil
}

// ProbePinnedSession runs a fixed engine-owned state query on the active
// transaction or its pinned connection, without ever using the pool.
func ProbePinnedSession(ctx context.Context, d *Driver, query string, dest ...any) error {
	if d.currentTx != nil {
		return d.currentTx.QueryRowContext(ctx, query).Scan(dest...)
	}
	if d.pinned == nil {
		return errNotAutoCommit
	}
	return d.pinned.QueryRowContext(ctx, query).Scan(dest...)
}
