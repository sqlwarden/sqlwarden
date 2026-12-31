package query

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/execution"
)

// toolHarness gives an account with conn:execute a grant limited to operations.
func toolHarness(h *delegatedHarness, operations ...string) (*sessionRuntime, access.Principal) {
	fake, p := changeHarness(h)
	p.Subject.ID = userA
	r := &sessionRuntime{changeRuntime: fake}
	h.svc.deps.Runtime = r
	h.svc.deps.Settings = sessionPolicy{h.policy}
	h.policy.policy.AgentSessionIdle, h.policy.policy.AgentTransactionIdle = execution.ReapInterval*20, execution.ReapInterval*10
	h.policy.policy.AgentMaxActionsPerMinute = 1000
	limitGrant(h, operations...)
	return r, p
}

// Query returns a complete empty result.
func (r *sessionRuntime) Query(ctx context.Context, sc execution.Scope, req execution.QueryRequest) (execution.QueryResult, error) {
	out, err := r.fakeRuntime.Query(ctx, sc, req)
	if out.Result != nil {
		out.Result.Exhausted = new(true)
	}
	return out, err
}

// closeSession also waits for the runtime, which closes in the background.
func closeSession(t *testing.T, h *delegatedHarness, p access.Principal, id string) {
	t.Helper()
	if _, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "close_session", ID: id}); err != nil {
		t.Fatalf("close: %v", err)
	}
	synctest.Wait()
}

func limitGrant(h *delegatedHarness, operations ...string) {
	g := h.grants["g"]
	g.AccountID, g.Operations = userA, operations
	h.grants["g"] = g
}

func TestDelegatedTools(t *testing.T) {
	all := []string{access.PermConnDQL, access.PermConnDML, access.PermConnDDL}
	none := ToolSupport{ToolUnavailable, ToolUnavailable, ToolUnavailable, ToolUnavailable, ToolUnavailable, SessionSupport{ToolUnavailable, ToolUnavailable, ToolUnavailable, ToolUnavailable}, ToolUnavailable}
	single := none
	single.RunQuery, single.ApplyChange = ToolSupported, ToolSupported
	single.OpenSession.WriteAuto = ToolSupported
	planned := single
	planned.ExplainQuery = ToolSupported
	protected := planned
	protected.OpenSession.ReadOnly = ToolSupported
	sqlite := protected
	sqlite.ApplyBatch = ToolSupported
	sqlite.OpenSession.WriteManual = ToolConditional
	mysql := protected
	mysql.AnalyzeQuery = ToolConditional
	mysql.OpenSession = SessionSupport{ToolSupported, ToolSupported, ToolSupported, ToolUnavailable}
	postgres := mysql
	postgres.ApplyBatch = ToolSupported
	oracle := single
	oracle.OpenSession.ReadOnly = ToolConditional
	oracle.OpenSession.WriteManual = ToolConditional
	sqlserver := planned
	sqlserver.OpenSession.WriteManual = ToolConditional
	mariadb := protected
	mariadb.OpenSession.WriteManual = ToolConditional
	tidb := planned
	tidb.OpenSession.WriteManual = ToolConditional
	want := map[string]ToolSupport{
		"postgres": postgres, "mysql": mysql, "oracle": oracle, "neon": none, "supabase": none, "missing": none,
		"mariadb": mariadb, "cockroachdb": mariadb, "yugabyte": mariadb, "tidb": tidb, "sqlite": sqlite, "sqlserver": sqlserver,
	}
	for driver, tools := range want {
		if got := DelegatedTools(driver, all); got != tools {
			t.Errorf("%s: %+v, want %+v", driver, got, tools)
		}
	}
	read, change, schema := none, none, none
	read.RunQuery, read.ExplainQuery, read.OpenSession.ReadOnly = ToolSupported, ToolSupported, ToolSupported
	change.ApplyChange, schema.ApplyChange = ToolSupported, ToolSupported
	both := postgres
	for _, tc := range []struct {
		operations []string
		want       ToolSupport
	}{
		{nil, none},
		{[]string{access.PermConnRead}, none},
		{all[:1], read},
		{all[1:2], change},
		{all[2:], schema},
		{all[1:], change},
		{all[:2], both},
	} {
		if got := DelegatedTools("postgres", tc.operations); got != tc.want {
			t.Errorf("%v: %+v, want %+v", tc.operations, got, tc.want)
		}
	}
}

