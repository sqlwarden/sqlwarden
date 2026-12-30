package query

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/schema"
)

type changeRuntime struct {
	*fakeRuntime
	executed, commits, rollbacks              int
	beginErr, execErr, commitErr, rollbackErr error
	afterExecute, atCommit                    func()
}

func (r *changeRuntime) SetMode(_ context.Context, _ execution.Scope, _ execution.SessionID, mode execution.TxMode) (execution.TxStatus, error) {
	r.mode = mode
	return execution.TxStatus{}, r.beginErr
}
func (r *changeRuntime) Execute(ctx context.Context, sc execution.Scope, req execution.ExecuteRequest) (execution.ExecuteResult, error) {
	r.executed++
	out, _ := r.fakeRuntime.Execute(ctx, sc, req)
	if r.afterExecute != nil {
		r.afterExecute()
	}
	return out, r.execErr
}
func (r *changeRuntime) Commit(context.Context, execution.Scope, execution.SessionID) (execution.TxStatus, error) {
	r.commits++
	if r.atCommit != nil {
		r.atCommit()
	}
	return execution.TxStatus{}, r.commitErr
}
func (r *changeRuntime) Rollback(ctx context.Context, _ execution.Scope, _ execution.SessionID) (execution.TxStatus, error) {
	r.rollbacks++
	return execution.TxStatus{}, errors.Join(ctx.Err(), r.rollbackErr)
}

func TestChangeInterruptions(t *testing.T) {
	target := errors.New("private target error")
	for _, tc := range []struct {
		name, outcome                string
		executed, commits, rollbacks int
	}{
		{"begin", "not_started", 0, 0, 0},
		{"before commit", "rolled_back", 2, 0, 1},
		{"during commit", "unknown", 2, 1, 0},
		{"after commit", "applied", 2, 1, 0},
		{"lost commit response", "unknown", 2, 1, 0},
		{"lost rollback response", "unknown", 1, 0, 1},
		{"rolled back by the target", "rolled_back", 1, 0, 0},
		{"interrupted auto-commit", "unknown", 1, 0, 0},
		{"confirmed auto-commit", "applied", 1, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := &changeRuntime{fakeRuntime: newFakeRuntime()}
			c := agentChange{RunDelegatedChangeInput: RunDelegatedChangeInput{Statements: []string{"a", "b"}}, ChangeResult: ChangeResult{Outcome: "not_started"}}
			switch tc.name {
			case "begin":
				r.beginErr = target
			case "before commit":
				r.afterExecute = func() {
					if r.executed == 2 {
						cancel()
					}
				}
			case "during commit":
				r.atCommit = cancel
				r.commitErr = context.Canceled
			case "after commit":
				r.atCommit = cancel
			case "lost commit response":
				r.commitErr = target
			case "lost rollback response":
				r.execErr = target
				r.rollbackErr = target
			case "rolled back by the target":
				r.execErr = fmt.Errorf("%w: %w", execution.ErrAgentRolledBack, target)
			case "interrupted auto-commit":
				c.Statements = c.Statements[:1]
				r.afterExecute = cancel
				r.execErr = target
			case "confirmed auto-commit":
				c.Statements = c.Statements[:1]
				r.afterExecute = cancel
			}
			err := c.run(ctx, r, agentSession{}, changeError)
			if c.Outcome != tc.outcome || r.executed != tc.executed || r.commits != tc.commits || r.rollbacks != tc.rollbacks || (err == nil) != (tc.outcome == "applied") || errors.Is(err, execution.ErrOutcomeUnknown) != (tc.outcome == "unknown") || strings.Contains(fmt.Sprint(err), "private") {
				t.Fatalf("%+v: %v, executions/commits/rollbacks = %d/%d/%d", c, err, r.executed, r.commits, r.rollbacks)
			}
		})
	}
}

func changeHarness(h *delegatedHarness) (*changeRuntime, access.Principal) {
	h.target.engine = "postgres"
	r := &changeRuntime{fakeRuntime: newFakeRuntime()}
	r.onOpen = func(info *execution.SessionInfo) error { info.Driver = h.target.engine; return nil }
	h.svc.deps.Runtime = r
	h.svc.deps.Analyzers = EngineAnalyzers{}
	p := delegatedPrincipal("g", "cred")
	p.Subject.ID = dmlUser
	g := h.grants["g"]
	g.AccountID = dmlUser
	g.Operations = []string{access.PermConnDML}
	h.grants["g"] = g
	return r, p
}

