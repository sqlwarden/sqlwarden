package cockroachdb

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/engines/postgres"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.ManualCommitSession = (*driver)(nil)

var errManualState = errors.New("cockroachdb: could not confirm managed transaction state")

const (
	manualAnchor         = "sqlwarden_manual_anchor"
	manualControlTimeout = 5 * time.Second
)

// PinManualCommit implements [transaction.ManualCommitSession].
func (d *driver) PinManualCommit(ctx context.Context) error {
	stop, err := postgres.PinManagedConnection(ctx, &d.Driver)
	if err != nil {
		return err
	}
	d.manual = &manualConnection{stop: stop}
	ctx, cancel := context.WithTimeout(ctx, manualControlTimeout)
	defer cancel()
	id, err := d.manualScalar(ctx, "SELECT current_setting('session_id')")
	if err != nil || id == "" {
		return errors.Join(errManualState, err)
	}
	d.manual.id = id
	// With force_savepoint_restart on, CockroachDB treats even normal
	// savepoints as retry savepoints; RELEASE can commit the transaction.
	if _, err := d.Driver.Execute(ctx, "SET force_savepoint_restart = off"); err != nil {
		return err
	}
	if err := d.checkManualIdle(ctx); err != nil {
		return err
	}
	if err := d.BeginTx(ctx); err != nil {
		return err
	}
	return errors.Join(d.probeManualRecovery(ctx), d.Rollback(ctx))
}

func (d *driver) probeManualRecovery(ctx context.Context) error {
	name := transaction.NewSavepointName(0)
	if err := d.Savepoint(ctx, name); err != nil {
		return err
	}
	_, err := d.Driver.Execute(ctx, "SELECT 1/0")
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "22012" {
		return errors.Join(errManualState, err)
	}
	return d.RollbackToSavepoint(ctx, name)
}

func (d *driver) beginManual(ctx context.Context) error {
	err := d.manual.control(ctx, func(probe context.Context) error {
		// The watchdog bounds BEGIN without giving database/sql a context
		// that would silently roll back the transaction when this call ends.
		if err := d.Driver.BeginTx(context.WithoutCancel(probe)); err != nil {
			return err
		}
		if _, err := d.Driver.Execute(probe, "SET TRANSACTION ISOLATION LEVEL SERIALIZABLE"); err != nil {
			return err
		}
		if _, err := d.Driver.Execute(probe, keepOpenBeforeDDL); err != nil {
			return err
		}
		if err := d.expectManualScalar(probe, "SHOW autocommit_before_ddl", "off"); err != nil {
			return err
		}
		if err := d.checkManualActive(probe); err != nil {
			return err
		}
		return d.Savepoint(probe, manualAnchor)
	})
	if err != nil {
		d.discardManual()
	}
	return err
}

// Commit implements [transaction.Controller].
func (d *driver) Commit(ctx context.Context) error {
	if d.manual == nil || !d.InTransaction() {
		return d.Driver.Commit(ctx)
	}
	return d.finishManual(ctx, func(ctx context.Context) error {
		if err := d.checkManualActive(ctx); err != nil {
			return err
		}
		// A different transaction on this connection cannot have this savepoint.
		if _, err := d.Driver.Execute(ctx, "RELEASE SAVEPOINT "+manualAnchor); err != nil {
			return err
		}
		return d.Driver.Commit(ctx)
	})
}

// Rollback implements [transaction.Controller]. The transaction may be aborted
// after a failed statement; it need not be committable to confirm rollback.
func (d *driver) Rollback(ctx context.Context) error {
	if d.manual == nil || !d.InTransaction() {
		return d.Driver.Rollback(ctx)
	}
	return d.finishManual(ctx, func(ctx context.Context) error {
		status, err := d.manualScalar(ctx, "SHOW transaction_status")
		if err != nil || (status != "Open" && status != "Aborted") {
			return errors.Join(errManualState, err)
		}
		return d.Driver.Rollback(ctx)
	})
}

// RollbackToSavepoint implements [transaction.SavepointController].
func (d *driver) RollbackToSavepoint(ctx context.Context, name string) error {
	if err := d.Driver.RollbackToSavepoint(ctx, name); err != nil || d.manual == nil {
		return err
	}
	return d.checkManualActive(ctx)
}

func (d *driver) finishManual(ctx context.Context, finish func(context.Context) error) error {
	err := d.manual.control(ctx, func(ctx context.Context) error {
		if err := finish(ctx); err != nil {
			return err
		}
		return d.checkManualIdle(ctx)
	})
	if err != nil {
		d.discardManual()
	}
	return err
}

func (d *driver) discardManual() {
	d.manual.stop()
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

func (d *driver) checkManualIdle(ctx context.Context) error {
	if err := postgres.CheckPinnedIdle(ctx, &d.Driver); err != nil {
		return err
	}
	if err := d.expectManualScalar(ctx, "SELECT current_setting('session_id')", d.manual.id); err != nil {
		return err
	}
	return postgres.CheckPinnedIdle(ctx, &d.Driver)
}

func (d *driver) checkManualActive(ctx context.Context) error {
	if err := d.expectManualScalar(ctx, "SHOW transaction_status", "Open"); err != nil {
		return err
	}
	if err := d.expectManualScalar(ctx, "SHOW force_savepoint_restart", "off"); err != nil {
		return err
	}
	return d.expectManualScalar(ctx, "SELECT current_setting('session_id')", d.manual.id)
}

func (d *driver) expectManualScalar(ctx context.Context, sql, want string) error {
	got, err := d.manualScalar(ctx, sql)
	if err != nil || got != want {
		return errors.Join(errManualState, err)
	}
	return nil
}

func (d *driver) manualScalar(ctx context.Context, sql string) (string, error) {
	rs, err := d.Driver.QueryWithOptions(ctx, sql, cursor.ScanOptions{MaxRows: 2})
	if err != nil {
		return "", err
	}
	if len(rs.Rows) != 1 || len(rs.Rows[0]) != 1 {
		return "", errManualState
	}
	return rs.Rows[0][0].Text, nil
}

// QueryWithOptions implements [cursor.ResultLimitDriver].
func (d *driver) QueryWithOptions(ctx context.Context, sql string, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	if d.manual == nil {
		return d.Driver.QueryWithOptions(ctx, sql, opts, args...)
	}
	return d.runManualStatement(ctx, sql, true, opts, args...)
}

// ExecuteWithOptions implements [cursor.ResultLimitDriver].
func (d *driver) ExecuteWithOptions(ctx context.Context, sql string, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	if d.manual == nil {
		return d.Driver.ExecuteWithOptions(ctx, sql, opts, args...)
	}
	return d.runManualStatement(ctx, sql, false, opts, args...)
}

func (d *driver) runManualStatement(ctx context.Context, sql string, scan bool, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	r, err := postgres.RunPreparedTransactionStatement(ctx, &d.Driver, sql, scan, opts, args...)
	if err != nil {
		return nil, err
	}
	if err := d.checkManualActive(ctx); err != nil {
		// Prevent savepoint recovery from turning unconfirmed state into a
		// reusable transaction. The runtime will discard this connection.
		d.manual.stop()
		return nil, err
	}
	return r, nil
}

type manualConnection struct {
	stop func()
	id   string
}

func (m *manualConnection) control(ctx context.Context, op func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, manualControlTimeout)
	defer cancel()
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		m.stop()
		close(done)
	})
	err := op(ctx)
	if !stop() {
		<-done
	}
	if ctx.Err() != nil {
		return errors.Join(errManualState, ctx.Err())
	}
	return err
}
