package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.ManualCommitSession = (*registeredDriver)(nil)

var errManualPreflight = errors.New("postgres: could not verify writable transaction and savepoint recovery")

// ClassifyManualCommit implements [transaction.ManualCommitSession].
func (d *registeredDriver) ClassifyManualCommit(ctx context.Context, sql string) (classifier.Result, error) {
	return d.ClassifySession(ctx, sql, true)
}

// PinManualCommit implements [transaction.ManualCommitSession].
func (d *registeredDriver) PinManualCommit(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := d.PinAgent(ctx); err != nil {
		return err
	}
	if err := CheckPinnedIdle(ctx, &d.Driver); err != nil {
		return err
	}
	if err := d.BeginTx(ctx); err != nil {
		return err
	}
	probeErr := d.probeManualRecovery(ctx)
	if err := errors.Join(probeErr, d.Rollback(ctx)); err != nil {
		return err
	}
	return CheckPinnedIdle(ctx, &d.Driver)
}

func (d *registeredDriver) probeManualRecovery(ctx context.Context) error {
	var writable bool
	err := d.currentTx.QueryRowContext(ctx, "SELECT pg_catalog.current_setting('transaction_read_only') = 'off'").Scan(&writable)
	if err != nil || !writable {
		return errors.Join(errManualPreflight, err)
	}
	name := transaction.NewSavepointName(0)
	if err := d.Savepoint(ctx, name); err != nil {
		return err
	}
	_, err = d.currentTx.ExecContext(ctx, "SELECT 1/0")
	var target *pgconn.PgError
	if !errors.As(err, &target) || target.Code != "22012" {
		return errors.Join(errManualPreflight, err)
	}
	if err := d.RollbackToSavepoint(ctx, name); err != nil {
		return err
	}
	return CheckPinnedTransaction(ctx, &d.Driver, false)
}
