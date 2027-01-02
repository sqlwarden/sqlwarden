package services

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/query"
	"modernc.org/sqlite"
)

// endlessRead signals endlessStarted from inside the running statement.
const endlessRead = "WITH RECURSIVE c(x) AS (SELECT endless_started() UNION ALL SELECT x + 1 FROM c) SELECT count(*) FROM c"

var endlessStarted = make(chan struct{}, 1)

func init() {
	sqlite.MustRegisterScalarFunction("endless_started", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		endlessStarted <- struct{}{}
		return int64(1), nil
	})
}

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

// waitingRead is a read that runs until it is stopped. started returns once the
// target runs it. state reads a protection flag and the number of edits.
type waitingRead struct {
	sql, state string
	started    func()
}

func TestInteractiveSQLite(t *testing.T) {
	wait := waitingRead{endlessRead, "SELECT query_only, (SELECT count(*) FROM edits) FROM pragma_query_only", func() { <-endlessStarted }}
	checkReadSessions(t, func(t *testing.T) (*targetFixture, waitingRead) { return newSQLiteFixture(t, newTestDeps(t)), wait })
}

func TestInteractiveMariaDB(t *testing.T) {
	dsn := startMariaDB(t)
	t.Run("lost", func(t *testing.T) { checkReadSessionLost(t, newMariaDBFixture(t, dsn)) })
	checkReadSessions(t, func(t *testing.T) (*targetFixture, waitingRead) {
		f := newMariaDBFixture(t, dsn)
		gate, err := f.admin.Conn(t.Context())
		mustFor(t)(err)
		t.Cleanup(func() { _ = gate.Close() })
		_, err = gate.ExecContext(t.Context(), "SELECT GET_LOCK('read_gate',0)")
		mustFor(t)(err)
		return f, waitingRead{"SELECT GET_LOCK('read_gate',600)", "SELECT @@in_transaction, (SELECT COUNT(*) FROM edits)", func() { f.awaitMySQL(t, "AND STATE='User lock'", 1) }}
	})
}

func TestInteractiveCockroachDB(t *testing.T) {
	dsn := startCockroachDB(t)
	start := func(t *testing.T) (*targetFixture, waitingRead) {
		f := newCockroachDBFixture(t, dsn)
		return f, waitingRead{"SELECT pg_sleep(600)", "SELECT (current_setting('transaction_read_only') = 'on')::INT8, (SELECT count(*) FROM edits)", func() { f.awaitCockroachDB(t, "AND active_queries LIKE '%pg_sleep%'", 1) }}
	}
	t.Run("ended by the target", func(t *testing.T) {
		f, wait := start(t)
		checkReadSessionEnded(t, f, wait)
	})
	checkReadSessions(t, start)
}

// checkReadSessionEnded ends the session on the target while it is idle and while
// it reads. Neither may continue on another connection.
func checkReadSessionEnded(t *testing.T, f *targetFixture, wait waitingRead) {
	p := f.delegate(t, access.CredentialAPIKey)
	run := func(id, sql string) (query.AgentResult, error) {
		return f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: sql})
	}
	for _, busy := range []bool{false, true} {
		id := openReads(t, f, p)
		identity, err := run(id, "SELECT current_setting('session_id')")
		mustFor(t)(err)
		end := func() {
			_, err := f.admin.ExecContext(t.Context(), "CANCEL SESSION '"+identity.Result.Rows[0][0].Text+"'")
			mustFor(t)(err)
		}
		type outcome struct {
			query.AgentResult
			err error
		}
		done := make(chan outcome, 1)
		read := func(sql string) { out, err := run(id, sql); done <- outcome{out, err} }
		if busy {
			go read(wait.sql)
			wait.started()
			end()
		} else {
			end()
			f.awaitCockroachDB(t, "", 0)
			read("SELECT 1")
		}
		out := <-done
		if !errors.Is(out.err, query.ErrAgentUnknown) || out.Result != nil {
			t.Fatalf("busy=%t: read on an ended session = %+v, %v", busy, out.Result, out.err)
		}
		if _, err := run(id, "SELECT 1"); !errors.Is(err, access.ErrNotFound) {
			t.Fatalf("busy=%t: lost session = %v", busy, err)
		}
		f.awaitCockroachDB(t, "", 0)
	}
}

// checkReadSessionLost ends the connection between a read and its cleanup. The
// result must not be returned, and the session must not move to another connection.
func checkReadSessionLost(t *testing.T, f *targetFixture) {
	_, err := f.admin.ExecContext(t.Context(), "DROP FUNCTION IF EXISTS end_session; CREATE FUNCTION end_session() RETURNS int BEGIN SET SESSION completion_type=2; RETURN 1; END")
	mustFor(t)(err)
	p := f.delegate(t, access.CredentialAPIKey)
	id := openReads(t, f, p)
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "SELECT end_session()"})
	if !errors.Is(err, query.ErrAgentUnknown) || out.Result != nil {
		t.Fatalf("read without cleanup = %+v, %v", out.Result, err)
	}
	if _, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "SELECT 1"}); !errors.Is(err, access.ErrNotFound) {
		t.Fatalf("lost session = %v", err)
	}
	f.awaitMySQL(t, "", 0)
}

func checkReadSessions(t *testing.T, start func(*testing.T) (*targetFixture, waitingRead)) {
	for name, check := range map[string]func(*testing.T, *targetFixture, waitingRead){"permissions": checkReadSessionAccess, "cancel": checkReadSessionCancel, "cleanup": checkReadSessionCleanup} {
		t.Run(name, func(t *testing.T) {
			f, wait := start(t)
			check(t, f, wait)
		})
	}
}

