package yugabyte

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/engines/postgres"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.ManualCommitSession = (*driver)(nil)

var errManualState = errors.New("yugabyte: could not confirm managed YSQL transaction state")

const (
	manualAnchor         = "sqlwarden_manual_anchor"
	manualControlTimeout = 5 * time.Second
	// The 2024.2.11.0-b36 image reports b0 in the YSQL version banner.
	manualVersion = "PostgreSQL 11.2-YB-2024.2.11.0-b0 "
	manualBackend = `SELECT pg_catalog.pg_backend_pid()::pg_catalog.text
		WHERE pg_catalog.current_setting('yb_is_client_ysqlconnmgr') = 'off'
		AND pg_catalog.current_setting('yb_disable_transactional_writes') = 'off'
		AND pg_catalog.current_setting('standard_conforming_strings') = 'on'`
	manualWritableBackend = manualBackend + `
		AND pg_catalog.current_setting('transaction_read_only') = 'off'
		AND pg_catalog.current_setting('yb_max_query_layer_retries') = '0'`
)

// ClassifyManualCommit implements [transaction.ManualCommitSession].
func (*driver) ClassifyManualCommit(ctx context.Context, sql string) (classifier.Result, error) {
	return postgres.ClassifyBasicManualStatement(ctx, sql)
}

// PinManualCommit implements [transaction.ManualCommitSession].
func (d *driver) PinManualCommit(ctx context.Context) error {
	stop, err := postgres.PinManagedConnection(ctx, &d.Driver)
	if err != nil {
		return err
	}
	d.manual = &manualConnection{stop: stop}
	ctx, cancel := context.WithTimeout(ctx, manualControlTimeout)
	defer cancel()
	version, err := d.manualScalar(ctx, "SELECT pg_catalog.version()")
	if err != nil || !strings.HasPrefix(version, manualVersion) {
		return errors.Join(errManualState, err)
	}
	pid, err := d.manualScalar(ctx, manualBackend)
	if err != nil {
		return err
	}
	d.manual.pid = pid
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
	_, err := postgres.RunPreparedTransactionStatement(ctx, &d.Driver, "SELECT 1/0", true, cursor.ScanOptions{MaxRows: 1})
	var target *pgconn.PgError
	if !errors.As(err, &target) || target.Code != "22012" {
		return errors.Join(errManualState, err)
	}
	return d.RollbackToSavepoint(ctx, name)
}

// BeginTx implements [transaction.Controller].
func (d *driver) BeginTx(ctx context.Context) error {
	if d.manual == nil {
		return d.Driver.BeginTx(ctx)
	}
	return d.controlManual(ctx, func(ctx context.Context) error {
		// The socket watchdog bounds BEGIN without binding the Go transaction
		// to this call's context. Its lifetime spans separate requests.
		if err := d.Driver.BeginTx(context.WithoutCancel(ctx)); err != nil {
			return err
		}
		if _, err := d.Driver.Execute(ctx, "SET LOCAL yb_max_query_layer_retries = 0"); err != nil {
			return err
		}
		if err := d.checkManualActive(ctx); err != nil {
			return err
		}
		return d.Savepoint(ctx, manualAnchor)
	})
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
		// Backend identity alone cannot show that the original transaction
		// still exists. A replacement transaction cannot release this savepoint.
		if _, err := d.Driver.Execute(ctx, "RELEASE SAVEPOINT "+manualAnchor); err != nil {
			return err
		}
		if err := postgres.CheckPinnedTransaction(ctx, &d.Driver, false); err != nil {
			return err
		}
		return d.Driver.Commit(ctx)
	})
}

// Rollback implements [transaction.Controller].
func (d *driver) Rollback(ctx context.Context) error {
	if d.manual == nil || !d.InTransaction() {
		return d.Driver.Rollback(ctx)
	}
	return d.finishManual(ctx, func(ctx context.Context) error {
		if err := postgres.CheckPinnedTransaction(ctx, &d.Driver, true); err != nil {
			return err
		}
		// Verify the transaction anchor even when the last statement failed.
		if err := d.RollbackToSavepoint(ctx, manualAnchor); err != nil {
			return err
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
	return d.controlManual(ctx, func(ctx context.Context) error {
		if err := finish(ctx); err != nil {
			return err
		}
		return d.checkManualIdle(ctx)
	})
}

// Close implements [engine.Driver].
func (d *driver) Close() error {
	if d.manual != nil && d.InTransaction() {
		d.discardManual()
	}
	return d.Driver.Close()
}

func (d *driver) discardManual() {
	d.manual.stop()
	if d.InTransaction() {
		_ = d.Driver.Rollback(context.Background())
	}
}

func (d *driver) checkManualIdle(ctx context.Context) error {
	if err := postgres.CheckPinnedIdleAndReleaseLocks(ctx, &d.Driver); err != nil {
		return err
	}
	if err := d.expectManualBackend(ctx, manualBackend); err != nil {
		return err
	}
	return postgres.CheckPinnedIdle(ctx, &d.Driver)
}

func (d *driver) checkManualActive(ctx context.Context) error {
	if err := postgres.CheckPinnedTransaction(ctx, &d.Driver, false); err != nil {
		return err
	}
	if err := d.expectManualBackend(ctx, manualWritableBackend); err != nil {
		return err
	}
	return postgres.CheckPinnedTransaction(ctx, &d.Driver, false)
}

func (d *driver) expectManualBackend(ctx context.Context, sql string) error {
	pid, err := d.manualScalar(ctx, sql)
	if err != nil || pid != d.manual.pid {
		return errors.Join(errManualState, err)
	}
	return nil
}

func (d *driver) manualScalar(ctx context.Context, sql string) (string, error) {
	rs, err := d.Driver.QueryWithOptions(ctx, sql, cursor.ScanOptions{MaxRows: 2})
	if err != nil {
		return "", err
	}
	if len(rs.Rows) != 1 || len(rs.Rows[0]) != 1 || rs.Rows[0][0].Text == "" {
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
		var target *pgconn.PgError
		if errors.As(err, &target) && target.Code == "40003" {
			d.manual.stop()
		}
		return nil, err
	}
	if err := d.checkManualActive(ctx); err != nil {
		// Do not let savepoint recovery turn unconfirmed state into a reusable
		// transaction. The runtime will discard this connection.
		d.manual.stop()
		return nil, err
	}
	return r, nil
}

type manualConnection struct {
	stop func()
	pid  string
}

func (d *driver) controlManual(ctx context.Context, op func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, manualControlTimeout)
	defer cancel()
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		d.manual.stop()
		close(done)
	})
	err := ctx.Err()
	if err == nil {
		err = op(ctx)
	}
	if !stop() {
		<-done
	}
	if err = errors.Join(err, ctx.Err()); err != nil {
		d.discardManual()
	}
	return err
}
