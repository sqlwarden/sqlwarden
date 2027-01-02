package oracle

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net"
	"net/url"
	"strings"

	go_ora "github.com/sijms/go-ora/v2"
	"github.com/sijms/go-ora/v2/configurations"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/result"
)

// sshDialerAdapter adapts engine.ConnectionConfig.SSHDialer to go-ora's
// configurations.DialerContext so the connection is dialed through the tunnel.
type sshDialerAdapter struct {
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// DialContext dials address through the tunnel.
func (a sshDialerAdapter) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return a.dial(ctx, network, address)
}

var _ configurations.DialerContext = sshDialerAdapter{}

type oracleDriver struct {
	db           *sql.DB
	pinned       *sql.Conn
	manualWire   *wire
	nativeOnly   bool
	nativeUsed   bool
	nativeWire   *wire
	currentTx    *sql.Tx
	txConn       *sql.Conn
	scanOptions  cursor.ScanOptions
	defaultScope metadata.ScopePath
}

// execer is satisfied by both *sql.DB and *sql.Tx, letting every statement
// path resolve through the same accessor whether or not a transaction is open.
type execer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// conn returns what a statement started with ctx must run on: the open
// transaction, the connection StatementContext pinned, or the pool.
func (d *oracleDriver) conn(ctx context.Context) execer {
	if d.currentTx != nil {
		return d.currentTx
	}
	if pinned, ok := ctx.Value(pinnedConnKey{}).(*sql.Conn); ok {
		return pinned
	}
	if d.pinned != nil {
		return d.pinned
	}
	return d.db
}

// schemaConnector wraps a go-ora driver.Connector so that the configured
// default schema is an invariant of every session in the pool: sql.DB opens
// connections lazily and recycles them, so a one-off ALTER SESSION on a single
// connection would leave later connections resolving unqualified names against
// the login user's schema. quotedSchema is empty when no default schema is
// configured, in which case Connect is a passthrough.
type schemaConnector struct {
	inner        driver.Connector
	quotedSchema string
}

// Connect implements [driver.Connector]. A connection whose schema cannot be
// set is closed and reported as an error.
func (c schemaConnector) Connect(ctx context.Context) (driver.Conn, error) {
	var d dialed
	opened, err := c.inner.Connect(context.WithValue(ctx, dialedKey{}, &d))
	if err != nil {
		return nil, err
	}
	conn := newConn(opened, d.wire)
	if c.quotedSchema == "" {
		return conn, nil
	}
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("oracle: connection does not support session initialization")
	}
	// quotedSchema is oracle-quoted and sourced only from validated stored
	// connection config, so punctuation cannot alter the statement.
	// codeql[go/sql-injection]
	if _, err := execer.ExecContext(ctx, `ALTER SESSION SET CURRENT_SCHEMA = `+c.quotedSchema, nil); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("oracle: set current schema: %w", err)
	}
	return conn, nil
}

// Driver implements [driver.Connector].
func (c schemaConnector) Driver() driver.Driver { return c.inner.Driver() }

// ensureOracleSSL forces the tcps protocol on an oracle:// URL by setting
// SSL=true. go-ora only negotiates TLS when the connect string selects it, so
// structured TLS material is inert without this even though WithTLSConfig is
// also set.
func ensureOracleSSL(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	q := u.Query()
	if strings.EqualFold(q.Get("SSL"), "true") {
		return dsn
	}
	q.Set("SSL", "true")
	u.RawQuery = q.Encode()
	return u.String()
}

// buildOracleConnector assembles the go-ora connector, folding in the default
// schema, the structured TLS material, and the direct or SSH tunnel dialer. When
// TLS is configured the connect string is switched to tcps and the *tls.Config
// is handed to go-ora, which uses it verbatim for the handshake. A plain SSH
// tunnel does NOT force tcps/SSL: only TLS material does.
func buildOracleConnector(cfg engine.ConnectionConfig) (driver.Connector, error) {
	dsn := cfg.DSN
	tlsCfg, err := cfg.TLS.Build()
	if err != nil {
		return nil, fmt.Errorf("oracle: tls config: %w", err)
	}
	if tlsCfg != nil {
		dsn = ensureOracleSSL(dsn)
	}
	inner := go_ora.NewConnector(dsn)
	oc, ok := inner.(*go_ora.OracleConnector)
	if !ok {
		return nil, fmt.Errorf("oracle: connector type %T does not accept TLS/dialer config", inner)
	}
	if tlsCfg != nil {
		oc.WithTLSConfig(tlsCfg)
	}
	var dialer configurations.DialerContext = &net.Dialer{Timeout: dialTimeout}
	if cfg.SSHDialer != nil {
		dialer = sshDialerAdapter{dial: cfg.SSHDialer}
	}
	oc.Dialer(wireDialer{dialer})
	connector := schemaConnector{inner: inner}
	if schema := cfg.DefaultScope.Name("schema"); schema != "" {
		connector.quotedSchema = oracleQuoteIdent(schema)
	}
	return connector, nil
}

