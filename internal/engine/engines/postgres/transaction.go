package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.Interactive = (*registeredDriver)(nil)

// WritableSession implements [transaction.Interactive].
func (*registeredDriver) WritableSession() {}

// PinAgent implements [transaction.ReadOnlySession].
func (d *registeredDriver) PinAgent(ctx context.Context) error {
	return PinSession(ctx, &d.Driver)
}

// PinSession reserves one physical connection of d until Close. Later statements
// of d run on it. A compatible engine that supports reusable sessions calls it
// from its own PinAgent.
func PinSession(ctx context.Context, d *Driver) error {
	c, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	d.pinned = c
	return nil
}

// ReleaseLocks implements [transaction.ReadOnlySession].
func (d *registeredDriver) ReleaseLocks(ctx context.Context) error {
	_, err := d.pinned.ExecContext(ctx, "SELECT pg_catalog.pg_advisory_unlock_all()")
	return err
}

var errAlreadyInTransaction = errors.New("transaction already open")

var _ transaction.SavepointController = (*Driver)(nil)

// BeginTx implements [transaction.Controller]. Beginning a second transaction
// is an error.
func (d *Driver) BeginTx(ctx context.Context) error {
	if d.currentTx != nil {
		return fmt.Errorf("postgres: begin tx: %w", errAlreadyInTransaction)
	}
	begin := d.db.BeginTx
	if d.pinned != nil {
		begin = d.pinned.BeginTx
	}
	tx, err := begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("postgres: begin tx: %w", err)
	}
	d.currentTx = tx
	return nil
}

// Commit implements [transaction.Controller].
func (d *Driver) Commit(ctx context.Context) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	err := d.currentTx.Commit()
	d.currentTx = nil
	if err != nil {
		return fmt.Errorf("postgres: commit: %w", err)
	}
	return nil
}

// Rollback implements [transaction.Controller].
func (d *Driver) Rollback(ctx context.Context) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	err := d.currentTx.Rollback()
	d.currentTx = nil
	if err != nil {
		return fmt.Errorf("postgres: rollback: %w", err)
	}
	return nil
}

// InTransaction implements [transaction.Controller].
func (d *Driver) InTransaction() bool {
	return d.currentTx != nil
}

// Savepoint implements [transaction.SavepointController].
func (d *Driver) Savepoint(ctx context.Context, name string) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	// name always comes from transaction.NewSavepointName, never user input.
	if _, err := d.currentTx.ExecContext(ctx, "SAVEPOINT "+pgQuoteIdent(name)); err != nil {
		return fmt.Errorf("postgres: savepoint: %w", err)
	}
	return nil
}

// RollbackToSavepoint implements [transaction.SavepointController].
func (d *Driver) RollbackToSavepoint(ctx context.Context, name string) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	if _, err := d.currentTx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+pgQuoteIdent(name)); err != nil {
		return fmt.Errorf("postgres: rollback to savepoint: %w", err)
	}
	return nil
}
