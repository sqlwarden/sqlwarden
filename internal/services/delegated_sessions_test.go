package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/query"
)

func TestInteractivePostgres(t *testing.T) {
	dsn := startTarget(t)
	for name, check := range map[string]func(*testing.T, *targetFixture){"permissions": checkInteractivePermissions, "busy": checkInteractiveBusy, "unknown": checkInteractiveUnknown, "revocation": checkInteractiveRevoke, "capacity": checkInteractiveCapacity, "cleanup": checkSessionCleanup, "role": checkRoleExpiry} {
		t.Run(name, func(t *testing.T) { check(t, newTargetFixture(t, newTestDeps(t), dsn)) })
	}
}

func openManual(t *testing.T, f *targetFixture, p access.Principal) string {
	t.Helper()
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", ConnectionID: f.refs["x"].ConnectionID, Access: "read_write", Mode: "manual"})
	mustFor(t)(err)
	return out.ID
}

func checkInteractiveCapacity(t *testing.T, f *targetFixture) {
	ctx := t.Context()
	p := f.delegate(t, access.CredentialAPIKey)
	first, second := openManual(t, f, p), openManual(t, f, p)
	in := query.AgentRequest{Operation: "open_session", ConnectionID: f.refs["x"].ConnectionID, Access: "read_write"}
	out, err := f.svc.Query.AgentSession(ctx, p, in)
	if !errors.Is(err, query.ErrAgentSessionLimit) || out.Sessions == nil || len(*out.Sessions) != 2 {
		t.Fatal("cap must return caller sessions")
	}
	editor, err := f.svc.Query.Connect(ctx, access.Principal{Subject: p.Subject}, f.refs["x"])
	mustFor(t)(err)
	if string(editor.ID) == first || string(editor.ID) == second || editor.Scope.GrantID != "" {
		t.Fatal("editor reused an agent session")
	}
	exec := func(id, sql string) (query.AgentResult, error) {
		return f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: sql})
	}
	for _, sql := range []string{"CREATE TEMP TABLE session_tmp (id int)", "INSERT INTO session_tmp VALUES (91)", "SELECT set_config('application_name','agent_marker',false)"} {
		_, err = exec(first, sql)
		mustFor(t)(err)
	}
	_, err = f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "commit", ID: first})
	mustFor(t)(err)
	out, err = exec(first, "SELECT id FROM session_tmp WHERE current_setting('application_name')='agent_marker'")
	mustFor(t)(err)
	if out.Result.RowsReturned != 1 {
		t.Fatal("session settings or temporary table lost")
	}
	if _, err = exec(second, "SELECT id FROM session_tmp"); err == nil {
		t.Fatal("temporary table shared")
	}
}

func checkInteractivePermissions(t *testing.T, f *targetFixture) {
	ctx := t.Context()
	dml := f.delegate(t, access.CredentialAPIKey, access.PermConnDML)
	dql := f.delegate(t, access.CredentialAPIKey, access.PermConnDQL)
	both := f.delegate(t, access.CredentialAPIKey, access.PermConnDML, access.PermConnDQL)
	both.Credential.ID = "refreshed"
	id := openManual(t, f, dml)
	call := func(p access.Principal, op, sql string) error {
		_, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: op, ID: id, SQL: sql})
		return err
	}
	const exec = "execute_in_session"
	for _, p := range []access.Principal{dml, dql} {
		if !errors.Is(call(p, exec, "SELECT 1"), query.ErrAgentSelect) {
			t.Fatal("missing writable SELECT authority")
		}
	}
	must := mustFor(t)
	must(call(dml, exec, "INSERT INTO edits VALUES (1)"))
	must(call(dml, "commit", ""))
	must(call(dml, exec, "INSERT INTO edits VALUES (2)"))
	must(call(both, exec, "SELECT * FROM edits"))
	for _, p := range []access.Principal{dml, dql} {
		if !errors.Is(call(p, "commit", ""), access.ErrForbidden) {
			t.Fatal("narrowed commit was not denied")
		}
	}
	if f.count(t, "SELECT count(*) FROM edits") != 1 {
		t.Fatal("narrowed commit changed durable state")
	}
	for _, field := range []string{"client", "grant", "account"} {
		other := both
		switch field {
		case "client":
			other.Credential.ClientID = "other"
		case "grant":
			other.Credential.GrantID = "other"
		case "account":
			other.Subject.ID++
		}
		for _, op := range []string{"close_session", "commit", exec} {
			if !errors.Is(call(other, op, "SELECT 1"), access.ErrNotFound) {
				t.Fatal("foreign session disclosed")
			}
		}
	}
	must(call(both, "rollback", ""))
	must(call(both, "close_session", ""))
}

func checkRoleExpiry(t *testing.T, f *targetFixture) {
	ctx := t.Context()
	p := f.delegate(t, access.CredentialAPIKey)
	id := openManual(t, f, p)
	_, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (91)"})
	mustFor(t)(err)
	f.table.exec("UPDATE role_bindings SET expires_at=? WHERE resource_type='connection' AND resource_id=?", time.Now().Add(-time.Minute), f.refs["x"].ConnectionID)
	_, err = f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "commit", ID: id})
	if err == nil || f.count(t, "SELECT count(*) FROM edits") != 0 || f.count(t, "SELECT count(*) FROM pg_stat_activity WHERE state='idle in transaction' AND datname=current_database()") != 0 {
		t.Fatal("role expiry did not stop and roll back pending work")
	}
}

