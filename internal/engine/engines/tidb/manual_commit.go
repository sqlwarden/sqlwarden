package tidb

import (
	"context"
	"errors"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/engines/mysql"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

var (
	_ transaction.ManualCommitSession = (*driver)(nil)
	_ cancel.StatementCanceler        = (*driver)(nil)
)

var errManualState = errors.New("tidb: could not confirm managed transaction state")

const (
	manualVersion = "8.0.11-TiDB-v7.5.1"
	manualSQLMode = "STRICT_TRANS_TABLES,NO_ENGINE_SUBSTITUTION"
	manualAnchor  = "sqlwarden_manual_anchor"
	manualState   = `SELECT CONNECTION_ID(), @@tidb_current_ts,
		@@session.autocommit = 1 AND @@session.completion_type = 0
		AND @@session.tidb_txn_mode = 'pessimistic' AND @@session.transaction_read_only = 0
		AND @@session.tidb_snapshot = '' AND @@session.tidb_read_staleness = 0
		AND @@session.tidb_disable_txn_auto_retry = 1 AND @@session.tidb_retry_limit = 0
		AND @@session.tidb_batch_insert = 0 AND @@session.tidb_batch_delete = 0 AND @@session.tidb_batch_commit = 0
		AND @@session.sql_mode = '` + manualSQLMode + `'
		AND @@session.character_set_client = 'utf8mb4' AND @@session.character_set_connection = 'utf8mb4'`
)

// PinManualCommit implements [transaction.ManualCommitSession].
func (d *driver) PinManualCommit(ctx context.Context) error {
	if d.manual != nil {
		return errManualState
	}
	d.manual = &manualConnection{}
	err := d.manual.control(ctx, d.prepareManual)
	if err == nil {
		err = d.probeManualRecovery(ctx)
	}
	if err != nil {
		d.discardManual()
	}
	return err
}

func (d *driver) prepareManual(ctx context.Context) error {
	if err := mysql.PinDedicatedSession(ctx, &d.Driver, d.manual.dial); err != nil {
		return err
	}
	var version string
	if err := mysql.ProbePinnedSession(ctx, &d.Driver, "SELECT VERSION(), CONNECTION_ID()", &version, &d.manual.id); err != nil {
		return err
	}
	if version != manualVersion || d.manual.id == 0 {
		return errManualState
	}
	const setup = "SET SESSION completion_type=0, SESSION tidb_retry_limit=0, SESSION sql_mode='" + manualSQLMode + "'"
	if _, err := d.Execute(ctx, setup); err != nil {
		return err
	}
	_, err := d.Execute(ctx, "SET NAMES utf8mb4")
	return err
}

func (d *driver) probeManualRecovery(ctx context.Context) error {
	if err := d.BeginTx(ctx); err != nil {
		return err
	}
	name := transaction.NewSavepointName(0)
	probe := d.manual.control(ctx, func(ctx context.Context) error {
		if err := d.Savepoint(ctx, name); err != nil {
			return err
		}
		_, err := d.Query(ctx, "SELECT sqlwarden_manual_probe_missing_column")
		var rejected *mysqldriver.MySQLError
		if !errors.As(err, &rejected) || rejected.Number != 1054 {
			return errors.Join(errManualState, err)
		}
		return d.RollbackToSavepoint(ctx, name)
	})
	return errors.Join(probe, d.Rollback(context.WithoutCancel(ctx)))
}

// manualTimestamp verifies the connection and its transaction settings without
// creating a new transaction. TiDB reports zero if no transaction is active.
func (d *driver) manualTimestamp(ctx context.Context) (uint64, error) {
	var id, ts uint64
	var ready bool
	if err := mysql.ProbePinnedSession(ctx, &d.Driver, manualState, &id, &ts, &ready); err != nil {
		return 0, err
	}
	if id != d.manual.id || !ready {
		return 0, errManualState
	}
	return ts, nil
}

func (d *driver) checkManualActive(ctx context.Context) error {
	ts, err := d.manualTimestamp(ctx)
	if err != nil {
		return err
	}
	if ts == 0 || ts != d.manual.startTS {
		return errManualState
	}
	return nil
}

func (d *driver) checkManualIdle(ctx context.Context) error {
	ts, err := d.manualTimestamp(ctx)
	if err != nil {
		return err
	}
	if ts != 0 {
		return errManualState
	}
	var released int
	return mysql.ProbePinnedSession(ctx, &d.Driver, "SELECT RELEASE_ALL_LOCKS()", &released)
}

// BeginTx implements [transaction.Controller].
func (d *driver) BeginTx(ctx context.Context) error {
	if d.manual == nil {
		return d.Driver.BeginTx(ctx)
	}
	err := d.manual.control(ctx, func(ctx context.Context) error {
		// BEGIN can end a previous transaction. Never send it until the
		// pinned connection confirms it is idle.
		if err := d.checkManualIdle(ctx); err != nil {
			return err
		}
		// database/sql owns the transaction beyond this call. The socket
		// guard, not its owning context, bounds BEGIN.
		if err := d.Driver.BeginTx(context.WithoutCancel(ctx)); err != nil {
			return err
		}
		ts, err := d.manualTimestamp(ctx)
		if err != nil {
			return err
		}
		if ts == 0 {
			return errManualState
		}
		d.manual.startTS = ts
		return d.Driver.Savepoint(ctx, manualAnchor)
	})
	if err != nil {
		d.discardManual()
	}
	return err
}

// Savepoint implements [transaction.SavepointController].
func (d *driver) Savepoint(ctx context.Context, name string) error {
	if d.manual != nil {
		if err := d.checkManualActive(ctx); err != nil {
			return err
		}
	}
	return d.Driver.Savepoint(ctx, name)
}

// RollbackToSavepoint implements [transaction.SavepointController].
func (d *driver) RollbackToSavepoint(ctx context.Context, name string) error {
	if err := d.Driver.RollbackToSavepoint(ctx, name); err != nil || d.manual == nil {
		return err
	}
	return d.checkManualActive(ctx)
}

// Commit implements [transaction.Controller].
func (d *driver) Commit(ctx context.Context) error {
	return d.finishManual(ctx, d.Driver.Commit)
}

// Rollback implements [transaction.Controller].
func (d *driver) Rollback(ctx context.Context) error {
	return d.finishManual(ctx, d.Driver.Rollback)
}

func (d *driver) finishManual(ctx context.Context, finish func(context.Context) error) error {
	if d.manual == nil || !d.InTransaction() {
		return finish(ctx)
	}
	err := d.manual.control(ctx, func(ctx context.Context) error {
		if err := d.checkManualActive(ctx); err != nil {
			return err
		}
		if _, err := d.Execute(ctx, "RELEASE SAVEPOINT `"+manualAnchor+"`"); err != nil {
			return err
		}
		if err := finish(ctx); err != nil {
			return err
		}
		d.manual.startTS = 0
		return d.checkManualIdle(ctx)
	})
	if err != nil {
		d.discardManual()
	}
	return err
}

func (d *driver) discardManual() {
	d.manual.discard()
	if d.InTransaction() {
		_ = d.Driver.Rollback(context.Background())
	}
}

// Close implements [engine.Driver].
func (d *driver) Close() error {
	if d.manual != nil && d.InTransaction() {
		d.discardManual()
	}
	return d.Driver.Close()
}

// StatementContext implements [cancel.StatementCanceler]. In a managed manual
// transaction, the Go driver closes the pinned socket on request cancellation.
func (d *driver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	if d.manual != nil {
		return ctx, func() bool { return ctx.Err() == nil }
	}
	return d.Driver.StatementContext(ctx)
}

// QueryWithOptions implements [cursor.ResultLimitDriver].
func (d *driver) QueryWithOptions(ctx context.Context, sql string, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	r, err := d.Driver.QueryWithOptions(ctx, sql, opts, args...)
	return d.verifyManualResult(ctx, r, err)
}

// ExecuteWithOptions implements [cursor.ResultLimitDriver].
func (d *driver) ExecuteWithOptions(ctx context.Context, sql string, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	r, err := d.Driver.ExecuteWithOptions(ctx, sql, opts, args...)
	return d.verifyManualResult(ctx, r, err)
}

func (d *driver) verifyManualResult(ctx context.Context, r *result.ResultSet, err error) (*result.ResultSet, error) {
	if err != nil || d.manual == nil || !d.InTransaction() {
		return r, err
	}
	if err := d.manual.control(ctx, d.checkManualActive); err != nil {
		// Leave the Go transaction for runtime recovery; after losing the
		// socket it cannot confirm rollback and must report unknown.
		d.manual.discard()
		return nil, err
	}
	return r, nil
}
