package mysql

import (
	"context"
	"errors"
	"fmt"

	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.SavepointController = (*Driver)(nil)

var _ transaction.Interactive = (*registeredDriver)(nil)

// WritableSession implements [transaction.Interactive].
func (*registeredDriver) WritableSession() {}

// PinAgent implements [transaction.ReadOnlySession].
func (d *registeredDriver) PinAgent(ctx context.Context) error {
	return PinSession(ctx, &d.Driver)
}

// PinSession reserves one physical connection of d until Close and resets its
// commit settings. Later statements of d run on it. A compatible engine that
// supports reusable sessions calls it from its own PinAgent.
func PinSession(ctx context.Context, d *Driver) error {
	c, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	d.pinned = c
	_, err = c.ExecContext(ctx, "SET SESSION autocommit=1, SESSION completion_type=0")
	return err
}

// ReleaseLocks implements [transaction.ReadOnlySession].
func (d *registeredDriver) ReleaseLocks(ctx context.Context) error {
	_, err := d.pinned.ExecContext(ctx, "SELECT RELEASE_ALL_LOCKS()")
	return err
}

var errAlreadyInTransaction = errors.New("transaction already open")

// BeginTx implements [transaction.Controller]. Beginning a second transaction
// is an error.
func (d *Driver) BeginTx(ctx context.Context) error {
	if d.currentTx != nil {
		return fmt.Errorf("mysql: begin tx: %w", errAlreadyInTransaction)
	}
	begin := d.db.BeginTx
	if d.pinned != nil {
		begin = d.pinned.BeginTx
	}
	tx, err := begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("mysql: begin tx: %w", err)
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
		return fmt.Errorf("mysql: commit: %w", err)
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
		return fmt.Errorf("mysql: rollback: %w", err)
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
	if _, err := d.currentTx.ExecContext(ctx, "SAVEPOINT `"+name+"`"); err != nil {
		return fmt.Errorf("mysql: savepoint: %w", err)
	}
	return nil
}

// RollbackToSavepoint implements [transaction.SavepointController].
func (d *Driver) RollbackToSavepoint(ctx context.Context, name string) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	if _, err := d.currentTx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT `"+name+"`"); err != nil {
		return fmt.Errorf("mysql: rollback to savepoint: %w", err)
	}
	return nil
}