// Connect implements [engine.Driver].
func (d *oracleDriver) Connect(ctx context.Context, cfg engine.ConnectionConfig) error {
	connector, err := buildOracleConnector(cfg)
	if err != nil {
		return err
	}
	db := sql.OpenDB(connector)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return fmt.Errorf("oracle: ping: %w", err)
	}
	d.db = db
	d.nativeOnly = cfg.Native
	d.scanOptions = cursor.ScanOptions{MaxRows: cfg.MaxResultRows, MaxBytes: cfg.MaxResultBytes}
	d.defaultScope = cfg.DefaultScope
	return nil
}

// Ping implements [engine.Driver].
func (d *oracleDriver) Ping(ctx context.Context) error {
	return d.db.PingContext(ctx)
}

// Close implements [engine.Driver].
func (d *oracleDriver) Close() error {
	if d.manualWire != nil {
		// Transaction cleanup has already run. Do not wait for logoff.
		d.manualWire.giveUp()
	}
	if d.nativeWire != nil {
		// Do not wait for a logoff reply on a disposable connection.
		d.nativeWire.giveUp()
	}
	if d.pinned != nil {
		_ = d.pinned.Close()
	}
	return d.db.Close()
}

// Query implements [engine.Driver].
func (d *oracleDriver) Query(ctx context.Context, query string, args ...any) (*result.ResultSet, error) {
	return d.QueryWithOptions(ctx, query, d.scanOptions, args...)
}

// QueryWithOptions implements [cursor.ResultLimitDriver]. It strips a trailing
// semicolon, which Oracle rejects.
//
// go-ora does not commit after a query in auto-commit mode. The locks of a
// locking read would stay on the pooled connection, so it runs in its own
// transaction, which ends after the rows were read.
func (d *oracleDriver) QueryWithOptions(ctx context.Context, query string, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	// go-ora rejects a trailing statement terminator on a lone statement (ORA-00933);
	// editor-resolved single statements keep their trailing ";", so strip it here
	// rather than relying on every caller to have already done so.
	query = trimTrailingSemicolon(query)
	if d.currentTx != nil || !d.locksRows(query) {
		return queryRows(ctx, d.conn(ctx), query, opts, args...)
	}
	begin := d.db.BeginTx
	if pinned, ok := ctx.Value(pinnedConnKey{}).(*sql.Conn); ok {
		begin = pinned.BeginTx
	}
	tx, err := begin(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("oracle: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rs, err := queryRows(ctx, tx, query, opts, args...)
	stopBreaks(ctx)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("oracle: commit: %w", err)
	}
	return rs, nil
}

func queryRows(ctx context.Context, conn execer, query string, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	// SQL is intentionally user-authored editor input and is permission-gated by the web layer.
	// codeql[go/sql-injection]
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("oracle: query: %w", err)
	}
	return cursor.ScanRows(rows, opts)
}

// Execute implements [engine.Driver]. It reports only the affected row count.
func (d *oracleDriver) Execute(ctx context.Context, query string, args ...any) (*result.ResultSet, error) {
	return d.ExecuteWithOptions(ctx, query, d.scanOptions, args...)
}

// ExecuteWithOptions implements [cursor.ResultLimitDriver]. It ignores the
// limits and reports only the affected row count. Use QueryWithOptions for a
// statement that returns rows.
func (d *oracleDriver) ExecuteWithOptions(ctx context.Context, query string, _ cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	query = trimTrailingSemicolon(query)
	// Explain teardown has its own deadline. A tracked statement already
	// runs on a detached context, so StatementContext passes it through.
	ctx, release := d.StatementContext(ctx)
	defer release()
	// SQL is intentionally user-authored editor input and is permission-gated by the web layer.
	// codeql[go/sql-injection]
	execResult, err := d.conn(ctx).ExecContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("oracle: execute: %w", err)
	}
	rowsAffected, err := execResult.RowsAffected()
	if err != nil {
		return &result.ResultSet{}, nil
	}
	return result.NewExecutionResult(rowsAffected), nil
}

// Dialect implements [engine.Driver].
func (d *oracleDriver) Dialect() engine.Dialect {
	return engine.DialectOracle
}
