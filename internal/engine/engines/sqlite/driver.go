package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/result"

	_ "modernc.org/sqlite"
)

type sqliteDriver struct {
	db           *sql.DB
	currentTx    *sql.Tx
	txConn       *sql.Conn
	txHandle     uintptr
	pinned       *sql.Conn // set by PinAgent and held until Close
	manualAgent  bool
	scanOptions  cursor.ScanOptions
	defaultScope metadata.ScopePath
}

type execer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// conn returns what a statement started with ctx must run on: the open
// transaction, the connection of the session or of StatementContext, or the pool.
func (d *sqliteDriver) conn(ctx context.Context) execer {
	if d.currentTx != nil {
		return d.currentTx
	}
	if d.pinned != nil {
		return d.pinned
	}
	if pinned, ok := ctx.Value(pinnedConnKey{}).(*sql.Conn); ok {
		return pinned
	}
	return d.db
}

// Connect implements [engine.Driver].
func (d *sqliteDriver) Connect(ctx context.Context, cfg engine.ConnectionConfig) error {
	db, err := sql.Open("sqlite", cfg.DSN)
	if err != nil {
		return fmt.Errorf("sqlite: open: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return fmt.Errorf("sqlite: ping: %w", err)
	}
	// Enable WAL mode for better concurrency.
	if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		_ = db.Close()
		return fmt.Errorf("sqlite: WAL mode: %w", err)
	}
	d.db = db
	d.scanOptions = cursor.ScanOptions{MaxRows: cfg.MaxResultRows, MaxBytes: cfg.MaxResultBytes}
	d.defaultScope = cfg.DefaultScope
	return nil
}

// Ping implements [engine.Driver].
func (d *sqliteDriver) Ping(ctx context.Context) error {
	return d.db.PingContext(ctx)
}

// Close implements [engine.Driver].
func (d *sqliteDriver) Close() error {
	var rollback error
	if d.manualAgent && d.InTransaction() {
		rollback = d.Rollback(context.Background())
	}
	if d.pinned != nil {
		_ = d.pinned.Close()
	}
	if rollback != nil {
		return errors.Join(rollback, d.db.Close())
	}
	return d.db.Close()
}

// Query implements [engine.Driver].
func (d *sqliteDriver) Query(ctx context.Context, query string, args ...any) (*result.ResultSet, error) {
	return d.QueryWithOptions(ctx, query, d.scanOptions, args...)
}

// QueryWithOptions implements [cursor.ResultLimitDriver].
func (d *sqliteDriver) QueryWithOptions(ctx context.Context, query string, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	if err := d.checkManualStatement(ctx, query, classifier.KindDQL); err != nil {
		return nil, err
	}
	// SQL is intentionally user-authored editor input and is permission-gated by the web layer.
	// codeql[go/sql-injection]
	rows, err := d.conn(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("sqlite: query: %w", err)
	}
	return cursor.ScanRows(rows, opts)
}

// Execute implements [engine.Driver]. It reports only the affected row count.
func (d *sqliteDriver) Execute(ctx context.Context, query string, args ...any) (*result.ResultSet, error) {
	return d.ExecuteWithOptions(ctx, query, d.scanOptions, args...)
}

// ExecuteWithOptions implements [cursor.ResultLimitDriver]. It ignores the
// limits and reports only the affected row count. Use QueryWithOptions for a
// statement that returns rows.
func (d *sqliteDriver) ExecuteWithOptions(ctx context.Context, query string, _ cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	if err := d.checkManualStatement(ctx, query, classifier.KindDML); err != nil {
		return nil, err
	}
	// SQL is intentionally user-authored editor input and is permission-gated by the web layer.
	// codeql[go/sql-injection]
	execResult, err := d.conn(ctx).ExecContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("sqlite: execute: %w", err)
	}
	rowsAffected, err := execResult.RowsAffected()
	if err != nil {
		return &result.ResultSet{}, nil
	}
	return result.NewExecutionResult(rowsAffected), nil
}

// Dialect implements [engine.Driver].
func (d *sqliteDriver) Dialect() engine.Dialect {
	return engine.DialectSQLite
}
