package sqlite

import (
	"context"
	"errors"
	"fmt"

	"github.com/sqlwarden/internal/engine/transaction"
	sqlite3 "modernc.org/sqlite/lib"
)

var _ transaction.SavepointController = (*sqliteDriver)(nil)

var errAlreadyInTransaction = errors.New("transaction already open")

// BeginTx implements [transaction.Controller]. Beginning a second transaction
// is an error.
func (d *sqliteDriver) BeginTx(ctx context.Context) error {
	if d.currentTx != nil {
		return fmt.Errorf("sqlite: begin tx: %w", errAlreadyInTransaction)
	}
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("sqlite: begin tx: %w", err)
	}
	// The transaction holds the connection, so read the handle before it.
	handle := connHandle(conn)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("sqlite: begin tx: %w", err)
	}
	d.currentTx, d.txConn, d.txHandle = tx, conn, handle
	return nil
}

// endTx forgets the finished transaction and returns its connection to the
// pool.
func (d *sqliteDriver) endTx() {
	_ = d.txConn.Close()
	d.currentTx, d.txConn, d.txHandle = nil, nil, 0
}

// Commit implements [transaction.Controller].
func (d *sqliteDriver) Commit(ctx context.Context) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	err := d.currentTx.Commit()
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
	ended := d.txHandle != 0 && sqlite3.Xsqlite3_get_autocommit(nil, d.txHandle) != 0
	err := d.currentTx.Rollback()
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