func TestSessionModeAdmission(t *testing.T) {
	dql, dml, ddl, all := access.PermConnDQL, access.PermConnDML, access.PermConnDDL, access.PermConnExecute
	for _, mode := range []string{"read_only", "write_auto", "write_manual"} {
		for _, tc := range []struct {
			operations  []string
			read, write bool
		}{
			{[]string{dql}, true, false},
			{[]string{dml}, false, false},
			{[]string{ddl}, false, false},
			{[]string{dml, ddl}, false, false},
			{[]string{dql, ddl}, true, false},
			{[]string{dql, dml}, true, true},
			{[]string{all}, true, true},
		} {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				r, p := toolHarness(h, tc.operations...)
				allowed := tc.write
				status := AgentStatus{Access: "read_write", Mode: "auto"}
				switch mode {
				case "read_only":
					allowed, status.Access = tc.read, "read_only"
				case "write_manual":
					status.Mode = "manual"
				}
				out, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "open_session", ConnectionID: testConn, SessionMode: mode})
				if !allowed {
					if !errors.Is(err, ErrForbidden) || errors.Is(err, ErrUnsupportedChange) || r.calls != 0 {
						t.Fatalf("%s with %v: %v, runtime calls %d", mode, tc.operations, err, r.calls)
					}
					return
				}
				if err != nil || out.Access != status.Access || out.Mode != status.Mode {
					t.Fatalf("%s with %v: %+v, %v", mode, tc.operations, out.AgentStatus, err)
				}
				if (r.mode == execution.TxModeManual) != (mode == "write_manual") {
					t.Fatalf("%s: transaction mode %q", mode, r.mode)
				}
				// A second open checks the permissions again after it connects.
				r.onOpen = func(info *execution.SessionInfo) error {
					info.Driver = h.target.engine
					limitGrant(h, access.PermConnRead)
					return nil
				}
				closed := len(r.closed)
				if _, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "open_session", ConnectionID: testConn, SessionMode: mode}); !errors.Is(err, ErrForbidden) || len(r.closed) != closed+1 {
					t.Fatalf("%s kept a session after its access changed: %v", mode, err)
				}
			})
		}
	}
}

func TestOracleManualCommitAdmission(t *testing.T) {
	for _, ops := range [][]string{{access.PermConnDQL}, {access.PermConnDML}, {access.PermConnDQL, access.PermConnDML}} {
		delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
			h.target.engine = "oracle"
			r, p := toolHarness(h, ops...)
			out, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "open_session", ConnectionID: testConn, SessionMode: "write_manual"})
			if len(ops) != 2 {
				if !errors.Is(err, ErrForbidden) || r.calls != 0 {
					t.Fatalf("expected denial before open with operations %v: %v", ops, err)
				}
				return
			}
			if err != nil || out.Mode != "manual" || r.mode != execution.TxModeManual || r.calls != 1 {
				t.Fatalf("could not open Oracle manual commit with both permissions: %+v, %v", out, err)
			}
			closeSession(t, h, p, out.ID)
		})
	}
}

