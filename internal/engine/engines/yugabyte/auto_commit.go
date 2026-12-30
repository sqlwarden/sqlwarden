package yugabyte

import (
	"context"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/engines/postgres"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.AutoCommitSession = (*driver)(nil)

// PinAutoCommit implements [transaction.AutoCommitSession].
func (d *driver) PinAutoCommit(ctx context.Context) error {
	if err := postgres.PinSession(ctx, &d.Driver); err != nil {
		return err
	}
	return d.CheckAutoCommit(ctx)
}

// CheckAutoCommit implements [transaction.AutoCommitSession].
func (d *driver) CheckAutoCommit(ctx context.Context) error {
	return postgres.CheckPinnedIdleAndReleaseLocks(ctx, &d.Driver)
}

// ClassifyAutoCommit implements [transaction.AutoCommitSession].
func (d *driver) ClassifyAutoCommit(ctx context.Context, sql string) (classifier.Result, error) {
	return postgres.ClassifySession(ctx, &d.Driver, sql, false)
}
