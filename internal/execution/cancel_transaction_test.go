package execution

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

// slowSQL runs until its context is done. Every other statement ends at once.
const slowSQL = "SELECT slow"

// txDriver has transactions, savepoints and cursors, but no
// cancel.StatementCanceler. DDL commits its transaction.
type txDriver struct {
	engine.Driver
	open    bool
	started chan struct{}
	// hold makes a slow statement ignore its context until hold is closed, like a
	// driver that cannot interrupt a fetch.
	hold chan struct{}
	// active counts the running calls, and closedWhile is what it was at Close.
	active      atomic.Int32
	closedWhile atomic.Int32
	closed      atomic.Bool
}

func newTxDriver() *txDriver { return &txDriver{started: make(chan struct{}, 1)} }

var (
	_ transaction.SavepointController = (*txDriver)(nil)
	_ transaction.DDLCommitter        = (*txDriver)(nil)
	_ cursor.QueryCursorDriver        = (*txDriver)(nil)
)

func (d *txDriver) Connect(context.Context, engine.ConnectionConfig) error     { return nil }
func (d *txDriver) Ping(context.Context) error                                 { return nil }
func (d *txDriver) CommitsOnDDL()                                              {}
func (d *txDriver) BeginTx(context.Context) error                              { d.open = true; return nil }
func (d *txDriver) Commit(context.Context) error                               { d.open = false; return nil }
func (d *txDriver) Rollback(context.Context) error                             { d.open = false; return nil }
func (d *txDriver) InTransaction() bool                                        { return d.open }
func (d *txDriver) Savepoint(context.Context, string) error                    { return nil }
func (d *txDriver) RollbackToSavepoint(ctx context.Context, name string) error { return nil }

func (d *txDriver) Close() error {
	d.closedWhile.Store(d.active.Load())
	d.closed.Store(true)
	return nil
}

func (d *txDriver) Classify(_ context.Context, req classifier.Request) (classifier.Result, error) {
	kind := classifier.KindUnknown
	switch verb, _, _ := strings.Cut(req.SQL, " "); verb {
	case "SELECT":
		kind = classifier.KindDQL
	case "UPDATE":
		kind = classifier.KindDML
	case "CREATE":
		kind = classifier.KindDDL
	}
	return classifier.Result{Kind: kind}, nil
}

