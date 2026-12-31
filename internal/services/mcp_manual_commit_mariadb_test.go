package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"
)

func TestMCPManualCommitMariaDB(t *testing.T) {
	dsn := startMariaDB(t)
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newMariaDBFixture(t, dsn)
			var targetVersion string
			mustFor(t)(f.admin.QueryRowContext(t.Context(), "SELECT VERSION()").Scan(&targetVersion))
			t.Logf("target: %s", targetVersion)
			_, err := f.admin.ExecContext(t.Context(), "ALTER TABLE edits ENGINE=InnoDB, ADD PRIMARY KEY (id)")
			mustFor(t)(err)
			c := sessionClient(t, f, version)
			id := f.refs["x"].ConnectionID
			support, _ := listedSupport(t, c, id)
			if support.OpenSession.WriteManual != query.ToolConditional || support.OpenSession.ReadOnly != query.ToolSupported ||
				support.OpenSession.WriteAuto != query.ToolSupported || support.ApplyBatch != query.ToolUnavailable {
				t.Fatalf("unexpected discovery: %+v", support)
			}
			refuseLegacyWritableSessions(t, c, id)
			checkNamedReadOnlySession(t, c, id)
			checkAutoCommitSession(t, f, c, "SELECT CONNECTION_ID()", false)
			f.awaitMySQL(t, "", 0)
			t.Run("authorization", func(t *testing.T) { checkMariaDBManualAuthority(t, f) })
			t.Run("visibility", func(t *testing.T) { checkMariaDBManualVisibility(t, f, c) })
			t.Run("cancellation", func(t *testing.T) { checkMariaDBManualCancel(t, f) })
			t.Run("lost connection", func(t *testing.T) { checkMariaDBManualDisconnect(t, f) })
			t.Run("revocation", func(t *testing.T) { checkMariaDBManualEnd(t, f, false) })
			t.Run("expiry", func(t *testing.T) { checkMariaDBManualEnd(t, f, true) })
		})
	}
}

func checkMariaDBManualAuthority(t *testing.T, f *targetFixture) {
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
	f.awaitMySQL(t, "", 0)
}

func checkMariaDBManualVisibility(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	body := callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "write_manual"}, false)
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(body), &opened))
	assertMariaDBManualStatus(t, body, false, 0)
	spid := mariaDBManualConnectionID(t, f)
	session := map[string]any{"session_id": opened.ID}
	exec := func(sql string) map[string]any { return map[string]any{"session_id": opened.ID, "sql": sql} }
	const observer = "SELECT COUNT(*) FROM edits WHERE id=91501"
	for _, end := range []string{"rollback", "commit"} {
		assertMariaDBManualStatus(t, callRead(t, c, "execute_in_session", exec("INSERT INTO edits (id) VALUES (91501)"), false), true, 1)
		read := callRead(t, c, "execute_in_session", exec("SELECT id FROM edits WHERE id=91501"), false)
		assertMariaDBManualStatus(t, read, true, 2)
		if !strings.Contains(read, "91501") || f.count(t, observer) != 0 || mariaDBManualConnectionID(t, f) != spid {
			t.Fatal("pending edit was not private to the managed connection")
		}
		checkMariaDBManualRefusals(t, c, opened.ID)
		failure := callRead(t, c, "execute_in_session", exec("INSERT INTO edits VALUES (91507), (91501)"), true)
		assertMariaDBManualStatus(t, failure, true, 2)
		assertMariaDBManualStatus(t, callRead(t, c, end, session, false), false, 0)
		want := 0
		if end == "commit" {
			want = 1
		}
		if f.count(t, observer) != want || mariaDBManualConnectionID(t, f) != spid || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91507") != 0 {
			t.Fatalf("unexpected visibility, savepoint recovery or affinity after %s", end)
		}
	}
	checkMariaDBManualLimit(t, f, c, opened.ID)
	assertMariaDBManualStatus(t, callRead(t, c, "execute_in_session", exec("DELETE FROM edits WHERE id=91501"), false), true, 2)
	closed := callRead(t, c, "close_session", session, false)
	f.awaitMySQL(t, "", 0)
	if !strings.Contains(closed, `"outcome":"rolled_back"`) || f.count(t, observer) != 1 {
		t.Fatalf("close did not roll back: %s", closed)
	}
}

