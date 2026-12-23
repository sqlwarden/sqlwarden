package execution

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

// drainingDriver has cursors and transactions, but no statement cancel, like
// SQL Server and Oracle. Closing a cursor reads the rest of its result, which
// ends when drained is closed or the statement's context is done.
type drainingDriver struct {
	blockingDriver
	inTx    bool
	commits int
	drained chan struct{}
}

func (d *drainingDriver) Query(context.Context, string, ...any) (*result.ResultSet, error) {
	return &result.ResultSet{}, nil
}

func (d *drainingDriver) Execute(context.Context, string, ...any) (*result.ResultSet, error) {
	return &result.ResultSet{}, nil
}

func (d *drainingDriver) BeginTx(context.Context) error { d.inTx = true; return nil }
func (d *drainingDriver) Commit(context.Context) error {
	d.inTx = false
	d.commits++
	return nil
}
func (d *drainingDriver) Rollback(context.Context) error { d.inTx = false; return nil }
func (d *drainingDriver) InTransaction() bool            { return d.inTx }

func (d *drainingDriver) Savepoint(context.Context, string) error           { return nil }
func (d *drainingDriver) RollbackToSavepoint(context.Context, string) error { return nil }

func (d *drainingDriver) StartQuery(ctx context.Context, _ cursor.QueryRequest) (cursor.QueryCursor, error) {
	return &drainingCursor{ctx: ctx, driver: d}, nil
}

var (
	_ transaction.SavepointController = (*drainingDriver)(nil)
	_ cursor.QueryCursorDriver        = (*drainingDriver)(nil)
)

type drainingCursor struct {
	ctx    context.Context
	driver *drainingDriver
}

func (c *drainingCursor) Columns() []result.Column { return nil }
func (c *drainingCursor) Fetch(context.Context, cursor.ScanOptions) (*result.ResultSet, cursor.QueryCursorState, error) {
	return &result.ResultSet{}, cursor.QueryCursorState{}, nil
}
func (c *drainingCursor) Close() error {
	select {
	case <-c.driver.drained:
	case <-c.ctx.Done():
	}
	return nil
}

func init() {
	engine.Register(engine.Registration{
		ID:          "draining",
		DisplayName: "No statement cancel, with cursors",
		Dialect:     engine.DialectSQLite,
		New:         func() engine.Driver { return &drainingDriver{drained: make(chan struct{})} },
	})
}

// Cancel normally discards the session of an engine without statement cancel.
// While the session only waits for a cursor, that would cost the user the open
// transaction for nothing.
func TestCancelEndsAWaitForACursorAndKeepsTheSession(t *testing.T) {
	ctx := context.Background()
	r, p := newTestRuntime(t, allowAll())
	p.creds = credentials.Credentials{Driver: "draining", DSN: "x"}
	info := mustOpen(t, r, baseScope)
	sess, err := r.session(baseScope, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := sess.Conn.(*drainingDriver)
	if _, err := r.SetMode(ctx, baseScope, info.ID, TxModeManual); err != nil {
		t.Fatal(err)
	}
	query, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select 1", UseCursor: true})
	if err != nil || query.CursorID == "" {
		t.Fatalf("Query() = %+v, %v, want an open cursor", query, err)
	}

	for name, run := range map[string]func() error{
		"execute": func() error {
			_, err := r.Execute(ctx, baseScope, ExecuteRequest{SessionID: info.ID, SQL: "update t set x = 1"})
			return err
		},
		"commit": func() error { _, err := r.Commit(ctx, baseScope, info.ID); return err },
	} {
		done := make(chan error, 1)
		go func() { done <- run() }()
		// Not Runtime.Cancel until something waits: it discards an idle session.
		for deadline := time.Now().Add(5 * time.Second); !sess.CancelWait(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s does not wait for the cursor", name)
			}
		}
		if err := <-done; !errors.Is(err, ErrNotStarted) || errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("%s after a canceled wait = %v, want ErrNotStarted", name, err)
		}
		status, err := r.Status(ctx, baseScope, info.ID)
		if err != nil || !status.Open || d.commits != 0 {
			t.Fatalf("Status() after %s = %+v, %v, want the session and its transaction kept", name, status, err)
		}
	}

	close(d.drained)
	if status, err := r.Commit(ctx, baseScope, info.ID); err != nil || status.Open || d.commits != 1 {
		t.Fatalf("Commit() after the cursor ended = %+v, %v", status, err)
	}
}

func TestRuntimeCancelPrefersEndingAWait(t *testing.T) {
	ctx := context.Background()
	r, p := newTestRuntime(t, allowAll())
	p.creds = credentials.Credentials{Driver: "draining", DSN: "x"}
	info := mustOpen(t, r, baseScope)
	if _, err := r.SetMode(ctx, baseScope, info.ID, TxModeManual); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select 1", UseCursor: true}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := r.Commit(ctx, baseScope, info.ID); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("Commit() = %v, want it to wait for the cursor", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := r.Cancel(ctx, baseScope, info.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrNotStarted) {
		t.Fatalf("canceled Commit() = %v, want ErrNotStarted", err)
	}
	if _, err := r.Get(ctx, baseScope, info.ID); err != nil {
		t.Fatalf("Get() after Cancel = %v, want the session kept", err)
	}
}
