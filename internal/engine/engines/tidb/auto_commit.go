package tidb

import (
	"context"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/engines/mysql"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.AutoCommitSession = (*driver)(nil)

// PinAutoCommit implements [transaction.AutoCommitSession].
func (d *driver) PinAutoCommit(ctx context.Context) error {
	if err := mysql.PinSession(ctx, &d.Driver); err != nil {
		return err
	}
	return d.CheckAutoCommit(ctx)
}

// CheckAutoCommit implements [transaction.AutoCommitSession]. TiDB reports a
// zero transaction timestamp when no transaction is active.
func (d *driver) CheckAutoCommit(ctx context.Context) error {
	return mysql.CheckPinnedAutoCommitAndReleaseLocks(ctx, &d.Driver, "SELECT @@session.autocommit = 1 AND @@tidb_current_ts = 0")
}

// ClassifyAutoCommit implements [transaction.AutoCommitSession].
func (d *driver) ClassifyAutoCommit(ctx context.Context, sql string) (classifier.Result, error) {
	return mysql.ClassifySession(ctx, &d.Driver, sql, false)
}
