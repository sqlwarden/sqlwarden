package services

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"
)

func TestMCPNativePostgres(t *testing.T) {
	// Native single-statement enforcement must not rely on the configured
	// default statement protocol.
	dsn := startTarget(t) + "&default_query_exec_mode=simple_protocol"
	f := newTargetFixture(t, newTestDeps(t), dsn)
	f.useDriver(t, "postgres")
	logNativeVersion(t, f, "postgres")
	server, raw := toolServer(t, f.delegationFixture)
	c := connectMCP(t, server, raw, mcpVersions[0])
	id := f.refs["x"].ConnectionID
	args := map[string]any{"connection_id": id, "sql": "INSERT INTO edits VALUES (1) RETURNING id", "confirm_execute": true}
	if slices.Contains(toolNames(t, c), "execute_native") {
		t.Fatal("native tool listed without opt-in")
	}
	callRead(t, c, "execute_native", args, true)
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	if !slices.Contains(toolNames(t, c), "execute_native") {
		t.Fatal("native tool missing with opt-in")
	}
	body := callRead(t, c, "execute_native", args, false)
	if !strings.Contains(body, `"rows_returned":1`) || f.count(t, "SELECT count(*) FROM edits") != 1 {
		t.Fatalf("one-shot write and RETURNING: %s", body)
	}
	for _, version := range mcpVersions {
		t.Run(version+" native plan", func(t *testing.T) {
			client := connectMCP(t, server, raw, version)
			plan := callRead(t, client, "execute_native", map[string]any{
				"connection_id": id, "sql": "EXPLAIN ANALYZE SELECT id FROM edits", "confirm_execute": true,
			}, false)
			if !strings.Contains(plan, "QUERY PLAN") || !strings.Contains(plan, "actual time=") || !strings.Contains(plan, "Execution Time:") {
				t.Fatalf("missing native plan output: %s", plan)
			}
		})
	}
	checkNativeMissingColumn(t, f, c)
	const original = " \n/* original /* nested */ comment */ SeLeCt current_query(); -- unchanged\n"
	text := readNativeResult(t, c, nativeOneShot(f, original), original).Result
	if text.RowsReturned != 1 || text.Rows[0][0].Text != original {
		t.Fatalf("target did not receive original SQL: %+v", text)
	}
	assertNativeSyntaxError(t, c, nativeOneShot(f, "SELECT id FROM"), "syntax error")
	assertNativeSyntaxError(t, c, nativeOneShot(f, "SELECT 1; SELECT 2"), "multiple")
	f.awaitSessions(t, 0)
	checkNativeSession(t, f, c, id)
	checkNativeAdmission(t, f, id)
	checkNativeByteLimit(t, f, id)
	checkNativeDisable(t, f)
	checkNativeDiagnosticCleanup(t, f, id)
	checkNativePostOpen(t, f)
}

func checkNativeMissingColumn(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	assertNativeMissingColumn(t, c, nativeOneShot(f, "SELECT fixture_column_missing FROM edits"))
}

func assertNativeMissingColumn(t *testing.T, c *sdk.ClientSession, args map[string]any) {
	t.Helper()
	body := callRead(t, c, "execute_native", args, true)
	var problem struct{ Code, Message string }
	mustFor(t)(json.Unmarshal([]byte(body), &problem))
	if problem.Code != "statement_error" || !strings.Contains(strings.ToLower(problem.Message), "fixture_column_missing") {
		t.Fatalf("missing actionable target diagnostic: %s", body)
	}
}

func assertNativeSyntaxError(t *testing.T, c *sdk.ClientSession, args map[string]any, wantMessage string) {
	t.Helper()
	body := callRead(t, c, "execute_native", args, true)
	var problem struct{ Code, Message string }
	mustFor(t)(json.Unmarshal([]byte(body), &problem))
	if problem.Code != "statement_error" || !strings.Contains(strings.ToLower(problem.Message), wantMessage) {
		t.Fatalf("missing target parse refusal: %s", body)
	}
}

