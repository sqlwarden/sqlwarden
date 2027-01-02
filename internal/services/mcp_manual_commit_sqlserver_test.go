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
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"
)

func checkSQLServerManagedManual(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	support, _ := listedSupport(t, c, id)
	if support.OpenSession.WriteManual != query.ToolConditional || support.OpenSession.ReadOnly != query.ToolUnavailable || support.ApplyBatch != query.ToolUnavailable || support.OpenSession.WriteAuto != query.ToolSupported {
		t.Fatalf("unexpected SQL Server session support: %+v", support.OpenSession)
	}
	refuseCall(t, c, "open_session", map[string]any{"connection_id": id, "access": "read_write", "commit_mode": "manual"}, "unsupported")
	refuseCall(t, c, "open_session", map[string]any{"connection_id": id, "mode": "read_only"}, "unsupported")
	t.Run("permissions", func(t *testing.T) { checkSQLServerManualAuthority(t, f) })
	t.Run("visibility and affinity", func(t *testing.T) { checkSQLServerManualVisibility(t, f, c) })
	t.Run("revocation", func(t *testing.T) { checkSQLServerManualRevoke(t, f) })
	t.Run("expiry", func(t *testing.T) { checkSQLServerManualExpiry(t, f) })
	t.Run("target rollback", func(t *testing.T) { checkSQLServerManualTargetRollback(t, f) })
	t.Run("cancellation", func(t *testing.T) { checkSQLServerManualCancel(t, f) })
}

func checkSQLServerManualAuthority(t *testing.T, f *targetFixture) {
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
		t.Fatalf("read-only cap admitted a writable session: %v", err)
	}
}

func checkSQLServerManualVisibility(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	var opened query.AgentStatus
	body := callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "write_manual"}, false)
	mustFor(t)(json.Unmarshal([]byte(body), &opened))
	if opened.ID == "" || opened.Open || opened.Pending != 0 || opened.Mode != "manual" {
		t.Fatalf("unexpected initial status: %s", body)
	}
	spid := sqlServerManualSPID(t, f)
	session := map[string]any{"session_id": opened.ID}
	exec := func(sql string) map[string]any { return map[string]any{"session_id": opened.ID, "sql": sql} }
	const observer = "SELECT COUNT(*) FROM edits WITH (READPAST) WHERE id=91501"
	for _, end := range []string{"rollback", "commit"} {
		assertSQLServerManualStatus(t, callRead(t, c, "execute_in_session", exec("INSERT INTO edits (id) VALUES (91501)"), false), 1)
		read := callRead(t, c, "execute_in_session", exec("SELECT id FROM edits WHERE id=91501"), false)
		assertSQLServerManualStatus(t, read, 2)
		if !strings.Contains(read, "91501") || f.count(t, observer) != 0 {
			t.Fatal("pending edit was not private to the managed transaction")
		}
		checkSQLServerManualRefusals(t, c, opened.ID)
		failure := callRead(t, c, "execute_in_session", exec("INSERT INTO missing_edits VALUES (3)"), true)
		assertSQLServerManualStatus(t, failure, 2)
		assertSQLServerManualStatus(t, callRead(t, c, end, session, false), 0)
		want := 0
		if end == "commit" {
			want = 1
		}
		if f.count(t, observer) != want || sqlServerManualSPID(t, f) != spid {
			t.Fatalf("unexpected visibility or physical affinity after %s", end)
		}
	}
	checkSQLServerManualLimit(t, f, c, opened.ID)
	assertSQLServerManualStatus(t, callRead(t, c, "execute_in_session", exec("DELETE FROM edits WHERE id=91501"), false), 2)
	closed := callRead(t, c, "close_session", session, false)
	if !strings.Contains(closed, `"outcome":"rolled_back"`) || f.count(t, observer) != 1 {
		t.Fatalf("close did not roll back: %s", closed)
	}
	awaitSQLServerNativeSession(t, f, int64(spid))
}

func checkSQLServerManualLimit(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	t.Helper()
	_, err := f.admin.ExecContext(t.Context(), "INSERT INTO edits VALUES (91507)")
	mustFor(t)(err)
	f.table.exec("UPDATE access_grants SET max_rows=1")
	defer f.table.exec("UPDATE access_grants SET max_rows=10")
	out := callRead(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": "SELECT id FROM edits ORDER BY id"}, false)
	assertSQLServerManualStatus(t, out, 1)
	if !strings.Contains(out, `"rows_returned":1`) || !strings.Contains(out, "max_result_rows") {
		t.Fatalf("manual read did not respect the grant's row limit: %s", out)
	}
}

func checkSQLServerManualRefusals(t *testing.T, c *sdk.ClientSession, id string) {
	t.Helper()
	for _, sql := range []string{"CREATE TABLE refused (id int)", "COMMIT", "BEGIN TRANSACTION", "SELECT 1; SELECT 2", "SELECT 1\nGO", "SET IMPLICIT_TRANSACTIONS ON", "SELECT id INTO refused FROM edits", "TRUNCATE TABLE edits"} {
		refuseCall(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": sql}, "unsupported")
	}
	refuseCall(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": "UPDATE edits SET id=2"}, "confirmation_required")
	list := callRead(t, c, "list_sessions", map[string]any{}, false)
	if !strings.Contains(list, `"pending_statements":2`) || strings.Contains(list, "91501") {
		t.Fatalf("pending status lost its count or disclosed SQL: %s", list)
	}
}

func assertSQLServerManualStatus(t *testing.T, body string, pending int) {
	t.Helper()
	var status query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(body), &status))
	if status.Mode != "manual" || status.Open != (pending > 0) || status.Pending != pending {
		t.Fatalf("want manual status with %d pending statements: %s", pending, body)
	}
}

func sqlServerManualSPID(t *testing.T, f *targetFixture) int {
	t.Helper()
	const other = "FROM sys.dm_exec_sessions WHERE is_user_process = 1 AND session_id <> @@SPID"
	if f.count(t, "SELECT COUNT(*) "+other) != 1 {
		t.Fatal("expected one managed physical connection besides the observer")
	}
	return f.count(t, "SELECT MIN(session_id) "+other)
}

func openSQLServerManual(t *testing.T, f *targetFixture) (access.Principal, string) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID})
	mustFor(t)(err)
	return p, out.ID
}

