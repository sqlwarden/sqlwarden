package connection

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/result"
)

// cancelingTxDriver is a transactional driver with the statement-cancel
// capability whose Execute blocks until its context is done while block is
// set.
type cancelingTxDriver struct {
	mockTxDriver
	block       bool
	started     chan struct{}
	recoveryErr []error
}

var _ cancel.StatementCanceler = (*cancelingTxDriver)(nil)

func (d *cancelingTxDriver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	return cancel.Passthrough(ctx)
}

func (d *cancelingTxDriver) Execute(ctx context.Context, sql string, args ...any) (*result.ResultSet, error) {
	if d.block {
		d.block = false
		close(d.started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return d.mockTxDriver.Execute(ctx, sql, args...)
}

func (d *cancelingTxDriver) RollbackToSavepoint(ctx context.Context, name string) error {
	d.recoveryErr = append(d.recoveryErr, ctx.Err())
	return d.mockTxDriver.RollbackToSavepoint(ctx, name)
}

func newCancelingSession(t *testing.T) (*Session, *cancelingTxDriver) {
	t.Helper()
	d := &cancelingTxDriver{started: make(chan struct{})}
	s := &Session{ID: "s1", AccountID: "a1", ConnectionID: "c1", Conn: d}
	if err := s.SetTransactionMode(context.Background(), TxModeManual); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execute(context.Background(), "INSERT INTO t VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	return s, d
}

func runBlocked(ctx context.Context, t *testing.T, s *Session, d *cancelingTxDriver) <-chan error {
	t.Helper()
	d.block = true
	done := make(chan error, 1)
	go func() {
		_, err := s.Execute(ctx, "UPDATE t SET x = 1")
		done <- err
	}()
	select {
	case <-d.started:
	case <-time.After(5 * time.Second):
		t.Fatal("statement did not start")
	}
	return done
}

func awaitErr(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("statement was not interrupted")
		return nil
	}
}

func TestCancelStatementInterruptsOnlyTheStatement(t *testing.T) {
	s, d := newCancelingSession(t)
	if !s.CancelsStatements() {
		t.Fatal("driver implements StatementCanceler")
	}
	done := runBlocked(context.Background(), t, s, d)

	if !s.CancelStatement() {
		t.Fatal("CancelStatement must report the running statement")
	}
	err := awaitErr(t, done)
	if !errors.Is(err, ErrStatementCanceled) || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want ErrStatementCanceled", err)
	}
	if len(d.recoveryErr) != 1 || d.recoveryErr[0] != nil {
		t.Fatalf("savepoint recovery contexts = %v, want one live context", d.recoveryErr)
	}
	status := s.TransactionStatus()
	if !status.Open || d.rollbacks != 0 {
		t.Fatalf("status = %+v rollbacks = %d, want the transaction kept", status, d.rollbacks)
	}
	if s.CancelStatement() {
		t.Fatal("CancelStatement with nothing running must report false")
	}
}

func TestStatementRecoveryIsDetachedFromCancelledRequest(t *testing.T) {
	s, d := newCancelingSession(t)
	ctx, cancelRequest := context.WithCancel(context.Background())
	done := runBlocked(ctx, t, s, d)
	cancelRequest()

	err := awaitErr(t, done)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrStatementCanceled) {
		t.Fatalf("err = %v, want the request's own cancellation", err)
	}
	if len(d.recoveryErr) != 1 || d.recoveryErr[0] != nil {
		t.Fatalf("savepoint recovery contexts = %v, want recovery on a live context", d.recoveryErr)
	}
	if !s.TransactionStatus().Open {
		t.Fatal("transaction must survive a cancelled request")
	}
}

func TestSessionCloseInterruptsRunningStatement(t *testing.T) {
	s, d := newCancelingSession(t)
	done := runBlocked(context.Background(), t, s, d)

	closed := make(chan struct{})
	go func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
		close(closed)
	}()
	if err := awaitErr(t, done); !errors.Is(err, ErrStatementCanceled) {
		t.Fatalf("err = %v, want ErrStatementCanceled", err)
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("close waited for the running statement")
	}
}