func openReads(t *testing.T, f *targetFixture, p access.Principal) string {
	t.Helper()
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", ConnectionID: f.refs["x"].ConnectionID, Access: "read_only"})
	mustFor(t)(err)
	return out.ID
}

func checkReadSessionAccess(t *testing.T, f *targetFixture, _ waitingRead) {
	ctx := t.Context()
	dql, dml := f.delegate(t, access.CredentialAPIKey, access.PermConnDQL), f.delegate(t, access.CredentialAPIKey, access.PermConnDML)
	open := query.AgentRequest{Operation: "open_session", ConnectionID: f.refs["x"].ConnectionID, Access: "read_only"}
	if _, err := f.svc.Query.AgentSession(ctx, dml, open); !errors.Is(err, access.ErrForbidden) || errors.Is(err, query.ErrUnsupportedChange) {
		t.Fatalf("open without read access = %v", err)
	}
	id := openReads(t, f, dql)
	read := query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "SELECT count(*) FROM edits"}
	if _, err := f.svc.Query.AgentSession(ctx, dml, read); !errors.Is(err, access.ErrForbidden) || errors.Is(err, query.ErrUnsupportedChange) {
		t.Fatalf("read without read access = %v", err)
	}
	write := read
	write.SQL = "INSERT INTO edits VALUES (1)"
	if _, err := f.svc.Query.AgentSession(ctx, dql, write); !errors.Is(err, query.ErrReadRequired) {
		t.Fatalf("change = %v", err)
	}
	for _, field := range []string{"client", "grant", "account"} {
		other := dql
		switch field {
		case "client":
			other.Credential.ClientID = "other"
		case "grant":
			other = f.delegate(t, access.CredentialOAuthToken, access.PermConnDQL)
		case "account":
			other.Subject.ID++
		}
		for _, op := range []string{"execute_in_session", "close_session"} {
			if _, err := f.svc.Query.AgentSession(ctx, other, query.AgentRequest{Operation: op, ID: id, SQL: "SELECT 1"}); !errors.Is(err, access.ErrNotFound) {
				t.Fatalf("%s of a foreign %s = %v", op, field, err)
			}
		}
		if list, err := f.svc.Query.AgentSession(ctx, other, query.AgentRequest{Operation: "list_sessions"}); err == nil && len(*list.Sessions) != 0 {
			t.Fatal("foreign session listed to", field)
		}
	}
	out, err := f.svc.Query.AgentSession(ctx, dql, read)
	if err != nil || out.Result.Rows[0][0].Integer != 0 || f.count(t, "SELECT count(*) FROM edits") != 0 {
		t.Fatalf("read after refusals = %v", err)
	}
}

func checkReadSessionCancel(t *testing.T, f *targetFixture, wait waitingRead) {
	p := f.delegate(t, access.CredentialAPIKey)
	id, neighbour := openReads(t, f, p), openReads(t, f, p)
	run := func(ctx context.Context, id, sql string) error {
		_, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: sql})
		return err
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, id, wait.sql) }()
	wait.started()
	if err := run(t.Context(), id, "SELECT 1"); !errors.Is(err, query.ErrAgentBusy) {
		t.Fatalf("overlapping read = %v", err)
	}
	mustFor(t)(run(t.Context(), neighbour, "SELECT 1"))
	_, err := f.admin.ExecContext(t.Context(), "INSERT INTO edits VALUES (1)")
	mustFor(t)(err)
	cancel()
	requireConfirmedStop(t, <-done, context.Canceled)
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: wait.state})
	if err != nil || out.Result.Rows[0][0].Integer != 1 || out.Result.Rows[0][1].Integer != 1 {
		t.Fatalf("read after a cancellation = %v", err)
	}
	mustFor(t)(run(t.Context(), neighbour, "SELECT 1"))
}

func checkReadSessionCleanup(t *testing.T, f *targetFixture, wait waitingRead) {
	ctx := t.Context()
	p := f.delegate(t, access.CredentialAPIKey)
	run := func(id, sql string) error {
		_, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: sql})
		return err
	}
	for reason, end := range map[string]func() (int, error){
		"grant":  func() (int, error) { return f.runtime.RevokeGrant(ctx, p.Credential.GrantID) },
		"target": func() (int, error) { return f.runtime.RevokeConnection(ctx, fmt.Sprint(f.refs["x"].ConnectionID)) },
	} {
		idle, busy := openReads(t, f, p), openReads(t, f, p)
		if _, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "open_session", ConnectionID: f.refs["x"].ConnectionID, Access: "read_only"}); !errors.Is(err, query.ErrAgentSessionLimit) {
			t.Fatalf("%s: open above the limit = %v", reason, err)
		}
		// A read-only cap ends only sessions that can change data.
		if n, err := f.runtime.RevokeAgents(ctx, fmt.Sprint(f.orgA), true); n != 0 || err != nil {
			t.Fatalf("read-only cap ended %d sessions: %v", n, err)
		}
		mustFor(t)(run(idle, "SELECT 1"))
		done := make(chan error, 1)
		go func() { done <- run(busy, wait.sql) }()
		wait.started()
		if n, err := end(); n != 2 || err != nil {
			t.Fatalf("%s ended %d sessions: %v", reason, n, err)
		}
		if err := <-done; err == nil {
			t.Fatal(reason, "left a statement running")
		}
		for _, id := range []string{idle, busy} {
			if err := run(id, "SELECT 1"); !errors.Is(err, access.ErrNotFound) {
				t.Fatalf("%s: ended session = %v", reason, err)
			}
		}
	}
	// Both slots are free again.
	openReads(t, f, p)
	openReads(t, f, p)
}