func TestSessionModeForms(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p := toolHarness(h, access.PermConnExecute)
		for _, in := range []AgentRequest{
			{SessionMode: "write_auto", Access: "read_write"},
			{SessionMode: "read_only", Access: "read_only"},
			{SessionMode: "write_manual", Mode: "manual"},
			{SessionMode: "read_write"},
			{SessionMode: "manual"},
			{Access: "read_only", Mode: "manual"},
			{Access: "write_auto"},
			{},
		} {
			in.Operation, in.ConnectionID = "open_session", testConn
			if _, err := h.svc.AgentSession(t.Context(), p, in); !errors.Is(err, ErrUnsupportedChange) || r.calls != 0 {
				t.Errorf("%+v: %v, runtime calls %d", in, err, r.calls)
			}
		}
		// The earlier form keeps its own permission rule.
		limitGrant(h, access.PermConnDML)
		for _, mode := range []string{"", "auto", "manual"} {
			out, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "open_session", ConnectionID: testConn, Access: "read_write", Mode: mode})
			if err != nil {
				t.Fatalf("access form with commit mode %q: %v", mode, err)
			}
			closeSession(t, h, p, out.ID)
		}
	})
}

func TestSessionModeUnsupported(t *testing.T) {
	for _, driver := range []string{"mariadb", "cockroachdb", "yugabyte", "tidb", "sqlite", "sqlserver", "neon", "supabase"} {
		delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
			r, p := toolHarness(h, access.PermConnExecute)
			h.target.engine = driver
			var modes []string
			if slices.Contains([]string{"sqlite", "neon", "supabase"}, driver) {
				modes = append(modes, "write_manual")
			}
			if !slices.Contains([]string{"mariadb", "cockroachdb", "sqlite", "yugabyte"}, driver) {
				modes = append(modes, "read_only")
			}
			if driver == "neon" || driver == "supabase" {
				modes = append(modes, "write_auto")
			}
			for _, mode := range modes {
				if _, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "open_session", ConnectionID: testConn, SessionMode: mode}); !errors.Is(err, ErrUnsupportedChange) || r.calls != 0 {
					t.Errorf("%s %s: %v, runtime calls %d", driver, mode, err, r.calls)
				}
			}
		})
	}
}

// stagedMode opens a write_manual session with one pending insert.
func stagedMode(t *testing.T, h *delegatedHarness) (*sessionRuntime, access.Principal, string) {
	t.Helper()
	r, p := toolHarness(h, access.PermConnDQL, access.PermConnDML)
	out, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "open_session", ConnectionID: testConn, SessionMode: "write_manual"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "execute_in_session", ID: out.ID, SQL: "INSERT INTO edits VALUES (1)"}); err != nil {
		t.Fatal(err)
	}
	return r, p, out.ID
}

func TestOwnedAgentSessionDiscovery(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, id := stagedMode(t, h)
		s := h.svc
		if !s.HasOwnedAgentSession(t.Context(), p) {
			t.Fatal("missing owned session")
		}
		for _, change := range []func(*access.Principal){
			func(p *access.Principal) { p.Subject.ID++ },
			func(p *access.Principal) { p.Credential.GrantID += "-other" },
			func(p *access.Principal) { p.Credential.ClientID += "-other" },
			func(p *access.Principal) { p.Credential = access.CredentialInfo{} },
		} {
			other := p
			change(&other)
			if s.HasOwnedAgentSession(t.Context(), other) {
				t.Fatal("a different account, grant or client saw the owned session")
			}
		}
		if r.executed != 1 || r.rollbacks != 0 || len(r.closed) != 0 {
			t.Fatal("discovery changed the owned session")
		}
		closeSession(t, h, p, id)
		if s.HasOwnedAgentSession(t.Context(), p) {
			t.Fatal("closed session still appears as owned")
		}
	})
}

func TestSessionModeRechecksPendingWork(t *testing.T) {
	for _, op := range []string{"commit", "execute_in_session"} {
		delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
			r, p, id := stagedMode(t, h)
			limitGrant(h, access.PermConnDML)
			_, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: op, ID: id, SQL: "INSERT INTO edits VALUES (2)"})
			if err == nil || r.commits != 0 || r.executed != 1 || len(r.closed) != 1 {
				t.Fatalf("%s after losing conn:dql: %v, commits %d, statements %d, closed %d", op, err, r.commits, r.executed, len(r.closed))
			}
		})
	}
}

