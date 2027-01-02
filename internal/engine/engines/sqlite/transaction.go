package sqlite

import (
	"context"
	"errors"
	"fmt"

	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.SavepointController = (*sqliteDriver)(nil)

var errAlreadyInTransaction = errors.New("transaction already open")

// BeginTx implements [transaction.Controller]. Beginning a second transaction
// is an error.
func (d *sqliteDriver) BeginTx(ctx context.Context) error {
	if d.currentTx != nil {
		return fmt.Errorf("sqlite: begin tx: %w", errAlreadyInTransaction)
	}
	conn := d.pinned
	if !d.manualAgent {
		var err error
		conn, err = d.db.Conn(ctx)
		if err != nil {
			return fmt.Errorf("sqlite: begin tx: %w", err)
		}
	}
	// The transaction holds the connection, so read the handle before it.
	handle := connHandle(conn)
	if d.manualAgent && !sqliteAutoCommit(handle) {
		return errManualState
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		if !d.manualAgent {
			_ = conn.Close()
		}
		return fmt.Errorf("sqlite: begin tx: %w", err)
	}
	d.currentTx, d.txConn, d.txHandle = tx, conn, handle
	return nil
}

// endTx forgets the finished transaction and returns an unpinned connection
// to the pool.
func (d *sqliteDriver) endTx() {
	if !d.manualAgent {
		_ = d.txConn.Close()
	}
	d.currentTx, d.txConn, d.txHandle = nil, nil, 0
}

// Commit implements [transaction.Controller].
func (d *sqliteDriver) Commit(ctx context.Context) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	err := d.currentTx.Commit()
	if err == nil && d.manualAgent && !sqliteAutoCommit(connHandle(d.pinned)) {
		err = errManualState
	}
	d.endTx()
	if err != nil {
		return fmt.Errorf("sqlite: commit: %w", err)
	}
	return nil
}

// Rollback implements [transaction.Controller]. It returns
// [transaction.ErrAlreadyEnded] when SQLite is back in auto-commit mode: after an
// interrupted write, a full disk, a ROLLBACK conflict resolution of a statement,
// table or trigger, or a COMMIT or ROLLBACK that a user wrote.
func (d *sqliteDriver) Rollback(ctx context.Context) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	ended := sqliteAutoCommit(d.txHandle)
	err := d.currentTx.Rollback()
	if err == nil && d.manualAgent && !sqliteAutoCommit(connHandle(d.pinned)) {
		err = errManualState
	}
	d.endTx()
	if err != nil && ended {
		return fmt.Errorf("sqlite: rollback: %w: %w", transaction.ErrAlreadyEnded, err)
	}
	if err != nil {
		return fmt.Errorf("sqlite: rollback: %w", err)
	}
	return nil
}

// InTransaction implements [transaction.Controller].
func (d *sqliteDriver) InTransaction() bool {
	return d.currentTx != nil
}

// Savepoint implements [transaction.SavepointController].
func (d *sqliteDriver) Savepoint(ctx context.Context, name string) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	// A SAVEPOINT outside a transaction would open a new one.
	if d.manualAgent && (d.txHandle == 0 || sqliteAutoCommit(d.txHandle)) {
		return errManualState
	}
	// name always comes from transaction.NewSavepointName, never user input.
	if _, err := d.currentTx.ExecContext(ctx, `SAVEPOINT "`+name+`"`); err != nil {
		return fmt.Errorf("sqlite: savepoint: %w", err)
	}
	return nil
}

// RollbackToSavepoint implements [transaction.SavepointController].
func (d *sqliteDriver) RollbackToSavepoint(ctx context.Context, name string) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	if _, err := d.currentTx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT "`+name+`"`); err != nil {
		return fmt.Errorf("sqlite: rollback to savepoint: %w", err)
	}
	return nil
}