func setNativePolicy(t *testing.T, f *targetFixture, in settings.MCPChanges) settings.MCPUpdate {
	t.Helper()
	out, err := f.svc.Settings.UpdateMCPPolicy(t.Context(), accountPrincipal(f.ownerA), f.orgA, in)
	mustFor(t)(err)
	return out
}

func checkNativeSession(t *testing.T, f *targetFixture, c *sdk.ClientSession, id int64) {
	t.Helper()
	var opened query.AgentStatus
	open := map[string]any{"connection_id": id, "mode": "native"}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", open, false)), &opened))
	if opened.Mode != "native" || opened.ID == "" {
		t.Fatalf("opened: %+v", opened)
	}
	session := map[string]any{"session_id": opened.ID}
	exec := func(sql string) string {
		return callRead(t, c, "execute_native", map[string]any{"session_id": opened.ID, "sql": sql, "confirm_execute": true}, false)
	}
	callRead(t, c, "commit", session, true)
	callRead(t, c, "rollback", session, true)
	callRead(t, c, "execute_in_session", map[string]any{"session_id": opened.ID, "sql": "SELECT 1"}, true)
	assertNativeSyntaxError(t, c, map[string]any{"session_id": opened.ID, "sql": "SELECT 1; SELECT 2", "confirm_execute": true}, "multiple")
	assertNativeMissingColumn(t, c, map[string]any{"session_id": opened.ID, "sql": "SELECT fixture_column_missing FROM edits", "confirm_execute": true})
	if !strings.Contains(exec("SELECT n FROM generate_series(1, 30) AS n"), `"rows_returned":10`) {
		t.Fatal("row budget did not apply")
	}
	exec("CREATE TEMP TABLE local_edits (id int)")
	exec("UPDATE edits SET id = 11 WHERE id = 1")
	if f.count(t, "SELECT count(*) FROM edits WHERE id = 11") != 1 {
		t.Fatal("standalone native session statement did not auto-commit")
	}
	exec("BEGIN")
	exec("INSERT INTO edits VALUES (2)")
	exec("INSERT INTO local_edits VALUES (2)")
	if f.count(t, "SELECT count(*) FROM edits") != 1 {
		t.Fatal("pending write visible to observer")
	}
	exec("COMMIT")
	if f.count(t, "SELECT count(*) FROM edits") != 2 || !strings.Contains(exec("SELECT id FROM local_edits"), `"integer":2`) {
		t.Fatal("native commit or physical affinity failed")
	}
	exec("BEGIN")
	exec("INSERT INTO edits VALUES (3)")
	exec("ROLLBACK")
	exec("BEGIN")
	exec("INSERT INTO edits VALUES (4)")
	body := callRead(t, c, "close_session", session, false)
	if strings.Contains(body, "rolled_back") || strings.Contains(body, `"pending_statements"`) {
		t.Fatalf("close claimed managed transaction state: %s", body)
	}
	if f.count(t, "SELECT count(*) FROM edits") != 2 {
		t.Fatal("a pending write survived rollback or close")
	}
	f.awaitSessions(t, 0)
}

func checkNativeAdmission(t *testing.T, f *targetFixture, id int64) {
	t.Helper()
	const kind = access.CredentialOAuthToken
	p := f.delegate(t, kind, access.PermConnExecute)
	args := query.NativeInput{ConnectionID: id, SQL: "SELECT 1", ConfirmExecute: true}
	refuse := func(p access.Principal, in query.NativeInput) {
		t.Helper()
		if _, err := f.svc.Query.ExecuteNative(t.Context(), p, in); !errors.Is(err, access.ErrForbidden) {
			t.Fatalf("expected exact permission refusal, got %v", err)
		}
	}
	narrow := []string{access.PermConnDQL, access.PermConnDML, access.PermConnDDL}
	refuse(f.delegate(t, kind, narrow...), args)
	f.bind(t, "v", access.PermConnDML)
	f.bind(t, "v", access.PermConnDDL)
	in := args
	in.ConnectionID = f.refs["v"].ConnectionID
	refuse(p, in)
	f.grants.change(string(kind), func(g *access.Grant) { g.Operations = narrow })
	refuse(p, args)
	f.grants.change(string(kind), func(g *access.Grant) { g.Operations = []string{access.PermConnExecute} })
	setNativePolicy(t, f, settings.MCPChanges{ReadOnly: new(true)})
	refuse(p, args)
	setNativePolicy(t, f, settings.MCPChanges{ReadOnly: new(false)})
	f.awaitSessions(t, 0)
}

