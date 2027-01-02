package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/stdlib"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.AutoCommitSession = (*registeredDriver)(nil)

var errNotAutoCommit = errors.New("postgres: pinned connection is not idle")

// PinAutoCommit implements [transaction.AutoCommitSession].
func (d *registeredDriver) PinAutoCommit(ctx context.Context) error {
	if err := d.PinAgent(ctx); err != nil {
		return err
	}
	return d.CheckAutoCommit(ctx)
}

// CheckAutoCommit implements [transaction.AutoCommitSession].
func (d *registeredDriver) CheckAutoCommit(ctx context.Context) error {
	return CheckPinnedIdleAndReleaseLocks(ctx, &d.Driver)
}

// CheckPinnedIdleAndReleaseLocks verifies the wire state before releasing
// advisory locks, including locks taken indirectly by a function or trigger.
func CheckPinnedIdleAndReleaseLocks(ctx context.Context, d *Driver) error {
	if err := CheckPinnedIdle(ctx, d); err != nil {
		return err
	}
	_, err := d.pinned.ExecContext(ctx, "SELECT pg_catalog.pg_advisory_unlock_all()")
	return err
}

// CheckPinnedIdle checks the wire transaction state without issuing SQL. A
// compatible engine can use it only after it explicitly pins a connection.
func CheckPinnedIdle(ctx context.Context, d *Driver) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.pinned == nil || d.currentTx != nil {
		return errNotAutoCommit
	}
	return d.pinned.Raw(func(raw any) error {
		c, ok := raw.(*stdlib.Conn)
		if !ok || c.Conn().IsClosed() || c.Conn().PgConn().TxStatus() != 'I' {
			return errNotAutoCommit
		}
		return nil
	})
}

// ClassifyAutoCommit implements [transaction.AutoCommitSession].
func (d *registeredDriver) ClassifyAutoCommit(ctx context.Context, sql string) (classifier.Result, error) {
	return d.ClassifySession(ctx, sql, false)
}
