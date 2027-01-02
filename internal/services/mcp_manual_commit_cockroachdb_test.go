package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"
)

func TestMCPManualCommitCockroachDB(t *testing.T) {
	dsn := startCockroachDB(t)
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"cockroachdb", dsn}, "pgx")
	f.useDriver(t, "cockroachdb")
	logNativeVersion(t, f, "cockroachdb")
	_, err := f.admin.ExecContext(t.Context(), "ALTER TABLE edits ADD CONSTRAINT edits_id_unique UNIQUE (id)")
	mustFor(t)(err)
	_, err = f.admin.ExecContext(t.Context(), "INSERT INTO edits VALUES (1)")
	mustFor(t)(err)
	c := sessionClient(t, f, mcpVersions[0])
	id := f.refs["x"].ConnectionID
	support, _ := listedSupport(t, c, id)
	if support.OpenSession.WriteManual != query.ToolConditional || support.OpenSession.ReadOnly != query.ToolSupported ||
		support.OpenSession.WriteAuto != query.ToolSupported || support.ApplyBatch != query.ToolUnavailable {
		t.Fatalf("unexpected discovery: %+v", support)
	}
	refuseLegacyWritableSessions(t, c, id)
	t.Run("authority", func(t *testing.T) { checkCockroachManualAuthority(t, f) })
	t.Run("visibility", func(t *testing.T) { checkCockroachManualVisibility(t, f, c) })
	t.Run("cancellation", func(t *testing.T) { checkCockroachManualCancel(t, f) })
	t.Run("connection_loss", func(t *testing.T) { checkCockroachManualLost(t, f) })
	t.Run("revocation", func(t *testing.T) { checkCockroachManualEnd(t, f, false) })
	t.Run("expiry", func(t *testing.T) { checkCockroachManualEnd(t, f, true) })
	t.Run("serialization_conflict", func(t *testing.T) { checkCockroachManualConflict(t, f) })
	t.Run("other_modes", func(t *testing.T) { checkCockroachOtherModes(t, f, c) })
	t.Run("editor", func(t *testing.T) { checkCockroachEditorTransaction(t, dsn) })
}

func checkCockroachManualVisibility(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "write_manual"}, false)), &opened))
	assertCockroachManualStatus(t, &opened, false, 0)
	f.awaitCockroachDB(t, "", 1)
	pinned := cockroachManualTargetID(t, f)
	for _, end := range []string{"rollback", "commit"} {
		checkCockroachManualPending(t, f, c, opened.ID)
		got := callCockroachManual(t, c, end, opened.ID, "", false)
		assertCockroachManualStatus(t, got.AgentStatus, false, 0)
		want := 1
		if end == "commit" {
			want = 2
		}
		if cockroachManualTargetID(t, f) != pinned || f.count(t, "SELECT count(*) FROM edits") != want || f.count(t, "SELECT count(*) FROM edits WHERE id=91503") != 0 {
			t.Fatalf("unexpected visibility or connection affinity after %s", end)
		}
	}
	checkCockroachManualLimit(t, f, c, opened.ID)
	assertCockroachManualStatus(t, callCockroachManual(t, c, "execute_in_session", opened.ID, "DELETE FROM edits WHERE id=91501", false).AgentStatus, true, 2)
	closed := callCockroachManual(t, c, "close_session", opened.ID, "", false)
	f.awaitCockroachDB(t, "", 0)
	if closed.Outcome != "rolled_back" || f.count(t, "SELECT count(*) FROM edits WHERE id=91501") != 1 {
		t.Fatalf("close did not roll back: %+v", closed.AgentStatus)
	}
}

func checkCockroachManualPending(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	t.Helper()
	assertCockroachManualStatus(t, callCockroachManual(t, c, "execute_in_session", id, "INSERT INTO edits VALUES (91501)", false).AgentStatus, true, 1)
	read := callCockroachManual(t, c, "execute_in_session", id, "SELECT id FROM edits WHERE id=91501", false)
	assertCockroachManualStatus(t, read.AgentStatus, true, 2)
	if read.Result.RowsReturned != 1 || read.Result.Rows[0][0].Integer != 91501 {
		t.Fatal("the pending row was not visible on the pinned connection")
	}
	checkNativeUncommitted(t, f, true)
	for _, sql := range []string{"CREATE TABLE refused (id INT)", "ALTER TABLE edits ADD COLUMN extra INT", "TRUNCATE edits", "SELECT id INTO copied FROM edits", "COMMIT", "ROLLBACK", "SAVEPOINT one", "SELECT 1; SELECT 2", "SET autocommit_before_ddl = on"} {
		refuseCall(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": sql}, "unsupported")
	}
	refuseCall(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": "UPDATE edits SET id=2"}, "confirmation_required")
	failure := callRead(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": "INSERT INTO edits VALUES (91503), (91501)"}, true)
	if !strings.Contains(failure, `"code":"statement_error"`) {
		t.Fatalf("expected a target statement error: %s", failure)
	}
	var failed query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(failure), &failed))
	assertCockroachManualStatus(t, &failed, true, 2)
	list := callRead(t, c, "list_sessions", map[string]any{}, false)
	if !strings.Contains(list, `"pending_statements":2`) || strings.Contains(list, "91501") || strings.Contains(list, "INSERT") {
		t.Fatalf("pending status lost its count or disclosed SQL: %s", list)
	}
}

func callCockroachManual(t *testing.T, c *sdk.ClientSession, operation, id, sql string, wantError bool) query.AgentResult {
	t.Helper()
	args := map[string]any{"session_id": id}
	if sql != "" {
		args["sql"] = sql
	}
	var out query.AgentResult
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, operation, args, wantError)), &out))
	return out
}

