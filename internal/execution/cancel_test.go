package execution

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/result"
)

// blockingDriver has no cancel.StatementCanceler capability. Its statements
// run until their context is done.
type blockingDriver struct {
	engine.Driver
	started chan struct{}
}

func (d *blockingDriver) Connect(context.Context, engine.ConnectionConfig) error { return nil }
func (d *blockingDriver) Close() error                                           { return nil }
func (d *blockingDriver) Ping(context.Context) error                             { return nil }

func (d *blockingDriver) block(ctx context.Context) (*result.ResultSet, error) {
	select {
	case d.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (d *blockingDriver) Query(ctx context.Context, _ string, _ ...any) (*result.ResultSet, error) {
	return d.block(ctx)
}

func (d *blockingDriver) Execute(ctx context.Context, _ string, _ ...any) (*result.ResultSet, error) {
	return d.block(ctx)
}

func init() {
	engine.Register(engine.Registration{
		ID:          "nocancel",
		DisplayName: "No statement cancel",
		Dialect:     engine.DialectSQLite,
		New:         func() engine.Driver { return &blockingDriver{started: make(chan struct{}, 1)} },
	})
}

func openNoCancel(t *testing.T) (*LocalRuntime, SessionInfo, *blockingDriver) {
	t.Helper()
	r, p := newTestRuntime(t, allowAll())
	p.creds = credentials.Credentials{Driver: "nocancel", DSN: "x"}
	info := mustOpen(t, r, baseScope)
	sess, err := r.session(baseScope, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sess.CancelsStatements() {
		t.Fatal("fixture driver must not implement statement cancel")
	}
	return r, info, sess.Conn.(*blockingDriver)
}

func TestCancelledStatementWithoutCapabilityDiscardsSession(t *testing.T) {
	r, info, _ := openNoCancel(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := r.Execute(ctx, baseScope, ExecuteRequest{SessionID: info.ID, SQL: "update t set x = 1"})
	requireFailure(t, err, FailureExecutionOutcomeUnknown)
	_, err = r.Get(context.Background(), baseScope, info.ID)
	requireNotFound(t, err)
}

func TestCancelWithoutCapabilityClosesSession(t *testing.T) {
	r, info, d := openNoCancel(t)
	done := make(chan error, 1)
	go func() {
		_, err := r.Query(context.Background(), baseScope, QueryRequest{SessionID: info.ID, SQL: "select 1"})
		done <- err
	}()
	<-d.started

	if err := r.Cancel(context.Background(), baseScope, info.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("interrupted query = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Cancel did not interrupt the running statement")
	}
	_, err := r.Get(context.Background(), baseScope, info.ID)
	requireNotFound(t, err)
}

const slowSQLiteQuery = "with recursive c(x) as (select 1 union all select x + 1 from c where x < 5000000000) select count(*) from c"

func TestCancelInterruptsRunningStatementAndKeepsTransaction(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	if _, err := r.SetMode(ctx, baseScope, info.ID, TxModeManual); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Execute(ctx, baseScope, ExecuteRequest{SessionID: info.ID, SQL: "insert into t values (4, 'd')"}); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: slowSQLiteQuery})
		done <- err
	}()
	var err error
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(30 * time.Second)
wait:
	for {
		select {
		case err = <-done:
			break wait
		case <-tick.C:
			if cErr := r.Cancel(ctx, baseScope, info.ID); cErr != nil {
				t.Fatal(cErr)
			}
		case <-timeout:
			t.Fatal("Cancel did not interrupt the running statement")
		}
	}
	if !errors.Is(err, connection.ErrStatementCanceled) || !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted query = %v, want ErrStatementCanceled", err)
	}

	status, err := r.Status(ctx, baseScope, info.ID)
	if err != nil || !status.Open {
		t.Fatalf("Status after Cancel = %+v, %v, want the transaction kept", status, err)
	}
	if _, err := r.Commit(ctx, baseScope, info.ID); err != nil {
		t.Fatalf("Commit after Cancel: %v", err)
	}
	res, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t"})
	if err != nil || len(res.Result.Rows) != 4 {
		t.Fatalf("rows after commit = %+v, %v, want 4", res, err)
	}
}