func checkSQLServerManualRevoke(t *testing.T, f *targetFixture) {
	t.Helper()
	p, id := openSQLServerManual(t, f)
	spid := sqlServerManualSPID(t, f)
	_, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (91502)"})
	mustFor(t)(err)
	count, err := f.runtime.RevokeGrant(t.Context(), p.Credential.GrantID)
	mustFor(t)(err)
	if count != 1 || f.svc.Query.HasOwnedAgentSession(t.Context(), p) || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91502") != 0 {
		t.Fatal("revocation did not close and roll back the session")
	}
	awaitSQLServerNativeSession(t, f, int64(spid))
}

func checkSQLServerManualExpiry(t *testing.T, f *targetFixture) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	grant := p.Credential.GrantID
	expires := f.table.get(grant).ExpiresAt
	defer f.grants.change(grant, func(g *access.Grant) { g.ExpiresAt = expires })
	f.grants.change(grant, func(g *access.Grant) { g.ExpiresAt = time.Now().Add(3 * time.Second) })
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID})
	mustFor(t)(err)
	spid := sqlServerManualSPID(t, f)
	_, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: out.ID, SQL: "INSERT INTO edits VALUES (91508)"})
	mustFor(t)(err)
	awaitSQLServerNativeSession(t, f, int64(spid))
	if f.svc.Query.HasOwnedAgentSession(t.Context(), p) || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91508") != 0 {
		t.Fatal("expiry did not close and roll back the managed session")
	}
}

func checkSQLServerManualTargetRollback(t *testing.T, f *targetFixture) {
	t.Helper()
	_, err := f.admin.ExecContext(t.Context(), "CREATE TABLE reject_fixture (id int)")
	mustFor(t)(err)
	_, err = f.admin.ExecContext(t.Context(), "CREATE TRIGGER reject_insert ON reject_fixture AFTER INSERT AS ROLLBACK TRANSACTION")
	mustFor(t)(err)
	p, id := openSQLServerManual(t, f)
	spid := sqlServerManualSPID(t, f)
	_, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (91509)"})
	mustFor(t)(err)
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO reject_fixture VALUES (1)"})
	if err == nil || out.Outcome != "rolled_back" || out.Open || out.Pending != 0 {
		t.Fatalf("did not confirm target rollback: %+v, %v", out, err)
	}
	awaitSQLServerNativeSession(t, f, int64(spid))
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91509") != 0 {
		t.Fatal("the target rollback did not undo the earlier write")
	}
}

func checkSQLServerManualCancel(t *testing.T, f *targetFixture) {
	t.Helper()
	_, err := f.admin.ExecContext(t.Context(), "CREATE TABLE cancel_fixture (id int PRIMARY KEY); INSERT INTO cancel_fixture VALUES (91503)")
	mustFor(t)(err)
	p, id := openSQLServerManual(t, f)
	spid := sqlServerManualSPID(t, f)
	block, err := f.admin.BeginTx(t.Context(), nil)
	mustFor(t)(err)
	defer func() { _ = block.Rollback() }()
	_, err = block.ExecContext(t.Context(), "UPDATE cancel_fixture SET id=91504 WHERE id=91503")
	mustFor(t)(err)
	_, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (91505)"})
	mustFor(t)(err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		out, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "UPDATE cancel_fixture SET id=91506 WHERE id=91503"})
		if out.Open || out.Pending != 0 || out.Outcome != "unknown" {
			err = errors.New("cancelled call did not clear state and report an unknown outcome")
		}
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for f.count(t, "SELECT COUNT(*) FROM sys.dm_exec_requests WHERE session_id=@p1 AND blocking_session_id > 0", spid) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("managed statement never waited on the fixture lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, query.ErrAgentUnknown) {
			t.Fatalf("cancelled SQL Server statement: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("cancelled statement did not return")
	}
	mustFor(t)(block.Rollback())
	awaitSQLServerNativeSession(t, f, int64(spid))
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91505") != 0 || f.count(t, "SELECT COUNT(*) FROM cancel_fixture WHERE id=91503") != 1 {
		t.Fatal("cancelled managed transaction left a visible change")
	}
}