func checkInteractiveBusy(t *testing.T, f *targetFixture) {
	ctx := t.Context()
	p := f.delegate(t, access.CredentialAPIKey)
	id := openManual(t, f, p)
	gate, err := f.admin.BeginTx(ctx, nil)
	mustFor(t)(err)
	defer func() { _ = gate.Rollback() }()
	_, err = gate.ExecContext(ctx, "SELECT pg_advisory_xact_lock(42)")
	mustFor(t)(err)
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "SELECT pg_advisory_xact_lock_shared(42)"})
		done <- err
	}()
	awaitBlockedAgents(t, f, 1)
	list, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "list_sessions"})
	mustFor(t)(err)
	if list.Sessions == nil || len(*list.Sessions) != 1 || (*list.Sessions)[0].ID != id {
		t.Fatal("busy session missing")
	}
	other := f.delegate(t, access.CredentialOAuthToken)
	foreign, err := f.svc.Query.AgentSession(ctx, other, query.AgentRequest{Operation: "list_sessions"})
	mustFor(t)(err)
	if foreign.Sessions == nil || len(*foreign.Sessions) != 0 {
		t.Fatal("foreign busy session listed")
	}
	_, err = f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "commit", ID: id})
	if !errors.Is(err, query.ErrAgentBusy) {
		t.Fatal("expected busy")
	}
	mustFor(t)(gate.Rollback())
	mustFor(t)(<-done)
}

func checkInteractiveUnknown(t *testing.T, f *targetFixture) {
	ctx := t.Context()
	p := f.delegate(t, access.CredentialAPIKey)
	for _, op := range []string{"close_session", "commit", "rollback"} {
		id := openManual(t, f, p)
		_, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits SELECT pg_backend_pid()"})
		mustFor(t)(err)
		identity, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "SELECT pg_backend_pid()"})
		mustFor(t)(err)
		if f.count(t, `SELECT pg_terminate_backend($1,5000)::int`, identity.Result.Rows[0][0].Integer) != 1 {
			t.Fatal("expected one terminated test transaction")
		}
		out, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: op, ID: id})
		if !errors.Is(err, query.ErrAgentUnknown) || out.Outcome != "unknown" {
			t.Fatalf("%s outcome=%s, err=%v", op, out.Outcome, err)
		}
		_, err = f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "commit", ID: id})
		if !errors.Is(err, access.ErrNotFound) {
			t.Fatal("uncertain session reused")
		}
	}
}

func checkSessionCleanup(t *testing.T, f *targetFixture) {
	ctx := t.Context()
	p := f.delegate(t, access.CredentialAPIKey)
	for _, reason := range []string{"grant", "target", "read_only", "shutdown"} {
		id := openManual(t, f, p)
		_, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES(5)"})
		mustFor(t)(err)
		switch reason {
		case "grant":
			_, err = f.runtime.RevokeGrant(ctx, p.Credential.GrantID)
		case "target":
			_, err = f.runtime.RevokeConnection(ctx, fmt.Sprint(f.refs["x"].ConnectionID))
		case "read_only":
			_, err = f.runtime.RevokeAgents(ctx, fmt.Sprint(f.orgA), true)
		case "shutdown":
			f.runtime.Shutdown()
		}
		mustFor(t)(err)
		if f.count(t, "SELECT count(*) FROM edits") != 0 || f.count(t, "SELECT count(*) FROM pg_stat_activity WHERE state='idle in transaction' AND datname=current_database()") != 0 {
			t.Fatal("cleanup left work pending", reason)
		}
		_, err = f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "commit", ID: id})
		if !errors.Is(err, access.ErrNotFound) {
			t.Fatal("closed session reused", reason)
		}
	}
}

func checkInteractiveRevoke(t *testing.T, f *targetFixture) {
	ctx := t.Context()
	p := f.delegate(t, access.CredentialAPIKey)
	id := openManual(t, f, p)
	_, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (91427)"})
	mustFor(t)(err)
	gate := make(chan struct{})
	done := make(chan error, 2)
	for range 2 {
		go func() { <-gate; _, err := f.runtime.RevokeGrant(ctx, p.Credential.GrantID); done <- err }()
	}
	close(gate)
	mustFor(t)(<-done)
	mustFor(t)(<-done)
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(ctx, 0)
	mustFor(t)(err)
	n := 0
	for _, event := range events {
		if event.Metadata["operation"] == "queries:rollback" && event.Metadata["reason"] == "grant_revoked" {
			n++
		}
	}
	raw, err := json.Marshal(events)
	mustFor(t)(err)
	if len(events) != 2 || strings.Contains(string(raw), "91427") || strings.Contains(string(raw), "INSERT INTO") || strings.Contains(string(raw), "edits") {
		t.Fatal("unexpected event count or sensitive audit fields")
	}
	if n != 1 || f.count(t, "SELECT count(*) FROM edits") != 0 {
		t.Fatal("expected exactly one automatic rollback")
	}
}