func (d *txDriver) Query(ctx context.Context, sql string, _ ...any) (*result.ResultSet, error) {
	d.active.Add(1)
	defer d.active.Add(-1)
	if sql == "SELECT panic" {
		panic("driver bug")
	}
	if sql == "SELECT broken" {
		return nil, errors.New("no such column")
	}
	if sql != slowSQL {
		return &result.ResultSet{}, nil
	}
	select {
	case d.started <- struct{}{}:
	default:
	}
	if d.hold != nil {
		<-d.hold
		d.open = true // a late write to what the session reads
		return &result.ResultSet{Rows: []result.Row{{}}}, nil
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (d *txDriver) Execute(ctx context.Context, sql string, args ...any) (*result.ResultSet, error) {
	return d.Query(ctx, sql, args...)
}

func (d *txDriver) StartQuery(ctx context.Context, _ cursor.QueryRequest) (cursor.QueryCursor, error) {
	return &txCursor{d: d, ctx: ctx}, nil
}

// txCursor returns one page at once and blocks on the next.
type txCursor struct {
	d     *txDriver
	ctx   context.Context
	pages int
}

func (c *txCursor) Columns() []result.Column { return nil }
func (c *txCursor) Close() error             { return nil }
func (c *txCursor) Fetch(context.Context, cursor.ScanOptions) (*result.ResultSet, cursor.QueryCursorState, error) {
	c.pages++
	if c.pages == 1 {
		return &result.ResultSet{}, cursor.QueryCursorState{}, nil
	}
	rs, err := c.d.Query(c.ctx, slowSQL)
	return rs, cursor.QueryCursorState{Exhausted: true}, err
}

// abortingDriver cancels single statements, but its target rolls the whole
// transaction back when it stops one.
type abortingDriver struct{ *txDriver }

var _ cancel.StatementCanceler = abortingDriver{}

func (abortingDriver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	return cancel.Passthrough(ctx)
}

func (abortingDriver) RollbackToSavepoint(context.Context, string) error {
	return errors.New("no transaction is active")
}

// keepingDriver cancels single statements and keeps the transaction.
type keepingDriver struct{ *txDriver }

func (keepingDriver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	return cancel.Passthrough(ctx)
}

type waitingDriver struct{ keepingDriver }

// CanMissWaitingStatement implements [cancel.WaitingStatementCancelRisk].
func (waitingDriver) CanMissWaitingStatement() {}

func init() {
	for id, newDriver := range map[engine.EngineID]func() engine.Driver{
		"tx-waiting":   func() engine.Driver { return waitingDriver{keepingDriver{newTxDriver()}} },
		"tx-no-cancel": func() engine.Driver { return newTxDriver() },
		"tx-aborting":  func() engine.Driver { return abortingDriver{newTxDriver()} },
		"tx-keeping":   func() engine.Driver { return keepingDriver{newTxDriver()} },
	} {
		engine.Register(engine.Registration{ID: id, DisplayName: string(id), Dialect: engine.DialectSQLite, New: newDriver})
	}
}

type txSession struct {
	r       *LocalRuntime
	p       *fakeProvider
	d       *txDriver
	id      SessionID
	started <-chan struct{}
}

func openTxSession(t *testing.T, driver string, mode TxMode, statements ...string) txSession {
	t.Helper()
	r, p := newTestRuntime(t, allowAll())
	p.creds = credentials.Credentials{Driver: driver, DSN: "x"}
	info := mustOpen(t, r, baseScope)
	sess, err := r.session(baseScope, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	s := txSession{r: r, p: p, id: info.ID}
	switch d := sess.Conn.(type) {
	case *txDriver:
		s.d = d
	case abortingDriver:
		s.d = d.txDriver
	case waitingDriver:
		s.d = d.txDriver
	case keepingDriver:
		s.d = d.txDriver
	}
	s.started = s.d.started
	if _, err := r.SetMode(context.Background(), baseScope, s.id, mode); err != nil {
		t.Fatal(err)
	}
	for _, sql := range statements {
		s.exec(t, sql)
	}
	return s
}

func (s txSession) exec(t *testing.T, sql string) TxStatus {
	t.Helper()
	res, err := s.r.Execute(context.Background(), baseScope, ExecuteRequest{SessionID: s.id, SQL: sql})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res.Transaction
}

// interrupt starts run, stops it when it is running, and returns its error.
func (s txSession) interrupt(t *testing.T, byRequest bool, run func(context.Context) error) error {
	t.Helper()
	ctx, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	select {
	case <-s.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the statement did not start")
	}
	if byRequest {
		cancelRequest()
	} else if err := s.r.Cancel(context.Background(), baseScope, s.id); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the statement was not interrupted")
		return nil
	}
}

type interruption struct{ sessionClosed, rolledBack bool }

func interruptionOf(err error) interruption {
	var interrupted *InterruptedError
	if !errors.As(err, &interrupted) {
		return interruption{}
	}
	return interruption{interrupted.SessionClosed, interrupted.TransactionRolledBack}
}

func TestInterruptedStatementSaysWhatElseEnded(t *testing.T) {
	runs := map[string]func(s txSession) func(context.Context) error{
		"query": func(s txSession) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := s.r.Query(ctx, baseScope, QueryRequest{SessionID: s.id, SQL: slowSQL})
				return err
			}
		},
		"execute": func(s txSession) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := s.r.Execute(ctx, baseScope, ExecuteRequest{SessionID: s.id, SQL: slowSQL})
				return err
			}
		},
	}
	tests := []struct {
		name   string
		driver string
		mode   TxMode
		before []string
		want   interruption
	}{
		{"no capability, open transaction", "tx-no-cancel", TxModeManual, []string{"UPDATE a"}, interruption{true, true}},
		{"no capability, first statement", "tx-no-cancel", TxModeManual, nil, interruption{true, false}},
		{"no capability, auto-commit mode", "tx-no-cancel", TxModeAuto, []string{"UPDATE a"}, interruption{true, false}},
		{"the target rolls back, open transaction", "tx-aborting", TxModeManual, []string{"UPDATE a"}, interruption{false, true}},
		{"the target rolls back, first statement", "tx-aborting", TxModeManual, nil, interruption{}},
		{"the transaction is kept", "tx-keeping", TxModeManual, []string{"UPDATE a"}, interruption{}},
	}
	for _, tt := range tests {
		for name, run := range runs {
			for how, byRequest := range map[string]bool{"cancel": false, "end of the request": true} {
				t.Run(tt.name+"/"+name+"/"+how, func(t *testing.T) {
					s := openTxSession(t, tt.driver, tt.mode, tt.before...)
					err := s.interrupt(t, byRequest, run(s))
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("err = %v, want it cancelled", err)
					}
					if got := interruptionOf(err); got != tt.want {
						t.Fatalf("interruption = %+v, want %+v", got, tt.want)
					}
				})
			}
		}
	}
}