func checkMariaDBManualRefusals(t *testing.T, c *sdk.ClientSession, id string) {
	t.Helper()
	for _, sql := range []string{"CREATE TABLE refused (id int)", "ALTER TABLE edits ADD COLUMN extra int", "TRUNCATE TABLE edits", "COMMIT", "ROLLBACK", "SAVEPOINT one", "SET autocommit=1", "SELECT 1; SELECT 2"} {
		refuseCall(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": sql}, "unsupported")
	}
	refuseCall(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": "UPDATE edits SET id=2"}, "confirmation_required")
	list := callRead(t, c, "list_sessions", map[string]any{}, false)
	if !strings.Contains(list, `"pending_statements":2`) || strings.Contains(list, "91501") {
		t.Fatalf("pending status lost its count or disclosed SQL: %s", list)
	}
}

func checkMariaDBManualLimit(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	t.Helper()
	f.table.exec("UPDATE access_grants SET max_rows=1")
	defer f.table.exec("UPDATE access_grants SET max_rows=10")
	out := callRead(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": "SELECT id FROM edits ORDER BY id"}, false)
	assertMariaDBManualStatus(t, out, true, 1)
	if !strings.Contains(out, `"rows_returned":1`) || !strings.Contains(out, "max_result_rows") {
		t.Fatalf("manual read did not respect the grant's row limit: %s", out)
	}
}

func assertMariaDBManualStatus(t *testing.T, body string, open bool, pending int) {
	t.Helper()
	var status query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(body), &status))
	if status.Mode != "manual" || status.Open != open || status.Pending != pending {
		t.Fatalf("want manual status, open=%v pending=%d: %s", open, pending, body)
	}
}

func mariaDBManualConnectionID(t *testing.T, f *targetFixture) int {
	t.Helper()
	f.awaitMySQL(t, "", 1)
	return f.count(t, "SELECT MIN(ID) FROM information_schema.processlist WHERE DB=DATABASE() AND ID<>CONNECTION_ID()")
}

func openMariaDBManual(t *testing.T, f *targetFixture, p access.Principal) string {
	t.Helper()
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID})
	mustFor(t)(err)
	return out.ID
}

func checkMariaDBManualEnd(t *testing.T, f *targetFixture, expiry bool) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	grant := p.Credential.GrantID
	if expiry {
		original := f.table.get(grant).ExpiresAt
		defer f.grants.change(grant, func(g *access.Grant) { g.ExpiresAt = original })
		f.grants.change(grant, func(g *access.Grant) { g.ExpiresAt = time.Now().Add(3 * time.Second) })
	}
	id := openMariaDBManual(t, f, p)
	_, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (91502)"})
	mustFor(t)(err)
	if !expiry {
		n, err := f.runtime.RevokeGrant(t.Context(), grant)
		mustFor(t)(err)
		if n != 1 {
			t.Fatalf("revoked %d database sessions, want 1", n)
		}
	}
	f.awaitMySQL(t, "", 0)
	if f.svc.Query.HasOwnedAgentSession(t.Context(), p) || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91502") != 0 {
		t.Fatal("grant cleanup did not close and roll back the database session")
	}
}

func checkMariaDBManualDisconnect(t *testing.T, f *targetFixture) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := openMariaDBManual(t, f, p)
	spid := mariaDBManualConnectionID(t, f)
	_, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (91509)"})
	mustFor(t)(err)
	_, err = f.admin.ExecContext(t.Context(), fmt.Sprintf("KILL CONNECTION %d", spid))
	mustFor(t)(err)
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "commit", ID: id})
	if !errors.Is(err, query.ErrAgentUnknown) || out.Outcome != "unknown" || out.Open || out.Pending != 0 {
		t.Fatalf("lost target connection: %+v, %v", out, err)
	}
	f.awaitMySQL(t, "", 0)
	if f.svc.Query.HasOwnedAgentSession(t.Context(), p) || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91509") != 0 {
		t.Fatal("lost database session was retained or left a visible edit")
	}
}

func checkMariaDBManualCancel(t *testing.T, f *targetFixture) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := openMariaDBManual(t, f, p)
	spid := mariaDBManualConnectionID(t, f)
	_, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (91505)"})
	mustFor(t)(err)
	gate, err := f.admin.BeginTx(t.Context(), nil)
	mustFor(t)(err)
	defer func() { _ = gate.Rollback() }()
	_, err = gate.ExecContext(t.Context(), "UPDATE edits SET id=91504 WHERE id=91501")
	mustFor(t)(err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		out, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "UPDATE edits SET id=91506 WHERE id=91501"})
		if out.Outcome != "unknown" || out.Open || out.Pending != 0 {
			err = fmt.Errorf("cancelled statement did not clear pending state: %+v, %w", out, err)
		} else if errors.Is(err, query.ErrAgentUnknown) {
			err = nil
		}
		done <- err
	}()
	f.awaitMySQL(t, fmt.Sprintf("AND ID=%d AND INFO LIKE 'UPDATE edits SET id=91506%%'", spid), 1)
	cancel()
	select {
	case err := <-done:
		mustFor(t)(err)
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled statement did not return")
	}
	mustFor(t)(gate.Rollback())
	f.awaitMySQL(t, "", 0)
	if f.svc.Query.HasOwnedAgentSession(t.Context(), p) || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91501") != 1 ||
		f.count(t, "SELECT COUNT(*) FROM edits WHERE id IN (91505, 91506)") != 0 {
		t.Fatal("cancelled session was retained or left a visible change")
	}
}