func assertCockroachManualStatus(t *testing.T, status *query.AgentStatus, open bool, pending int) {
	t.Helper()
	if status == nil || status.Mode != "manual" || status.Open != open || status.Pending != pending {
		t.Fatalf("want manual status, open=%v pending=%d: %+v", open, pending, status)
	}
}

func cockroachManualTargetID(t *testing.T, f *targetFixture) string {
	t.Helper()
	var id string
	mustFor(t)(f.admin.QueryRowContext(t.Context(), "SELECT session_id FROM [SHOW CLUSTER SESSIONS] WHERE session_id <> current_setting('session_id')").Scan(&id))
	return id
}

func checkCockroachManualLimit(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	t.Helper()
	f.table.exec("UPDATE access_grants SET max_rows=1")
	defer f.table.exec("UPDATE access_grants SET max_rows=10")
	out := callCockroachManual(t, c, "execute_in_session", id, "SELECT id FROM edits ORDER BY id", false)
	assertCockroachManualStatus(t, out.AgentStatus, true, 1)
	if out.Result.RowsReturned != 1 || out.Result.TruncationReason != "max_result_rows" {
		t.Fatalf("manual reads did not respect the row limit: %+v", out.Result)
	}
}

func checkCockroachManualAuthority(t *testing.T, f *targetFixture) {
	t.Helper()
	in := query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID}
	for _, permission := range []string{access.PermConnDQL, access.PermConnDML} {
		p := f.delegate(t, access.CredentialOAuthToken, permission)
		if _, err := f.svc.Query.AgentSession(t.Context(), p, in); !errors.Is(err, access.ErrForbidden) {
			t.Fatalf("%s alone admitted a writable session: %v", permission, err)
		}
	}
	setNativePolicy(t, f, settings.MCPChanges{ReadOnly: new(true)})
	defer setNativePolicy(t, f, settings.MCPChanges{ReadOnly: new(false)})
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	if _, err := f.svc.Query.AgentSession(t.Context(), p, in); !errors.Is(err, access.ErrForbidden) {
		t.Fatalf("read-only ceiling admitted a writable session: %v", err)
	}
	f.awaitCockroachDB(t, "", 0)
}

func stageCockroachManual(t *testing.T, f *targetFixture, p access.Principal) string {
	t.Helper()
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID})
	mustFor(t)(err)
	staged, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: out.ID, SQL: "INSERT INTO edits VALUES (91502)"})
	mustFor(t)(err)
	assertCockroachManualStatus(t, staged.AgentStatus, true, 1)
	return out.ID
}

func checkCockroachManualEnd(t *testing.T, f *targetFixture, expiry bool) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	grant := p.Credential.GrantID
	if expiry {
		original := f.table.get(grant).ExpiresAt
		defer f.grants.change(grant, func(g *access.Grant) { g.ExpiresAt = original })
		f.grants.change(grant, func(g *access.Grant) { g.ExpiresAt = time.Now().Add(3 * time.Second) })
	}
	id := stageCockroachManual(t, f, p)
	if !expiry {
		n, err := f.runtime.RevokeGrant(t.Context(), grant)
		mustFor(t)(err)
		if n != 1 {
			t.Fatalf("revoked %d database sessions, want 1", n)
		}
	}
	assertCockroachManualGone(t, f, p, id)
}

func checkCockroachManualLost(t *testing.T, f *targetFixture) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := stageCockroachManual(t, f, p)
	_, err := f.admin.ExecContext(t.Context(), "CANCEL SESSION $1", cockroachManualTargetID(t, f))
	mustFor(t)(err)
	f.awaitCockroachDB(t, "", 0)
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "commit", ID: id})
	if !errors.Is(err, query.ErrAgentUnknown) || out.Outcome != "unknown" {
		t.Fatalf("lost target connection: %+v, %v", out, err)
	}
	assertCockroachManualStatus(t, out.AgentStatus, false, 0)
	assertCockroachManualGone(t, f, p, id)
}