func checkNativeByteLimit(t *testing.T, f *targetFixture, id int64) {
	t.Helper()
	const kind = access.CredentialOAuthToken
	f.grants.change(string(kind), func(grant *access.Grant) { grant.MaxBytes = 512 })
	defer f.grants.change(string(kind), func(grant *access.Grant) { grant.MaxBytes = 0 })
	p := f.delegate(t, kind, access.PermConnExecute)
	out, err := f.svc.Query.ExecuteNative(t.Context(), p, query.NativeInput{
		ConnectionID: id, SQL: "INSERT INTO edits VALUES (6) RETURNING repeat('a', 4096)", ConfirmExecute: true,
	})
	if !errors.Is(err, query.ErrRowTooLarge) || out.Result != nil || out.Outcome != "completed" {
		t.Fatalf("oversize result disclosed or described as unstarted: %+v, %v", out, err)
	}
	if f.count(t, "SELECT count(*) FROM edits WHERE id=6") != 1 {
		t.Fatal("target did not commit before the result-size refusal")
	}
	f.awaitSessions(t, 0)
}

func checkNativeDisable(t *testing.T, f *targetFixture) {
	t.Helper()
	ctx, must := t.Context(), mustFor(t)
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := f.refs["x"].ConnectionID
	open := func(mode string) string {
		t.Helper()
		out, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "open_session", ConnectionID: id, SessionMode: mode})
		must(err)
		return out.ID
	}
	managed, native := open("read_only"), open("native")
	const sql = "SELECT pg_sleep(30) AS native_disable_test"
	done := startNativeCall(ctx, f, p, native, sql)
	f.awaitRunning(t, sql, 1)
	st := setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(false)})
	if st.Policy.NativeExecution || st.Revocation.Revoked != 1 {
		t.Fatal(st)
	}
	awaitNativeUnknown(t, done)
	f.awaitRunning(t, sql, 0)
	f.awaitSessions(t, 1)
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	assertNativeGone(t, f, p, native)
	_, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: managed, SQL: "SELECT 1"})
	must(err)
	_, err = f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "close_session", ID: managed})
	must(err)
	f.awaitSessions(t, 0)
	checkNativeCancellation(t, f, p, open("native"))
	native = open("native")
	out, err := f.svc.Query.RevokeSession(ctx, accountPrincipal(f.ownerA), query.RevokeSessionInput{
		OrgID: f.orgA, WorkspaceID: f.refs["x"].WorkspaceID, SessionID: native,
	})
	must(err)
	if out == nil || string(out.ID) != native {
		t.Fatal("native session is missing from workspace revocation")
	}
	f.awaitSessions(t, 0)
	assertNativeGone(t, f, p, native)
}

func startNativeCall(ctx context.Context, f *targetFixture, p access.Principal, id, sql string) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.Query.ExecuteNative(ctx, p, query.NativeInput{SessionID: id, SQL: sql, ConfirmExecute: true})
		done <- err
	}()
	return done
}

