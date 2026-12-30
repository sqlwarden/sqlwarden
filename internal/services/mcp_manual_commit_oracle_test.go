//go:build integration

package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/query"
)

func checkOracleManagedManual(t *testing.T, f *targetFixture, c *sdk.ClientSession, observer *sql.DB) {
	t.Helper()
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "write_manual"}, false)), &opened))
	if opened.ID == "" || opened.Mode != "manual" || opened.Open || opened.Pending != 0 {
		t.Fatalf("unexpected session at open: %+v", opened)
	}
	session := map[string]any{"session_id": opened.ID}
	exec := func(sql string) map[string]any { return map[string]any{"session_id": opened.ID, "sql": sql} }
	const observerQuery = "SELECT COUNT(*) FROM edits WHERE id=91427"
	const targetSessions = "SELECT sid || ':' || serial# FROM v$session WHERE username='WARDEN' ORDER BY sid"
	backendIDs := oracleTargetIDs(t, observer, targetSessions)
	if len(backendIDs) != 2 {
		t.Fatalf("expected the observer and one managed database session: %v", backendIDs)
	}
	for _, end := range []string{"rollback", "commit"} {
		assertOracleManualStatus(t, callRead(t, c, "execute_in_session", exec("INSERT INTO edits VALUES (91427)"), false), 1)
		read := callRead(t, c, "execute_in_session", exec("SELECT id FROM edits WHERE id=91427"), false)
		assertOracleManualStatus(t, read, 2)
		if !strings.Contains(read, "91427") || f.count(t, observerQuery) != 0 {
			t.Fatal("the same session must see the pending edit while the observer cannot")
		}
		failure := callRead(t, c, "execute_in_session", exec("INSERT INTO missing_edits VALUES (3)"), true)
		assertOracleManualStatus(t, failure, 2)
		if strings.Contains(failure, "missing_edits") {
			t.Fatalf("target diagnostic exposed SQL: %s", failure)
		}
		for _, sql := range []string{"CREATE TABLE managed_refused (id NUMBER)", "COMMIT", "BEGIN NULL; END;"} {
			refuseCall(t, c, "execute_in_session", exec(sql), "unsupported")
		}
		refuseCall(t, c, "execute_in_session", exec("UPDATE edits SET id=2"), "confirmation_required")
		if f.count(t, observerQuery) != 0 {
			t.Fatal("a refused statement committed pending work")
		}
		assertOracleManualStatus(t, callRead(t, c, end, session, false), 0)
		want := 0
		if end == "commit" {
			want = 1
		}
		if f.count(t, observerQuery) != want || strings.Join(oracleTargetIDs(t, observer, targetSessions), ",") != strings.Join(backendIDs, ",") {
			t.Fatalf("unexpected visibility or connection replacement after %s", end)
		}
	}
	checkOracleManualResultLimit(t, f, c, opened.ID)
	list := callRead(t, c, "list_sessions", map[string]any{}, false)
	if !strings.Contains(list, `"pending_statements":1`) || strings.Contains(list, "SELECT") {
		t.Fatalf("listing did not preserve safe pending status: %s", list)
	}
	assertOracleManualStatus(t, callRead(t, c, "execute_in_session", exec("DELETE FROM edits WHERE id=91427"), false), 2)
	closed := callRead(t, c, "close_session", session, false)
	if !strings.Contains(closed, `"outcome":"rolled_back"`) || f.count(t, observerQuery) != 1 {
		t.Fatalf("close did not confirm rollback: %s", closed)
	}
	awaitOracleCount(t, observer, "SELECT COUNT(*) FROM v$session WHERE username='WARDEN'", 1)
}

func checkOracleManualResultLimit(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	t.Helper()
	f.table.exec("UPDATE access_grants SET max_rows=1")
	defer f.table.exec("UPDATE access_grants SET max_rows=10")
	out := callRead(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": "SELECT id FROM edits ORDER BY id"}, false)
	assertOracleManualStatus(t, out, 1)
	if !strings.Contains(out, `"rows_returned":1`) || !strings.Contains(out, "max_result_rows") {
		t.Fatalf("manual read ignored grant result limit: %s", out)
	}
}

func oracleTargetIDs(t *testing.T, observer *sql.DB, statement string) []string {
	t.Helper()
	rows, err := observer.QueryContext(t.Context(), statement)
	mustFor(t)(err)
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		mustFor(t)(rows.Scan(&id))
		ids = append(ids, id)
	}
	mustFor(t)(rows.Err())
	return ids
}

func assertOracleManualStatus(t *testing.T, body string, pending int) {
	t.Helper()
	var status query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(body), &status))
	if status.Pending != pending || status.Open != (pending > 0) || status.Mode != "manual" {
		t.Fatalf("expected manual status with %d pending statements: %s", pending, body)
	}
}

func checkOracleManualRevoke(t *testing.T, f *targetFixture, observer *sql.DB) {
	t.Helper()
	ctx := t.Context()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	opened, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID})
	mustFor(t)(err)
	_, err = f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: opened.ID, SQL: "INSERT INTO edits VALUES (3456)"})
	mustFor(t)(err)
	count, err := f.runtime.RevokeGrant(ctx, p.Credential.GrantID)
	mustFor(t)(err)
	if count != 1 || f.svc.Query.HasOwnedAgentSession(ctx, p) || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=3456") != 0 {
		t.Fatal("grant revocation did not close and roll back the database session")
	}
	awaitOracleCount(t, observer, "SELECT COUNT(*) FROM v$session WHERE username='WARDEN'", 1)
}

func checkOracleManualCancel(t *testing.T, f *targetFixture, observer *sql.DB) {
	t.Helper()
	_, err := f.admin.ExecContext(t.Context(), "INSERT INTO edits VALUES (2345)")
	mustFor(t)(err)
	tx, err := f.admin.BeginTx(t.Context(), nil)
	mustFor(t)(err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(t.Context(), "UPDATE edits SET id=2345 WHERE id=2345")
	mustFor(t)(err)
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	opened, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID})
	mustFor(t)(err)
	_, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: opened.ID, SQL: "INSERT INTO edits VALUES (2346)"})
	mustFor(t)(err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const write = "UPDATE edits SET id=2347 WHERE id=2345"
	done := make(chan error, 1)
	go func() {
		out, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: opened.ID, SQL: write})
		if out.Outcome != "unknown" || !errors.Is(err, query.ErrAgentUnknown) || out.Open || out.Pending != 0 {
			err = errors.New("cancelled row-lock wait did not report unknown outcome and clear pending state")
		}
		done <- err
	}()
	awaitOracleCount(t, observer, "SELECT COUNT(*) FROM v$session s JOIN v$sql q ON q.sql_id=s.sql_id AND q.child_number=s.sql_child_number WHERE s.username='WARDEN' AND q.sql_text=:1 AND s.blocking_session IS NOT NULL", 1, write)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, query.ErrAgentUnknown) {
			t.Fatalf("cancelled Oracle statement: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Oracle statement did not return its outcome after cancellation")
	}
	mustFor(t)(tx.Rollback())
	awaitOracleCount(t, observer, "SELECT COUNT(*) FROM v$session WHERE username='WARDEN'", 1)
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id IN (2346, 2347)") != 0 {
		t.Fatal("cancelled managed transaction left a visible write")
	}
}
