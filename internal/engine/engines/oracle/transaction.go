package oracle

import (
	"context"
	"errors"
	"fmt"

	"github.com/sqlwarden/internal/engine/transaction"
)

var (
	_ transaction.SavepointController = (*oracleDriver)(nil)
	_ transaction.DDLCommitter        = (*oracleDriver)(nil)
)

var errAlreadyInTransaction = errors.New("transaction already open")

// BeginTx implements [transaction.Controller]. Beginning a second transaction
// is an error.
func (d *oracleDriver) BeginTx(ctx context.Context) error {
	if d.currentTx != nil {
		return fmt.Errorf("oracle: begin tx: %w", errAlreadyInTransaction)
	}
	conn := d.pinned
	if d.manualWire == nil {
		var err error
		conn, err = d.db.Conn(ctx)
		if err != nil {
			return fmt.Errorf("oracle: begin tx: %w", err)
		}
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		if d.manualWire == nil {
			_ = conn.Close()
		}
		return fmt.Errorf("oracle: begin tx: %w", err)
	}
	d.currentTx, d.txConn = tx, conn
	return nil
}

// endTx forgets the finished transaction and returns a borrowed connection to
// the pool. A manual agent session retains its pinned connection.
func (d *oracleDriver) endTx() {
	if d.manualWire == nil {
		_ = d.txConn.Close()
	}
	d.currentTx, d.txConn = nil, nil
}

// CommitsOnDDL implements [transaction.DDLCommitter].
func (d *oracleDriver) CommitsOnDDL() {}

// Commit implements [transaction.Controller].
func (d *oracleDriver) Commit(ctx context.Context) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	if d.manualWire != nil {
		return d.finishManualCommit(ctx, d.currentTx.Commit)
	}
	err := d.currentTx.Commit()
	d.endTx()
	if err != nil {
		return fmt.Errorf("oracle: commit: %w", err)
	}
	return nil
}

// Rollback implements [transaction.Controller].
func (d *oracleDriver) Rollback(ctx context.Context) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	if d.manualWire != nil {
		return d.finishManualCommit(ctx, d.currentTx.Rollback)
	}
	err := d.currentTx.Rollback()
	d.endTx()
	if err != nil {
		return fmt.Errorf("oracle: rollback: %w", err)
	}
	return nil
}

// InTransaction implements [transaction.Controller].
func (d *oracleDriver) InTransaction() bool { return d.currentTx != nil }

// Savepoint implements [transaction.SavepointController].
func (d *oracleDriver) Savepoint(ctx context.Context, name string) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	ctx, release := d.StatementContext(ctx)
	defer release()
	// name always comes from transaction.NewSavepointName, never user input.
	// codeql[go/sql-injection]
	if _, err := d.currentTx.ExecContext(ctx, "SAVEPOINT "+oracleQuoteIdent(name)); err != nil {
		return fmt.Errorf("oracle: savepoint: %w", err)
	}
	return nil
}

// RollbackToSavepoint implements [transaction.SavepointController].
func (d *oracleDriver) RollbackToSavepoint(ctx context.Context, name string) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	ctx, release := d.StatementContext(ctx)
	defer release()
	// name always comes from transaction.NewSavepointName, never user input.
	// codeql[go/sql-injection]
	if _, err := d.currentTx.ExecContext(ctx, "ROLLBACK TO "+oracleQuoteIdent(name)); err != nil {
		return fmt.Errorf("oracle: rollback to savepoint: %w", err)
	}
	return nil
}
