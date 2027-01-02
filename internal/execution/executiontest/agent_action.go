package executiontest

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/enginetest"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution"
)

// AgentAction describes a writable target and the statements used to check its protection.
type AgentAction struct {
	Driver, DSN             string
	Read, Disable, Script   string
	Plan                    string
	Writes, Refused         []string
	Unchanged               func(*testing.T)
	Slow, Running, Sessions string
}

// Resolve supplies the test target to the local runtime.
func (a AgentAction) Resolve(context.Context, credentials.ConnectionRef) (credentials.Credentials, error) {
	return credentials.Credentials{Driver: a.Driver, DSN: a.DSN}, nil
}

// Check allows the test container or local file.
func (a AgentAction) Check(context.Context, string, string) error { return nil }

// RunAgentAction checks the registered driver and the runtime against the same target.
// admin observes the server from outside the agent session.
func RunAgentAction(t *testing.T, admin *sql.DB, a AgentAction) {
	t.Helper()
	a.checkDriver(t)
	rt := execution.NewLocal(execution.LocalConfig{Credentials: a, Policy: a, IdleTimeout: time.Hour})
	defer rt.Shutdown()
	ctx := t.Context()
	scope := execution.Scope{AccountID: "1", OrgID: "1", WorkspaceID: "1", ConnectionID: "1"}
	editor := open(t, rt, scope)
	scope.GrantID = "g"
	fx := Fixture{Scope: scope, SlowQuery: a.Slow}
	if a.Running != "" {
		fx.RunningStatements = func(t testing.TB, _ execution.Scope) int { return agentCount(t, admin, a.Running) }
	}
	for _, stream := range []bool{false, true} {
		s := a.open(t, rt, fx)
		req := execution.QueryRequest{SessionID: editor.ID, SQL: a.Read, UseCursor: stream}
		normal, err := rt.Query(ctx, editor.Scope, req)
		if err != nil || len(normal.Result.Rows) != 1 {
			t.Fatalf("editor read: %T", err)
		}
		req.SessionID = s.id
		got, err := rt.Query(ctx, scope, req)
		if err != nil || !reflect.DeepEqual(normal.Result.Rows, got.Result.Rows) {
			t.Fatalf("cursor=%t: agent action changed values, error %T", stream, err)
		}
		if a.Plan != "" && stream {
			a.checkPlan(t, rt, scope, req)
		}
		req.SQL = a.Disable
		if _, err = rt.Query(ctx, scope, req); err != nil {
			t.Fatalf("session setting: %T", err)
		}
		for i, q := range a.Refused {
			req.SQL = q
			if _, err = rt.Query(ctx, scope, req); err == nil {
				t.Fatalf("cursor=%t: accepted statement %d", stream, i)
			}
			a.Unchanged(t)
		}
		for i, q := range a.Writes {
			req.SQL = q
			if _, err = rt.Query(ctx, scope, req); !errors.Is(err, execution.ErrReadOnlyViolation) {
				t.Fatalf("cursor=%t, write %d: %T, want read-only violation", stream, i, err)
			}
			a.Unchanged(t)
		}
		if err := rt.Close(ctx, scope, s.id); err != nil {
			t.Fatal("close agent session")
		}
	}
	if err := rt.Close(ctx, editor.Scope, editor.ID); err != nil {
		t.Fatal("close editor")
	}
	a.stops(t, rt, fx)
	if a.Sessions != "" {
		deadline := time.Now().Add(stopTimeout)
		for agentCount(t, admin, a.Sessions) != 0 {
			if time.Now().After(deadline) {
				t.Fatal("agent session still open on target")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func (a AgentAction) checkPlan(t *testing.T, rt execution.Runtime, scope execution.Scope, req execution.QueryRequest) {
	t.Helper()
	req.SQL = a.Plan
	req.RequireCursor = true
	plan, err := rt.Query(t.Context(), scope, req)
	if err != nil || len(plan.Result.Rows) == 0 {
		t.Fatalf("read-only plan: %T", err)
	}
	if err := rt.CloseCursor(t.Context(), scope, req.SessionID, plan.CursorID); err != nil {
		t.Fatalf("close plan: %T", err)
	}
}

func agentCount(t testing.TB, db *sql.DB, q string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), q).Scan(&n); err != nil {
		t.Fatalf("observe agent session: %T", err)
	}
	return n
}

func (a AgentAction) checkDriver(t *testing.T) {
	ctx := t.Context()
	d, err := engine.New(a.Driver)
	if err != nil {
		t.Fatal("missing engine")
	}
	ro, ok := d.(engine.ReadOnlyDriver)
	if !ok {
		t.Fatal("agent actions not supported")
	}
	if err := d.Connect(ctx, engine.ConnectionConfig{Driver: a.Driver, DSN: a.DSN}); err != nil {
		t.Fatalf("connect: %T", err)
	}
	defer func() { _ = d.Close() }()
	enginetest.RunReadOnlyContract(t, ro, a.Writes[0], a.Script, a.Unchanged)
	tx := d.(transaction.Controller)
	if err := tx.BeginTx(ctx); err != nil {
		t.Fatal("begin manual transaction")
	}
	if _, err := ro.ReadOnly(); !errors.Is(err, engine.ErrReadOnlyTransactionOpen) {
		t.Fatal("accepted open transaction")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal("rollback manual transaction")
	}
}

func (a AgentAction) open(t *testing.T, rt execution.Runtime, fx Fixture) cancelSession {
	info, err := rt.Open(t.Context(), execution.OpenRequest{Scope: fx.Scope, Ephemeral: true, ReadOnly: true, AgentLimits: execution.AgentSessionLimits{PerGrant: 2, PerAccount: 4, PerConnection: 20}})
	if err != nil {
		t.Fatalf("open agent session: %T", err)
	}
	return cancelSession{rt: rt, scope: fx.Scope, id: info.ID, fx: fx}
}

func (a AgentAction) stops(t *testing.T, rt execution.Runtime, fx Fixture) {
	for _, how := range []string{"cancel", "deadline", "close"} {
		s := a.open(t, rt, fx)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		done := s.start(ctx, t, func(ctx context.Context) error {
			_, err := rt.Query(ctx, s.scope, execution.QueryRequest{SessionID: s.id, SQL: fx.slowQuery(), UseCursor: how != "deadline"})
			return err
		})
		want := context.Canceled
		switch how {
		case "cancel":
			cancel()
		case "deadline":
			want = context.DeadlineExceeded
		case "close":
			if err := rt.Close(t.Context(), s.scope, s.id); err != nil {
				t.Fatal("close running agent action")
			}
		}
		err := awaitStopped(t, done)
		cancel()
		if !errors.Is(err, want) || errors.Is(err, execution.ErrStopUnconfirmed) {
			t.Fatalf("%s: %T, want confirmed stop", how, err)
		}
		s.requireNothingRunning(t)
		if err := rt.Close(t.Context(), s.scope, s.id); err != nil {
			t.Fatal("close stopped agent action")
		}
	}
}