func awaitNativeUnknown(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if !errors.Is(err, query.ErrAgentUnknown) {
			t.Fatalf("interrupted outcome: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("native execution still blocks after interruption")
	}
}

func assertNativeGone(t *testing.T, f *targetFixture, p access.Principal, id string) {
	t.Helper()
	if _, err := f.svc.Query.ExecuteNative(t.Context(), p, query.NativeInput{SessionID: id, SQL: "SELECT 1", ConfirmExecute: true}); !errors.Is(err, access.ErrNotFound) {
		t.Fatalf("native session remained reusable: %v", err)
	}
}

func checkNativeCancellation(t *testing.T, f *targetFixture, p access.Principal, id string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const sql = "SELECT pg_sleep(30) AS native_cancellation_test"
	done := startNativeCall(ctx, f, p, id, sql)
	f.awaitRunning(t, sql, 1)
	cancel()
	awaitNativeUnknown(t, done)
	f.awaitSessions(t, 0)
	assertNativeGone(t, f, p, id)
}

type nativeCloseFailure struct{ *execution.LocalRuntime }

func (r nativeCloseFailure) CloseNative(ctx context.Context, scope execution.Scope, id execution.SessionID) error {
	if err := r.LocalRuntime.CloseNative(ctx, scope, id); err != nil {
		return err
	}
	return errors.New("fixture native close failure")
}

func checkNativeDiagnosticCleanup(t *testing.T, f *targetFixture, id int64) {
	t.Helper()
	d := f.deps
	d.Runtime = nativeCloseFailure{f.runtime}
	q := mcpGraph(t, d).newQuery()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	out, err := q.ExecuteNative(t.Context(), p, query.NativeInput{
		ConnectionID: id, SQL: "SELECT fixture_column_missing FROM edits", ConfirmExecute: true,
	})
	_, hasDiagnostic := query.AgentStatementDiagnostic(err)
	if !errors.Is(err, query.ErrAgentUnknown) || out.Outcome != "unknown" || hasDiagnostic {
		t.Fatalf("cleanup failure did not suppress the target diagnostic: %v, %v", out.Outcome, err)
	}
}

type nativeOpeningGate struct {
	*execution.LocalRuntime
	check func()
	opens atomic.Int32
}

func (g *nativeOpeningGate) Open(ctx context.Context, in execution.OpenRequest) (execution.SessionInfo, error) {
	out, err := g.LocalRuntime.Open(ctx, in)
	if err == nil && in.AgentNative {
		g.opens.Add(1)
		g.check()
	}
	return out, err
}

func checkNativePostOpen(t *testing.T, f *targetFixture) {
	t.Helper()
	d := f.deps
	r := &nativeOpeningGate{LocalRuntime: f.runtime, check: func() {
		// Change committed policy after the pin exists, before the service
		// receives it. No cleanup path runs unless the second check refuses it.
		f.table.exec("UPDATE organization_runtime_settings SET mcp_native_execution = FALSE WHERE org_id = ?", f.orgA)
	}}
	d.Runtime = r
	q := mcpGraph(t, d).newQuery()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	args := query.NativeInput{ConnectionID: f.refs["x"].ConnectionID, SQL: "INSERT INTO edits VALUES (5)", ConfirmExecute: true}
	if _, err := q.ExecuteNative(t.Context(), p, args); !errors.Is(err, access.ErrForbidden) || r.opens.Load() != 1 {
		t.Fatalf("native one-shot was not rechecked after open: %v", err)
	}
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	if _, err := q.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", ConnectionID: args.ConnectionID, SessionMode: "native"}); !errors.Is(err, access.ErrForbidden) || r.opens.Load() != 2 {
		t.Fatalf("native session was not rechecked after open: %v", err)
	}
	f.awaitSessions(t, 0)
	if f.count(t, "SELECT count(*) FROM edits WHERE id = 5") != 0 {
		t.Fatal("SQL ran after opt-out")
	}
}

func TestMCPNativeRejectsInvalidInput(t *testing.T) {
	f := newSQLiteFixture(t, newTestDeps(t))
	c := sessionClient(t, f, mcpVersions[0])
	if slices.Contains(toolNames(t, c), "execute_native") {
		t.Fatal("native tool listed for SQLite")
	}
	id := f.refs["x"].ConnectionID
	for _, args := range []map[string]any{
		{"sql": "SELECT 1", "confirm_execute": true},
		{"connection_id": id, "session_id": "both", "sql": "SELECT 1", "confirm_execute": true},
		{"connection_id": id, "sql": "SELECT 1", "confirm_execute": false},
	} {
		callRead(t, c, "execute_native", args, true)
	}
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	support, _ := listedSupport(t, c, id)
	if support.ExecuteNative != query.ToolUnavailable || support.OpenSession.Native != query.ToolUnavailable {
		t.Fatalf("native support for SQLite: %+v", support)
	}
	refuseCall(t, c, "execute_native", map[string]any{"connection_id": id, "sql": "SELECT 1", "confirm_execute": true}, "native_unavailable")
}