func checkCockroachManualCancel(t *testing.T, f *targetFixture) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := stageCockroachManual(t, f, p)
	gate, err := f.admin.BeginTx(t.Context(), nil)
	mustFor(t)(err)
	defer func() { _ = gate.Rollback() }()
	_, err = gate.ExecContext(t.Context(), "UPDATE edits SET id=91504 WHERE id=91501")
	mustFor(t)(err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type reply struct {
		out query.AgentResult
		err error
	}
	done := make(chan reply, 1)
	const statement = "UPDATE edits SET id=91505 WHERE id=91501"
	go func() {
		out, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: statement})
		done <- reply{out, err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for f.count(t, "SELECT count(*) FROM [SHOW CLUSTER QUERIES] WHERE lower(query) LIKE 'update edits set id%'") == 0 {
		select {
		case got := <-done:
			t.Fatalf("the blocked statement already returned: %+v, %v", got.out, got.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the statement did not wait on the fixture's write intent")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case got := <-done:
		if got.err == nil {
			t.Fatal("cancelled statement succeeded")
		}
		switch got.out.Outcome {
		case "unknown", "rolled_back":
			assertCockroachManualStatus(t, got.out.AgentStatus, false, 0)
		default:
			assertCockroachManualStatus(t, got.out.AgentStatus, true, 1)
			_, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "close_session", ID: id})
			mustFor(t)(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled statement did not return")
	}
	mustFor(t)(gate.Rollback())
	assertCockroachManualGone(t, f, p, id)
	if f.count(t, "SELECT count(*) FROM edits WHERE id=91501") != 1 || f.count(t, "SELECT count(*) FROM edits WHERE id=91505") != 0 {
		t.Fatal("cancelled statement left a visible change")
	}
}

func checkCockroachManualConflict(t *testing.T, f *targetFixture) {
	t.Helper()
	_, err := f.admin.ExecContext(t.Context(), "CREATE TABLE manual_conflict (id INT PRIMARY KEY, n INT)")
	mustFor(t)(err)
	_, err = f.admin.ExecContext(t.Context(), "INSERT INTO manual_conflict VALUES (1, 0)")
	mustFor(t)(err)
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := stageCockroachManual(t, f, p)
	read := query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "SELECT n FROM manual_conflict WHERE id=1"}
	_, err = f.svc.Query.AgentSession(t.Context(), p, read)
	mustFor(t)(err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err = f.admin.ExecContext(ctx, "UPDATE manual_conflict SET n=1 WHERE id=1")
	mustFor(t)(err)
	read.SQL = "UPDATE manual_conflict SET n=2 WHERE id=1"
	out, err := f.svc.Query.AgentSession(ctx, p, read)
	if err == nil || ctx.Err() != nil {
		t.Fatalf("serializable write conflict was not reported promptly: %+v, %v", out, err)
	}
	if out.Open {
		assertCockroachManualStatus(t, out.AgentStatus, true, 2)
		_, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "close_session", ID: id})
		mustFor(t)(err)
	} else {
		assertCockroachManualStatus(t, out.AgentStatus, false, 0)
	}
	assertCockroachManualGone(t, f, p, id)
	if f.count(t, "SELECT n FROM manual_conflict WHERE id=1") != 1 {
		t.Fatal("conflicting update changed the fixture row")
	}
}

func assertCockroachManualGone(t *testing.T, f *targetFixture, p access.Principal, id string) {
	t.Helper()
	f.awaitCockroachDB(t, "", 0)
	if f.svc.Query.HasOwnedAgentSession(t.Context(), p) || f.count(t, "SELECT count(*) FROM edits WHERE id=91502") != 0 {
		t.Fatalf("ended database session %s retained state or exposed a pending row", id)
	}
}

func checkCockroachOtherModes(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	checkNamedReadOnlySession(t, c, id)
	checkAutoCommitSession(t, f, c, "SELECT current_setting('session_id')", false)
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": id, "mode": "native"}, false)), &opened))
	const sql = "SELECT 83 AS native_cockroach"
	out := readNativeResult(t, c, map[string]any{"session_id": opened.ID, "sql": sql, "confirm_execute": true}, sql)
	if out.Result.RowsReturned != 1 || out.Result.Rows[0][0].Integer != 83 {
		t.Fatalf("native query result: %+v", out.Result)
	}
	callRead(t, c, "close_session", map[string]any{"session_id": opened.ID}, false)
	f.awaitCockroachDB(t, "", 0)
}

func checkCockroachEditorTransaction(t *testing.T, dsn string) {
	t.Helper()
	d, err := engine.New("cockroachdb")
	mustFor(t)(err)
	mustFor(t)(d.Connect(t.Context(), engine.ConnectionConfig{DSN: dsn}))
	defer func() { _ = d.Close() }()
	editor := d.(transaction.SavepointController)
	mustFor(t)(editor.BeginTx(t.Context()))
	defer func() { _ = editor.Rollback(t.Context()) }()
	rs, err := d.Query(t.Context(), "SHOW autocommit_before_ddl")
	mustFor(t)(err)
	if len(rs.Rows) != 1 || rs.Rows[0][0].Text != "off" {
		t.Fatalf("editor transaction did not turn off DDL auto-commit: %+v", rs.Rows)
	}
	mustFor(t)(editor.Savepoint(t.Context(), transaction.NewSavepointName(1)))
	mustFor(t)(editor.RollbackToSavepoint(t.Context(), transaction.NewSavepointName(1)))
	mustFor(t)(editor.Rollback(t.Context()))
}
