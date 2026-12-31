package mysql

import (
	"context"
	"errors"
	"time"

	mysqlconfig "github.com/go-sql-driver/mysql"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.ManualCommitSession = (*registeredDriver)(nil)

var errManualPreflight = errors.New("mysql: could not verify writable transaction and savepoint recovery")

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
	var writable bool
	err := d.pinned.QueryRowContext(ctx, "SELECT @@session.transaction_read_only = 0").Scan(&writable)
	if err != nil || !writable {
		return errors.Join(errManualPreflight, err)
	}
	// The Go MySQL driver's Tx.Rollback has no operation context. Send the
	// same transaction commands on the pinned connection so every probe,
	// including rollback, is bounded by the preflight deadline.
	if _, err := d.pinned.ExecContext(ctx, "START TRANSACTION"); err != nil {
		return err
	}
	probeErr := d.probeManualRecovery(ctx)
	_, rollbackErr := d.pinned.ExecContext(ctx, "ROLLBACK")
	if err := errors.Join(probeErr, rollbackErr); err != nil {
		return err
	}
	return d.CheckAutoCommit(ctx)
}

func (d *registeredDriver) probeManualRecovery(ctx context.Context) error {
	if _, err := d.pinned.ExecContext(ctx, "SAVEPOINT `sqlwarden_manual_preflight`"); err != nil {
		return err
	}
	// A scalar subquery with two rows fails independently of sql_mode.
	_, err := d.pinned.ExecContext(ctx, "SELECT (SELECT 1 UNION ALL SELECT 2)")
	var target *mysqlconfig.MySQLError
	if !errors.As(err, &target) || target.Number != 1242 {
		return errors.Join(errManualPreflight, err)
	}
	_, err = d.pinned.ExecContext(ctx, "ROLLBACK TO SAVEPOINT `sqlwarden_manual_preflight`")
	return err
}
