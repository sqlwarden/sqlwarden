package mariadb

import (
	"context"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/engines/mysql"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.AutoCommitSession = (*driver)(nil)

// PinAutoCommit implements [transaction.AutoCommitSession].
func (d *driver) PinAutoCommit(ctx context.Context) error {
	if err := d.PinAgent(ctx); err != nil {
		return err
	}
	return d.CheckAutoCommit(ctx)
}

// CheckAutoCommit implements [transaction.AutoCommitSession].
func (d *driver) CheckAutoCommit(ctx context.Context) error {
	return mysql.CheckPinnedAutoCommitAndReleaseLocks(ctx, &d.Driver, "SELECT @@session.autocommit = 1 AND @@session.in_transaction = 0 AND @@session.completion_type = 'NO_CHAIN'")
}

// ClassifyAutoCommit implements [transaction.AutoCommitSession].
func (d *driver) ClassifyAutoCommit(ctx context.Context, sql string) (classifier.Result, error) {
	return mysql.ClassifySession(ctx, &d.Driver, sql, false)
}