func TestSessionModeNarrowerToken(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, id := stagedMode(t, h)
		narrow := p
		narrow.Credential.Operations = []string{access.PermConnDML}
		for _, op := range []string{"commit", "execute_in_session"} {
			if _, err := h.svc.AgentSession(t.Context(), narrow, AgentRequest{Operation: op, ID: id, SQL: "INSERT INTO edits VALUES (2)"}); !errors.Is(err, ErrForbidden) {
				t.Fatalf("%s without conn:dql: %v", op, err)
			}
		}
		if r.commits != 0 || r.executed != 1 || len(r.closed) != 0 {
			t.Fatal("a narrower token changed the session")
		}
		list, err := h.svc.AgentSession(t.Context(), narrow, AgentRequest{Operation: "list_sessions"})
		if err != nil || len(*list.Sessions) != 1 {
			t.Fatalf("owner cannot find the session to clean up: %v", err)
		}
		if _, err := h.svc.AgentSession(t.Context(), narrow, AgentRequest{Operation: "rollback", ID: id}); err != nil || r.rollbacks != 1 {
			t.Fatalf("rollback: %v", err)
		}
		closeSession(t, h, narrow, id)
		if len(r.closed) != 1 {
			t.Fatal("session still open")
		}
	})
}

func TestTransactionControlNeedsManualMode(t *testing.T) {
	for _, tc := range []struct {
		open AgentRequest
		want error
	}{
		{AgentRequest{SessionMode: "read_only"}, ErrUnsupportedChange},
		{AgentRequest{SessionMode: "write_auto"}, ErrUnsupportedChange},
		{AgentRequest{Access: "read_only"}, execution.ErrTransactionLost},
		{AgentRequest{Access: "read_write"}, execution.ErrTransactionLost},
	} {
		delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
			r, p := toolHarness(h, access.PermConnExecute)
			tc.open.Operation, tc.open.ConnectionID = "open_session", testConn
			out, err := h.svc.AgentSession(t.Context(), p, tc.open)
			if err != nil {
				t.Fatal(err)
			}
			for _, op := range []string{"commit", "rollback"} {
				if _, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: op, ID: out.ID}); !errors.Is(err, tc.want) || r.commits+r.rollbacks != 0 {
					t.Errorf("%+v %s: %v", tc.open, op, err)
				}
			}
			closeSession(t, h, p, out.ID)
		})
	}
}

func TestAtomicRowChanges(t *testing.T) {
	const insert = "INSERT INTO edits VALUES (1)"
	for _, tc := range []struct {
		name, driver string
		operations   []string
		statements   []string
		want         error
		failed       int
	}{
		{"one entry", "postgres", []string{access.PermConnDQL, access.PermConnDML}, []string{insert}, nil, 0},
		{"two entries", "postgres", []string{access.PermConnExecute}, []string{insert, insert}, nil, 0},
		{"no read permission", "postgres", []string{access.PermConnDML}, []string{insert}, ErrForbidden, 0},
		{"no change permission", "postgres", []string{access.PermConnDQL}, []string{insert}, ErrForbidden, 0},
		{"schema change", "postgres", []string{access.PermConnExecute}, []string{insert, "CREATE TABLE two (id int)"}, ErrUnsupportedChange, 2},
		{"read", "postgres", []string{access.PermConnExecute}, []string{insert, "SELECT 1"}, ErrUnsupportedChange, 2},
		{"script", "postgres", []string{access.PermConnExecute}, []string{insert + ";" + insert}, ErrUnsupportedChange, 1},
		{"unfiltered", "postgres", []string{access.PermConnExecute}, []string{insert, "DELETE FROM edits"}, ErrUnsafeConfirmation, 2},
		{"one entry without batch support", "mysql", []string{access.PermConnExecute}, []string{insert}, ErrUnsupportedChange, 0},
		{"no agent support", "neon", []string{access.PermConnExecute}, []string{insert}, ErrUnsupportedChange, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				r, p := toolHarness(h, tc.operations...)
				h.target.engine = tc.driver
				var events []audit.Event
				h.svc.deps.Audit = audit.WriterFunc(func(_ context.Context, e audit.Event) error { events = append(events, e); return nil })
				out, err := h.svc.RunDelegatedChange(t.Context(), p, RunDelegatedChangeInput{ConnectionID: testConn, Statements: tc.statements, Atomic: true})
				if tc.want != nil {
					if !errors.Is(err, tc.want) || out.Outcome != "not_started" || out.FailedStatement != tc.failed || r.calls != 0 {
						t.Fatalf("%+v, %v, runtime calls %d", out, err, r.calls)
					}
					return
				}
				if err != nil || out.Outcome != "applied" || r.mode != execution.TxModeManual || r.commits != 1 || r.executed != len(tc.statements) {
					t.Fatalf("%+v, %v: mode %q, commits %d, statements %d", out, err, r.mode, r.commits, r.executed)
				}
				if len(events) != 1 || events[0].Metadata["permission"] != "conn:dql,conn:dml" {
					t.Fatalf("events %+v", events)
				}
			})
		})
	}
}

