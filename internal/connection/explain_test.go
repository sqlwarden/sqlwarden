package connection

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/engine/result"
)

// explainMockDriver records call order and can fail the Statement query, to
// verify RunPinned/ExecuteExplainPlan's pinning and teardown guarantees.
type explainMockDriver struct {
	mockTxDriver
	calls     []string
	failQuery bool
	// cancel, when set, runs before the call named cancelAt.
	cancel   context.CancelFunc
	cancelAt string
}

func (d *explainMockDriver) call(ctx context.Context, name string) error {
	if d.cancel != nil && d.cancelAt == name {
		d.cancel()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.calls = append(d.calls, name)
	return nil
}

func (d *explainMockDriver) Execute(ctx context.Context, sql string, args ...any) (*result.ResultSet, error) {
	if err := d.call(ctx, "exec:"+sql); err != nil {
		return nil, err
	}
	return d.mockTxDriver.Execute(ctx, sql, args...)
}

func (d *explainMockDriver) Query(ctx context.Context, sql string, args ...any) (*result.ResultSet, error) {
	if err := d.call(ctx, "query:"+sql); err != nil {
		return nil, err
	}
	if d.failQuery {
		return nil, errors.New("statement failed")
	}
	return &result.ResultSet{}, nil
}

type cancelExplainDriver struct {
	explainMockDriver
	cancelStatement              func() bool
	between, confirmed, released bool
}

func (d *cancelExplainDriver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	if d.between {
		ctx = context.WithoutCancel(ctx)
	}
	return ctx, func() bool {
		d.released = true
		return d.confirmed
	}
}

func (d *cancelExplainDriver) Execute(ctx context.Context, sql string, _ ...any) (*result.ResultSet, error) {
	d.calls = append(d.calls, sql)
	if sql == "setup" {
		d.cancelStatement()
	}
	if sql == "reset" && (!d.released || ctx.Err() != nil) {
		d.calls = append(d.calls, "unsafe reset")
	}
	return nil, ctx.Err()
}

func TestExecuteExplainPlan_CancelSetup(t *testing.T) {
	for _, tc := range []struct {
		name               string
		between, confirmed bool
		setup              []string
	}{
		{"during setup", false, true, []string{"setup", "more"}},
		{"between setup steps", true, true, []string{"setup", "more"}},
		{"before statement", true, true, []string{"setup"}},
		{"unconfirmed", false, false, []string{"setup"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &cancelExplainDriver{between: tc.between, confirmed: tc.confirmed}
			s := &Session{Conn: d}
			d.cancelStatement = s.CancelStatement
			plan := explain.Plan{Setup: tc.setup, Statement: "plan", Teardown: []string{"reset"}}
			_, err := s.ExecuteExplainPlan(t.Context(), plan, cursor.ScanOptions{})
			if !errors.Is(err, ErrStatementCanceled) || errors.Is(err, ErrStopUnconfirmed) == tc.confirmed {
				t.Errorf("error = %v, want cancellation with confirmed = %v", err, tc.confirmed)
			}
			if !slices.Equal(d.calls, []string{"setup", "reset"}) || d.rollbacks != 1 {
				t.Errorf("calls = %v, rollbacks = %d, want only setup, reset and one rollback", d.calls, d.rollbacks)
			}
		})
	}
}

func newExplainSession() (*Session, *explainMockDriver) {
	d := &explainMockDriver{}
	return &Session{ID: "s1", AccountID: "a1", ConnectionID: "c1", Conn: d}, d
}

// TestExecuteExplainPlan_PinsToOneTransaction reproduces the bug this exists
// to fix: without pinning, Setup/Statement/Teardown could land on different
// pooled connections, so a session-scoped toggle Setup sets (e.g. SQL
// Server's SET SHOWPLAN_XML ON) would have no effect on Statement. Pinning
// via a driver transaction guarantees they share a connection.
func TestExecuteExplainPlan_PinsToOneTransaction(t *testing.T) {
	s, driver := newExplainSession()
	plan := explain.Plan{
		Setup:     []string{"SET SHOWPLAN_XML ON"},
		Statement: "SELECT 1",
		Teardown:  []string{"SET SHOWPLAN_XML OFF"},
	}

	rs, err := s.ExecuteExplainPlan(context.Background(), plan, cursor.ScanOptions{})
	if err != nil {
		t.Fatalf("ExecuteExplainPlan: %v", err)
	}
	if rs == nil {
		t.Fatal("expected a result set")
	}
	want := []string{"exec:SET SHOWPLAN_XML ON", "query:SELECT 1", "exec:SET SHOWPLAN_XML OFF"}
	if len(driver.calls) != len(want) {
		t.Fatalf("calls = %v, want %v", driver.calls, want)
	}
	for i, c := range want {
		if driver.calls[i] != c {
			t.Fatalf("calls = %v, want %v", driver.calls, want)
		}
	}
	if driver.commits != 0 || driver.rollbacks != 1 {
		t.Fatalf("commits=%d rollbacks=%d, want 0 commits and 1 rollback (explain never persists)", driver.commits, driver.rollbacks)
	}
}

// TestExecuteExplainPlan_TeardownRunsOnStatementFailure ensures a
// session-scoped toggle set by Setup is never left on for later statements
// on the same connection, even when Statement itself fails.
func TestExecuteExplainPlan_TeardownRunsOnStatementFailure(t *testing.T) {
	s, driver := newExplainSession()
	driver.failQuery = true
	plan := explain.Plan{
		Setup:     []string{"SET SHOWPLAN_XML ON"},
		Statement: "SELECT bad",
		Teardown:  []string{"SET SHOWPLAN_XML OFF"},
	}

	if _, err := s.ExecuteExplainPlan(context.Background(), plan, cursor.ScanOptions{}); err == nil {
		t.Fatal("expected the statement failure to surface")
	}
	want := []string{"exec:SET SHOWPLAN_XML ON", "query:SELECT bad", "exec:SET SHOWPLAN_XML OFF"}
	if len(driver.calls) != len(want) {
		t.Fatalf("calls = %v, want %v (teardown must still run)", driver.calls, want)
	}
	for i, c := range want {
		if driver.calls[i] != c {
			t.Fatalf("calls = %v, want %v", driver.calls, want)
		}
	}
}

// A cancelled explain keeps its session, so the toggle must be reset although
// the request is over. A cancel can also hit Setup after the target ran it.
func TestExecuteExplainPlan_TeardownRunsAfterCancel(t *testing.T) {
	for _, cancelAt := range []string{"exec:SET SHOWPLAN_XML ON", "query:SELECT 1"} {
		for _, mode := range []TxMode{TxModeAuto, TxModeManual} {
			t.Run(string(mode)+"/"+cancelAt, func(t *testing.T) {
				s, driver := newExplainSession()
				if err := s.SetTransactionMode(context.Background(), mode); err != nil {
					t.Fatal(err)
				}
				if _, err := s.Execute(context.Background(), "INSERT INTO t VALUES (1)"); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				driver.cancel, driver.cancelAt = cancel, cancelAt
				plan := explain.Plan{
					Setup:     []string{"SET SHOWPLAN_XML ON"},
					Statement: "SELECT 1",
					Teardown:  []string{"SET SHOWPLAN_XML OFF"},
				}
				if _, err := s.ExecuteExplainPlan(ctx, plan, cursor.ScanOptions{}); !errors.Is(err, context.Canceled) {
					t.Fatalf("ExecuteExplainPlan = %v, want context.Canceled", err)
				}
				if last := driver.calls[len(driver.calls)-1]; last != "exec:SET SHOWPLAN_XML OFF" {
					t.Fatalf("calls = %v, want the teardown last", driver.calls)
				}
				if open := driver.InTransaction(); open != (mode == TxModeManual) {
					t.Fatalf("transaction open = %v", open)
				}
			})
		}
	}
}

// TestExecuteExplainPlan_ReusesOpenManualTransaction covers a user who
// already has a manual transaction open: RunPinned must not begin (or roll
// back) a second, wrapper transaction — that would silently discard the
// user's real transaction. Statements already share one pinned connection
// via the open transaction, so ExecuteExplainPlan should just run directly
// against it.
func TestExecuteExplainPlan_ReusesOpenManualTransaction(t *testing.T) {
	s, driver := newExplainSession()
	_ = s.SetTransactionMode(context.Background(), TxModeManual)
	if _, err := s.Execute(context.Background(), "INSERT INTO t VALUES (1)"); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	plan := explain.Plan{
		Setup:     []string{"SET SHOWPLAN_XML ON"},
		Statement: "SELECT 1",
		Teardown:  []string{"SET SHOWPLAN_XML OFF"},
	}
	if _, err := s.ExecuteExplainPlan(context.Background(), plan, cursor.ScanOptions{}); err != nil {
		t.Fatalf("ExecuteExplainPlan: %v", err)
	}

	if driver.rollbacks != 0 {
		t.Fatalf("rollbacks = %d, want 0 (must not touch the user's own open transaction)", driver.rollbacks)
	}
	if !driver.InTransaction() {
		t.Fatal("the user's manual transaction must still be open after ExecuteExplainPlan")
	}
}
