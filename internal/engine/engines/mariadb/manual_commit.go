package mariadb

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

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

var errManualState = errors.New("mariadb: could not confirm managed transaction state")

const (
	manualMode           = "STRICT_TRANS_TABLES,NO_ENGINE_SUBSTITUTION"
	manualAnchor         = "sqlwarden_manual_anchor"
	manualControlTimeout = 5 * time.Second
)

// PinManualCommit implements [transaction.ManualCommitSession].
func (d *driver) PinManualCommit(ctx context.Context) error {
	if d.manual != nil {
		return errManualState
	}
	d.manual = &manualConnection{}
	if err := d.manual.control(ctx, func(ctx context.Context) error {
		if err := mysql.PinDedicatedSession(ctx, &d.Driver, d.manual.dial); err != nil {
			return err
		}
		const setup = "SET SESSION autocommit=1, SESSION completion_type=0, SESSION sql_mode='" + manualMode + "'"
		if _, err := d.Execute(ctx, setup); err != nil {
			return err
		}
		if _, err := d.Execute(ctx, "SET NAMES utf8mb4"); err != nil {
			return err
		}
		if err := mysql.ProbePinnedSession(ctx, &d.Driver, "SELECT CONNECTION_ID()", &d.manual.id); err != nil {
			return err
		}
		return d.checkManualIdle(ctx)
	}); err != nil {
		return err
	}
	if err := d.BeginTx(ctx); err != nil {
		return err
	}
	name := transaction.NewSavepointName(0)
	probe := d.Savepoint(ctx, name)
	if probe == nil {
		probe = d.RollbackToSavepoint(ctx, name)
	}
	return errors.Join(probe, d.Rollback(context.WithoutCancel(ctx)))
}

func (d *driver) checkManualState(ctx context.Context, active bool) error {
	var id int64
	var tx, ready bool
	const state = "SELECT CONNECTION_ID(), @@session.in_transaction, @@session.autocommit = 1" +
		" AND @@session.completion_type = 'NO_CHAIN' AND @@session.sql_mode = '" + manualMode + "'" +
		" AND @@session.character_set_client = 'utf8mb4' AND @@session.character_set_connection = 'utf8mb4'"
	if err := mysql.ProbePinnedSession(ctx, &d.Driver, state, &id, &tx, &ready); err != nil {
		return err
	}
	if id <= 0 || id != d.manual.id || tx != active || !ready {
		return errManualState
	}
	return nil
}

func (d *driver) checkManualIdle(ctx context.Context) error {
	if err := d.checkManualState(ctx, false); err != nil {
		return err
	}
	var released int
	return mysql.ProbePinnedSession(ctx, &d.Driver, "SELECT RELEASE_ALL_LOCKS()", &released)
}

// BeginTx implements [transaction.Controller].
func (d *driver) BeginTx(ctx context.Context) error {
	if d.manual == nil {
		return d.Driver.BeginTx(ctx)
	}
	err := d.manual.control(ctx, func(probe context.Context) error {
		// The Go transaction must survive the request. The transport bounds
		// BEGIN independently of the context that owns the transaction.
		if err := d.Driver.BeginTx(context.WithoutCancel(probe)); err != nil {
			return err
		}
		if err := d.checkManualState(probe, true); err != nil {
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
		if err := d.checkManualState(ctx, true); err != nil {
			return err
		}
		// A new server transaction cannot have the original savepoint.
		if _, err := d.Execute(ctx, "RELEASE SAVEPOINT `"+manualAnchor+"`"); err != nil {
			return err
		}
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

// StatementContext implements [cancel.StatementCanceler]. Manual sessions let
// the Go driver close the socket on cancellation. Without a server answer the
// runtime must not assume the statement or transaction state is known.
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
	if err := d.manual.control(ctx, func(ctx context.Context) error { return d.checkManualState(ctx, true) }); err != nil {
		// Keep the Go transaction until recovery runs. Without a transport
		// its rollback cannot be confirmed, so the runtime discards it.
		d.manual.discard()
		return nil, err
	}
	return r, nil
}

// manualConnection owns only the pinned socket, not the connections used to
// cancel statements. The Go driver's Commit and Rollback do not take contexts.
type manualConnection struct {
	mu   sync.Mutex
	conn net.Conn
	lost bool
	id   int64
}

func (m *manualConnection) dial(ctx context.Context, network, address string) (net.Conn, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lost || m.conn != nil {
		_ = c.Close()
		return nil, errManualState
	}
	m.conn = c
	return c, nil
}

func (m *manualConnection) discard() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lost = true
	if m.conn != nil {
		_ = m.conn.Close()
		m.conn = nil
	}
}

func (m *manualConnection) control(ctx context.Context, op func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, manualControlTimeout)
	defer cancel()
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		m.discard()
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
