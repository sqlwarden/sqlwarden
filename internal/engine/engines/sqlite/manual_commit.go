package sqlite

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
	sqlite3 "modernc.org/sqlite/lib"
)

var _ transaction.ManualCommitSession = (*sqliteDriver)(nil)

var errManualState = errors.New("sqlite: managed transaction state could not be verified")

// PinManualCommit implements [transaction.ManualCommitSession].
func (d *sqliteDriver) PinManualCommit(ctx context.Context) error {
	if d.pinned != nil || d.InTransaction() {
		return errManualState
	}
	if err := d.PinAgent(ctx); err != nil {
		return err
	}
	if err := d.checkManualTarget(ctx); err != nil {
		return err
	}
	d.manualAgent = true
	if err := d.BeginTx(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	name := transaction.NewSavepointName(0)
	err := d.Savepoint(ctx, name)
	if err == nil {
		err = d.RollbackToSavepoint(ctx, name)
	}
	return errors.Join(err, d.Rollback(context.WithoutCancel(ctx)))
}

func (d *sqliteDriver) checkManualTarget(ctx context.Context) error {
	var file string
	if err := d.pinned.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&file); err != nil {
		return err
	}
	if file == "" {
		return errManualState
	}
	// Do not let schema expressions invoke functions or virtual tables that
	// SQLite does not mark safe for untrusted schema use. Bound lock waits on
	// this connection, including inside database/sql's contextless Commit.
	for _, stmt := range []string{"PRAGMA trusted_schema=OFF", "PRAGMA busy_timeout=1000"} {
		if _, err := d.pinned.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	var trusted bool
	if err := d.pinned.QueryRowContext(ctx, "PRAGMA trusted_schema").Scan(&trusted); err != nil {
		return err
	}
	if trusted || !sqliteAutoCommit(connHandle(d.pinned)) {
		return errManualState
	}
	return nil
}

func sqliteAutoCommit(handle uintptr) bool {
	return handle != 0 && sqlite3.Xsqlite3_get_autocommit(nil, handle) != 0
}

func (d *sqliteDriver) checkManualStatement(ctx context.Context, sql string, kind classifier.Kind) error {
	if !d.manualAgent {
		return nil
	}
	if d.currentTx == nil || d.txConn != d.pinned || d.txHandle == 0 || sqliteAutoCommit(d.txHandle) {
		return errManualState
	}
	cl, tables, err := parseManualSQL(ctx, sql)
	if err != nil {
		return err
	}
	if cl.Kind != kind {
		return engine.ErrStatementProtection
	}
	// Check object types inside the same transaction that runs the statement,
	// so an independent schema change cannot replace a checked table.
	for table := range tables {
		var typ string
		err := d.currentTx.QueryRowContext(ctx, `SELECT type FROM pragma_table_list(?) WHERE "schema"='main' AND name=? COLLATE NOCASE`, table, table).Scan(&typ)
		if err != nil || typ != "table" {
			return errors.Join(engine.ErrStatementProtection, err)
		}
	}
	return nil
}