func TestChangeAdmission(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p := changeHarness(h)
		in := RunDelegatedChangeInput{ConnectionID: testConn, Statements: []string{"UPDATE one SET id=1 WHERE id=2", "CREATE TABLE two (id int)"}}
		run := func(want error, failed int) {
			t.Helper()
			out, err := h.svc.RunDelegatedChange(t.Context(), p, in)
			if !errors.Is(err, want) || out.FailedStatement != failed || out.Outcome != "not_started" || r.executed != 0 || strings.Contains(err.Error(), "secret") {
				t.Fatalf("%+v, %v", out, err)
			}
		}
		run(ErrForbidden, 2)
		in.Statements[1] = "UPDATE one SET id=2"
		run(ErrUnsafeConfirmation, 2)
		if r.calls != 0 {
			t.Fatal("opened before checking list")
		}
		in.ConfirmUnsafe = true
		r.onOpen = func(*execution.SessionInfo) error { return execution.ErrAgentSessionLimit }
		run(ErrAgentSessionLimit, 0)
		r.onOpen = func(*execution.SessionInfo) error { return errors.New("secret") }
		run(ErrChangeFailed, 0)
		r.onOpen = func(info *execution.SessionInfo) error { info.Driver = "other"; return nil }
		run(ErrUnsupportedChange, 0)
		r.onOpen = func(info *execution.SessionInfo) error {
			info.Driver = h.target.engine
			delete(h.grants, "g")
			return nil
		}
		run(ErrForbidden, 0)
		if len(r.closed) != 2 {
			t.Fatal("session not closed after recheck")
		}
	})
}

type changeSnapshots struct {
	schema.Store
	purged []int64
	err    error
}

func (s *changeSnapshots) DeleteSchemaCache(_ context.Context, id int64) error {
	s.purged = append(s.purged, id)
	return s.err
}

func TestChangeInvalidation(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p := changeHarness(h)
		p.Subject.ID = ddlUser
		g := h.grants["g"]
		g.AccountID = ddlUser
		g.Operations = []string{access.PermConnDDL}
		h.grants["g"] = g
		snapshots := &changeSnapshots{}
		h.svc.deps.Navigator = schema.NewNavigator(snapshots, nil)
		in := RunDelegatedChangeInput{ConnectionID: testConn, Statements: []string{"CREATE TABLE one (id int)", "CREATE TABLE two (id int)"}}
		for _, tc := range []struct {
			rollback, loseResponse, purgeFails bool
			outcome                            string
			purges                             int
		}{
			{true, false, false, "rolled_back", 0},
			{false, false, false, "applied", 1},
			{false, false, true, "applied", 2},
			{false, true, true, "unknown", 3},
		} {
			if tc.purgeFails {
				snapshots.err = errors.New("private store error")
			}
			r.execErr = nil
			if tc.rollback {
				r.execErr = errors.New("target")
			}
			if tc.loseResponse {
				r.commitErr = errors.New("lost")
			}
			out, err := h.svc.RunDelegatedChange(t.Context(), p, in)
			if out.Outcome != tc.outcome || (err != nil) != (tc.loseResponse || tc.rollback) || len(snapshots.purged) != tc.purges {
				t.Fatalf("change %+v, %v, purges %v", out, err, snapshots.purged)
			}
		}
	})
}

func TestUnsupportedBatchDoesNotOpen(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p := changeHarness(h)
		h.target.engine = "mysql"
		out, err := h.svc.RunDelegatedChange(t.Context(), p, RunDelegatedChangeInput{ConnectionID: testConn, Statements: []string{"INSERT INTO edits VALUES (2)", "INSERT INTO edits VALUES (3)"}})
		if !errors.Is(err, ErrUnsupportedChange) || out.Outcome != "not_started" || r.calls != 0 {
			t.Fatalf("batch %+v: %v, runtime calls %d", out, err, r.calls)
		}
	})
}

func TestChangeRateAndEvent(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p := changeHarness(h)
		h.policy.policy.AgentMaxActionsPerMinute = 2
		var events []audit.Event
		h.svc.deps.Audit = audit.WriterFunc(func(_ context.Context, e audit.Event) error { events = append(events, e); return nil })
		in := RunDelegatedChangeInput{ConnectionID: testConn, Statements: []string{"UPDATE secret SET id=2 WHERE id=1", "DELETE FROM secret WHERE id=2"}}
		out, err := h.svc.RunDelegatedChange(t.Context(), p, in)
		if err != nil || out.Outcome != "applied" {
			t.Fatal(out, err)
		}

		r.commitErr = errors.New("secret")
		out, err = h.svc.RunDelegatedChange(t.Context(), p, in)
		if !errors.Is(err, execution.ErrOutcomeUnknown) || out.Outcome != "unknown" {
			t.Fatal(out, err)
		}
		_, err = h.svc.RunDelegatedChange(t.Context(), p, in)
		var rate *AgentActionRateError
		if !errors.As(err, &rate) || len(events) != 2 || r.executed != 4 || strings.Contains(fmt.Sprint(events), "secret") {
			t.Fatalf("events %+v, %v", events, err)
		}
		m := events[0].Metadata
		if m["permission"] != access.PermConnDML || m["mode"] != "apply" || m["result"] != "applied" || m["statement_count"] != "2" || m["rows"] != "6" || events[1].DecisionReason != "unknown" || events[1].Metadata["mode"] != "apply" {
			t.Fatalf("events %+v", events)
		}
	})
}
