package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.ManualCommitSession = (*Driver)(nil)

var errManualState = errors.New("sqlserver: could not confirm managed transaction state")

// PinManualCommit implements [transaction.ManualCommitSession]. It probes a
// full savepoint recovery and rollback before the database session can be used.
func (d *Driver) PinManualCommit(ctx context.Context) error {
	if d.native || d.pinned != nil || d.currentTx != nil || d.manualPool == nil {
		return errManualState
	}
	// A dedicated pool lets a deadline close the pinned transport without
	// waiting on database/sql or interrupting another user of the pool.
	db, wire := d.manualPool()
	_ = d.db.Close()
	d.db, d.manual = db, wire
	if err := d.manualControl(ctx, func(ctx context.Context) error {
		if err := d.PinAutoCommit(ctx); err != nil {
			return err
		}
		_, err := d.pinned.ExecContext(ctx, "SET QUOTED_IDENTIFIER ON")
		return err
	}); err != nil {
		return err
	}
	name := transaction.NewSavepointName(0)
	if err := d.BeginTx(ctx); err != nil {
		return err
	}
	if err := d.Savepoint(ctx, name); err != nil {
		_ = d.Rollback(context.WithoutCancel(ctx))
		return err
	}
	if err := d.RollbackToSavepoint(ctx, name); err != nil {
		_ = d.Rollback(context.WithoutCancel(ctx))
		return err
	}
	return d.Rollback(ctx)
}

func newManualPool(params msdsn.Config) (*sql.DB, *manualTransport) {
	wire := &manualTransport{dialer: net.Dialer{KeepAlive: params.KeepAlive}}
	params.LogFlags = 0
	inner := mssql.NewConnectorConfig(params)
	inner.Dialer = wire
	db := sql.OpenDB(connector{Connector: inner, abort: wire.discard})
	db.SetMaxOpenConns(1)
	return db, wire
}

// manualTransport controls the socket independently of database/sql. Closing
// sql.Conn would wait for the TDS transaction operation that needs stopping.
type manualTransport struct {
	dialer  net.Dialer
	mu      sync.Mutex
	sockets []net.Conn
	lost    bool
}

// DialContext implements [mssql.Dialer].
func (w *manualTransport) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if !strings.HasPrefix(network, "tcp") && !strings.HasPrefix(network, "udp") {
		return nil, errManualState
	}
	c, err := w.dialer.DialContext(ctx, network, address)
	if err != nil || strings.HasPrefix(network, "udp") {
		return c, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lost {
		_ = c.Close()
		return nil, errManualState
	}
	w.sockets = append(w.sockets, c)
	return c, nil
}

func (w *manualTransport) discard() {
	w.mu.Lock()
	w.lost = true
	sockets := w.sockets
	w.sockets = nil
	w.mu.Unlock()
	for _, c := range sockets {
		_ = c.Close()
	}
}

func (w *manualTransport) watch(ctx context.Context) func() bool {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		w.discard()
	})
	return func() bool {
		if stop() {
			return true
		}
		<-done
		return false
	}
}

func (d *Driver) manualControl(ctx context.Context, run func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, cancelAnswerTimeout)
	defer cancel()
	answered := d.manual.watch(ctx)
	err := run(ctx)
	if !answered() || ctx.Err() != nil {
		d.manual.discard()
		return errors.Join(errManualState, ctx.Err())
	}
	return err
}

func (d *Driver) beginManual(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := d.manualControl(ctx, func(ctx context.Context) error {
		// database/sql must not roll back when the opening request ends.
		tx, err := d.pinned.BeginTx(context.WithoutCancel(ctx), nil)
		if err != nil {
			return err
		}
		d.currentTx = tx
		return d.checkManualOpen(ctx)
	})
	if err != nil {
		d.discardManual()
	}
	return err
}

func (d *Driver) checkManualOpen(ctx context.Context) error {
	return d.manualControl(ctx, func(ctx context.Context) error {
		var depth, state, options int
		var id int64
		// IMPLICIT_TRANSACTIONS must remain off and QUOTED_IDENTIFIER on.
		const check = "SELECT @@TRANCOUNT, XACT_STATE(), @@OPTIONS & 258, CURRENT_TRANSACTION_ID()"
		if err := d.currentTx.QueryRowContext(ctx, check).Scan(&depth, &state, &options, &id); err != nil {
			return err
		}
		if depth != 1 || state != 1 || options != 256 || id <= 0 || d.manualTxID != 0 && d.manualTxID != id {
			return fmt.Errorf("%w: active transaction check (depth %d, state %d, options %d)", errManualState, depth, state, options)
		}
		d.manualTxID = id
		return nil
	})
}

func (d *Driver) finishManual(ctx context.Context, commit bool) error {
	if commit && d.checkManualOpen(ctx) != nil {
		d.discardManual()
		return errManualState
	}
	tx := d.currentTx
	d.currentTx, d.manualTxID = nil, 0
	err := d.manualControl(ctx, func(ctx context.Context) error {
		if commit {
			if err := tx.Commit(); err != nil {
				return err
			}
		} else if err := tx.Rollback(); err != nil && !alreadyRolledBack(err) {
			return err
		}
		// XACT_STATE() can include the probe's system transaction even when
		// there is no user transaction left on the connection.
		var depth, options int
		if err := d.pinned.QueryRowContext(ctx, "SELECT @@TRANCOUNT, @@OPTIONS & 258").Scan(&depth, &options); err != nil {
			return err
		}
		if depth != 0 || options != 256 {
			return fmt.Errorf("%w: idle transaction check (depth %d, options %d)", errManualState, depth, options)
		}
		return nil
	})
	if err != nil {
		d.manual.discard()
	}
	return err
}

func (d *Driver) discardManual() {
	d.manual.discard()
	if tx := d.currentTx; tx != nil {
		_ = tx.Rollback()
		d.currentTx, d.manualTxID = nil, 0
	}
}

func (d *Driver) verifyManualOpen(ctx context.Context) error {
	if d.manual == nil || d.currentTx == nil {
		return nil
	}
	if err := d.checkManualOpen(ctx); err != nil {
		d.manual.discard()
		return errManualState
	}
	return nil
}