func TestEstimatedPlanForms(t *testing.T) {
	const read = "SELECT id FROM edits"
	for driver, want := range map[string]string{
		"postgres": "EXPLAIN (FORMAT TEXT) " + read, "yugabyte": "EXPLAIN (FORMAT TEXT) " + read, "cockroachdb": "EXPLAIN " + read,
		"mysql": "EXPLAIN " + read, "mariadb": "EXPLAIN " + read, "tidb": "EXPLAIN " + read,
		"sqlite": "EXPLAIN QUERY PLAN " + read, "sqlserver": read, "oracle": "", "neon": "", "supabase": "",
	} {
		delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
			r, p := toolHarness(h, access.PermConnDQL)
			h.target.engine = driver
			explain := func(sql string) error {
				_, err := h.svc.RunDelegatedRead(t.Context(), p, RunDelegatedReadInput{ConnectionID: testConn, SQL: sql, Estimate: true})
				return err
			}
			if driver == "oracle" || driver == "neon" || driver == "supabase" {
				if err := explain(read); !errors.Is(err, ErrEstimateUnavailable) || r.calls != 0 {
					t.Fatalf("%s: %v, runtime calls %d", driver, err, r.calls)
				}
				return
			}
			for _, sql := range []string{"EXPLAIN " + read, "EXPLAIN ANALYZE " + read, "ANALYZE " + read, read + "; " + read, "DELETE FROM edits", "UPDATE edits SET id=1", "CREATE TABLE two (id int)", "nonsense"} {
				if err := explain(sql); !errors.Is(err, ErrEstimateUnavailable) || r.calls != 0 {
					t.Errorf("%s %q: %v, runtime calls %d", driver, sql, err, r.calls)
				}
			}
			if err := explain(read); err != nil {
				t.Fatalf("%s: %v", driver, err)
			}
			if r.query.SQL != want || r.query.PlainPlan != (driver == "sqlserver") || r.query.Analyze {
				t.Errorf("%s sent %+v, want %q", driver, *r.query, want)
			}
		})
	}
}

func TestEstimatedPlanAccess(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p := toolHarness(h, access.PermConnDML)
		in := RunDelegatedReadInput{ConnectionID: testConn, SQL: "SELECT 1", Estimate: true}
		if _, err := h.svc.RunDelegatedRead(t.Context(), p, in); !errors.Is(err, ErrForbidden) || errors.Is(err, ErrEstimateUnavailable) || r.calls != 0 {
			t.Fatalf("without conn:dql: %v", err)
		}
		limitGrant(h, access.PermConnDQL)
		// The plan form of one engine must not reach a session of another.
		r.onOpen = func(info *execution.SessionInfo) error {
			info.Driver = "mysql"
			return nil
		}
		if _, err := h.svc.RunDelegatedRead(t.Context(), p, in); !errors.Is(err, ErrEstimateUnavailable) || r.query != nil || !slices.Equal(r.closed, []execution.SessionID{"opened"}) {
			t.Fatalf("changed engine: %v", err)
		}
	})
}
