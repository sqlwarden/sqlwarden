package sqlserver

import (
	"context"
	"database/sql"
	"fmt"
	"net"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/result"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
)

// Driver is the SQL Server engine.Driver implementation.
type Driver struct {
	db         *sql.DB
	pinned     *sql.Conn
	currentTx  *sql.Tx
	native     bool
	manualPool func() (*sql.DB, *manualTransport)
	manual     *manualTransport
	manualTxID int64
	// xactAbort reports whether XACT_ABORT was on at the last savepoint of
	// currentTx.
	xactAbort    bool
	scanOptions  cursor.ScanOptions
	defaultScope metadata.ScopePath
}

// DB returns the underlying connection pool. Catalog/DDL introspection always
// runs directly against it (never through an open transaction).
func (d *Driver) DB() *sql.DB {
	return d.db
}

type execer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (d *Driver) conn() execer {
	if d.currentTx != nil {
		return d.currentTx
	}
	if d.pinned != nil {
		return d.pinned
	}
	return d.db
}

// Connect implements [engine.Driver].
func (d *Driver) Connect(ctx context.Context, cfg engine.ConnectionConfig) error {
	params, err := msdsn.Parse(cfg.DSN)
	if err != nil {
		return fmt.Errorf("sqlserver: parse dsn: %w", err)
	}
	if selectedDatabase := cfg.DefaultScope.Name("database"); selectedDatabase != "" {
		params.Database = selectedDatabase
	}
	tlsCfg, err := cfg.TLS.Build()
	if err != nil {
		return fmt.Errorf("sqlserver: tls config: %w", err)
	}
	if tlsCfg != nil {
		if tlsCfg.ServerName == "" {
			tlsCfg.ServerName = params.Host
		}
		params.Encryption = msdsn.EncryptionRequired
		params.TLSConfig = tlsCfg
	}

	if cfg.Native {
		params.LogFlags = 0
	}
	inner := mssql.NewConnectorConfig(params)
	if cfg.SSHDialer != nil {
		inner.Dialer = sshDialer(cfg.SSHDialer)
	}

	db := sql.OpenDB(connector{Connector: inner})
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return fmt.Errorf("sqlserver: ping: %w", err)
	}
	d.db, d.native = db, cfg.Native
	if cfg.SSHDialer == nil {
		d.manualPool = func() (*sql.DB, *manualTransport) { return newManualPool(params) }
	}
	d.scanOptions = cursor.ScanOptions{MaxRows: cfg.MaxResultRows, MaxBytes: cfg.MaxResultBytes}
	d.defaultScope = cfg.DefaultScope
	return nil
}

// sshDialer adapts SQLWarden's dial-func SSH tunnel signature to
// go-mssqldb's mssql.Dialer interface.
type sshDialer func(ctx context.Context, network, addr string) (net.Conn, error)

// DialContext dials addr through the tunnel.
func (f sshDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}

// Ping implements [engine.Driver].
func (d *Driver) Ping(ctx context.Context) error {
	return d.db.PingContext(ctx)
}

// Close implements [engine.Driver].
func (d *Driver) Close() error {
	if d.manual != nil {
		d.discardManual()
	}
	if d.native && d.pinned != nil {
		// Discard rather than returning a connection with native state to the pool.
		_ = d.db.Close()
		return d.pinned.Close()
	}
	if d.pinned != nil {
		_ = d.pinned.Close()
	}
	return d.db.Close()
}

// Query implements [engine.Driver].
func (d *Driver) Query(ctx context.Context, query string, args ...any) (*result.ResultSet, error) {
	return d.QueryWithOptions(ctx, query, d.scanOptions, args...)
}

// QueryWithOptions implements [cursor.ResultLimitDriver].
func (d *Driver) QueryWithOptions(ctx context.Context, query string, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	// SQL is intentionally user-authored editor input and is permission-gated by the web layer.
	// codeql[go/sql-injection]
	rows, err := d.conn().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("sqlserver: query: %w", err)
	}
	rs, err := cursor.ScanRowsClosing(rows, opts, d.rowsCloser(ctx, query))
	if err == nil {
		err = d.verifyManualOpen(ctx)
	}
	return rs, err
}

// Execute implements [engine.Driver]. It reports only the affected row count.
func (d *Driver) Execute(ctx context.Context, query string, args ...any) (*result.ResultSet, error) {
	return d.ExecuteWithOptions(ctx, query, d.scanOptions, args...)
}

// ExecuteWithOptions implements [cursor.ResultLimitDriver]. It ignores the
// limits and reports only the affected row count. Use QueryWithOptions for a
// statement that returns rows.
func (d *Driver) ExecuteWithOptions(ctx context.Context, query string, _ cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	// SQL is intentionally user-authored editor input and is permission-gated by the web layer.
	// codeql[go/sql-injection]
	execResult, err := d.conn().ExecContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("sqlserver: execute: %w", err)
	}
	if err := d.verifyManualOpen(ctx); err != nil {
		return nil, err
	}
	rowsAffected, err := execResult.RowsAffected()
	if err != nil {
		return &result.ResultSet{}, nil
	}
	return result.NewExecutionResult(rowsAffected), nil
}

// Dialect implements [engine.Driver].
func (d *Driver) Dialect() engine.Dialect {
	return engine.DialectSQLServer
}
