package mysql

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.AutoCommitSession = (*registeredDriver)(nil)

var errNotAutoCommit = errors.New("mysql: pinned connection is not in auto-commit mode")

// PinAutoCommit implements [transaction.AutoCommitSession].
func (d *registeredDriver) PinAutoCommit(ctx context.Context) error {
	if err := d.PinAgent(ctx); err != nil {
		return err
	}
	return d.CheckAutoCommit(ctx)
}

// CheckAutoCommit implements [transaction.AutoCommitSession].
func (d *registeredDriver) CheckAutoCommit(ctx context.Context) error {
	return CheckPinnedAutoCommitAndReleaseLocks(ctx, &d.Driver, "SELECT @@session.autocommit = 1 AND @@session.completion_type = 'NO_CHAIN'")
}

// CheckPinnedAutoCommitAndReleaseLocks checks that the engine's fixed SQL
// probe returns true before releasing any named locks on the pinned connection.
func CheckPinnedAutoCommitAndReleaseLocks(ctx context.Context, d *Driver, probe string) error {
	if d.pinned == nil || d.currentTx != nil {
		return errNotAutoCommit
	}
	var enabled bool
	if err := d.pinned.QueryRowContext(ctx, probe).Scan(&enabled); err != nil {
		return err
	}
	if !enabled {
		return errNotAutoCommit
	}
	_, err := d.pinned.ExecContext(ctx, "SELECT RELEASE_ALL_LOCKS()")
	return err
}

// ClassifyAutoCommit implements [transaction.AutoCommitSession].
func (d *registeredDriver) ClassifyAutoCommit(ctx context.Context, sql string) (classifier.Result, error) {
	return d.ClassifySession(ctx, sql, false)
}