func TestInterruptedFetchSaysWhatElseEnded(t *testing.T) {
	for driver, want := range map[string]interruption{
		"tx-no-cancel": {true, true},
		"tx-aborting":  {false, true},
		"tx-keeping":   {},
	} {
		t.Run(driver, func(t *testing.T) {
			s := openTxSession(t, driver, TxModeManual, "UPDATE a")
			page, err := s.r.Query(context.Background(), baseScope, QueryRequest{SessionID: s.id, SQL: "SELECT pages", UseCursor: true, PageSize: 1})
			if err != nil {
				t.Fatal(err)
			}
			err = s.interrupt(t, false, func(ctx context.Context) error {
				_, err := s.r.Fetch(ctx, baseScope, FetchRequest{SessionID: s.id, CursorID: page.CursorID})
				return err
			})
			if got := interruptionOf(err); got != want {
				t.Fatalf("interruption = %+v (%v), want %+v", got, err, want)
			}
		})
	}
}

func TestFailedStatementIsNotAnInterruption(t *testing.T) {
	s := openTxSession(t, "tx-aborting", TxModeManual, "UPDATE a")
	_, err := s.r.Execute(context.Background(), baseScope, ExecuteRequest{SessionID: s.id, SQL: "SELECT broken"})
	if err == nil || interruptionOf(err) != (interruption{}) {
		t.Fatalf("err = %v, want a plain error", err)
	}
}

// A write that SQLite stops takes the whole transaction with it.
func TestInterruptedSQLiteWriteSaysThatTheTransactionEnded(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	if _, err := r.SetMode(context.Background(), baseScope, info.ID, TxModeManual); err != nil {
		t.Fatal(err)
	}
	interrupted := func(sql string) error {
		ctx, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer stop()
		_, err := r.Execute(ctx, baseScope, ExecuteRequest{SessionID: info.ID, SQL: sql})
		return err
	}
	write := func() {
		t.Helper()
		if _, err := r.Execute(context.Background(), baseScope, ExecuteRequest{SessionID: info.ID, SQL: "insert into t values (4, 'd')"}); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if err := interrupted(slowSQLiteQuery); err == nil || interruptionOf(err) != (interruption{}) {
		t.Fatalf("interrupted read = %v, want the transaction kept", err)
	}
	if got := interruptionOf(interrupted("insert into t with recursive c(x) as (select 1 union all select x + 1 from c where x < 5000000000) select x, 'x' from c where x < 0")); got != (interruption{rolledBack: true}) {
		t.Fatalf("interrupted write = %+v, want the transaction rolled back", got)
	}
}

func TestStatusSaysWhenACancelWouldDiscardChanges(t *testing.T) {
	ctx := context.Background()
	s := openTxSession(t, "tx-no-cancel", TxModeManual)
	require := func(what string, status TxStatus, want bool) {
		t.Helper()
		if status.CancelDiscardsChanges != want {
			t.Fatalf("after %s: CancelDiscardsChanges = %v, want %v", what, status.CancelDiscardsChanges, want)
		}
	}
	require("a read", s.exec(t, "SELECT a"), false)
	require("a change", s.exec(t, "UPDATE a"), true)
	require("another read", s.exec(t, "SELECT a"), true)
	require("DDL, which commits", s.exec(t, "CREATE a"), false)
	require("a statement of an unknown kind", s.exec(t, "BEGIN block"), true)
	status, err := s.r.Commit(ctx, baseScope, s.id)
	if err != nil {
		t.Fatal(err)
	}
	require("a commit", status, false)
	require("a change in the next transaction", s.exec(t, "UPDATE a"), true)
	if status, err = s.r.Rollback(ctx, baseScope, s.id); err != nil {
		t.Fatal(err)
	}
	require("a rollback", status, false)
	if _, err := s.r.Execute(ctx, baseScope, ExecuteRequest{SessionID: s.id, SQL: "SELECT broken"}); err == nil {
		t.Fatal("want an error")
	}
	if status, err = s.r.Status(ctx, baseScope, s.id); err != nil {
		t.Fatal(err)
	}
	require("a failed statement", status, false)

	require("a change in auto-commit mode", openTxSession(t, "tx-no-cancel", TxModeAuto).exec(t, "UPDATE a"), false)
	for driver, want := range map[string]bool{"tx-keeping": false, "tx-waiting": true} {
		session := openTxSession(t, driver, TxModeManual)
		require("a read on "+driver, session.exec(t, "SELECT a"), false)
		require("a change on "+driver, session.exec(t, "UPDATE a"), want)
	}
}

// The statement can finish just before its cancel arrives. The cancel must then
// not cost the session, whatever the engine can do.
func TestCancelOfAnIdleSessionKeepsIt(t *testing.T) {
	s := openTxSession(t, "tx-no-cancel", TxModeManual, "UPDATE a")
	if err := s.r.Cancel(context.Background(), baseScope, s.id); err != nil {
		t.Fatal(err)
	}
	if status, err := s.r.Status(context.Background(), baseScope, s.id); err != nil || !status.Open {
		t.Fatalf("Status() = %+v, %v, want the transaction kept", status, err)
	}
}
