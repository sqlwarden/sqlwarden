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

func TestMCPManualCommitYugabyteDB(t *testing.T) {
	dsn := startAutoCommitTarget(t, "yugabytedb/yugabyte:2024.2.11.0-b36", "5433/tcp", "pgx", "postgres://yugabyte:yugabyte@%s/yugabyte?sslmode=disable", []string{"bin/yugabyted", "start", "--background=false"})
	f := newActionFixtureAs(t, newTestDeps(t), targetCredentials{"yugabyte", dsn + "&application_name=sqlwarden_yugabyte_manual_fixture"}, "pgx", dsn)
	f.useDriver(t, "yugabyte")
	logNativeVersion(t, f, "yugabyte")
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
	t.Run("preflight", func(t *testing.T) { checkYugabyteManualPreflight(t, dsn) })
	t.Run("authority", func(t *testing.T) { checkYugabyteManualAuthority(t, f) })
	t.Run("recheck", func(t *testing.T) { checkYugabyteManualRecheck(t, f) })
	t.Run("visibility", func(t *testing.T) { checkYugabyteManualVisibility(t, f, c) })
	t.Run("cancellation", func(t *testing.T) { checkYugabyteManualCancel(t, f) })
	t.Run("revocation", func(t *testing.T) { checkYugabyteManualEnd(t, f, false) })
	t.Run("expiry", func(t *testing.T) { checkYugabyteManualEnd(t, f, true) })
	t.Run("connection_loss", func(t *testing.T) { checkYugabyteManualLost(t, f) })
	t.Run("other_modes", func(t *testing.T) { checkYugabyteManualOtherModes(t, f, c) })
	t.Run("editor", func(t *testing.T) { checkYugabyteManualEditor(t, dsn) })
}

func checkYugabyteManualPreflight(t *testing.T, dsn string) {
	t.Helper()
	t.Run("direct", func(t *testing.T) {
		d, err := engine.New("yugabyte")
		mustFor(t)(err)
		mustFor(t)(d.Connect(t.Context(), engine.ConnectionConfig{DSN: dsn}))
		defer func() { _ = d.Close() }()
		mustFor(t)(d.(transaction.ManualCommitSession).PinManualCommit(t.Context()))
	})
	for _, params := range []string{"yb_disable_transactional_writes=on", "standard_conforming_strings=off", "default_transaction_read_only=on"} {
		t.Run(params, func(t *testing.T) {
			d, err := engine.New("yugabyte")
			mustFor(t)(err)
			mustFor(t)(d.Connect(t.Context(), engine.ConnectionConfig{DSN: dsn + "&" + params}))
			defer func() { _ = d.Close() }()
			if err := d.(transaction.ManualCommitSession).PinManualCommit(t.Context()); err == nil {
				t.Fatal("preflight accepted unsupported YSQL settings")
			}
		})
	}
}

func checkYugabyteManualAuthority(t *testing.T, f *targetFixture) {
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
}

func checkYugabyteManualVisibility(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "write_manual"}, false)), &opened))
	assertYugabyteManualStatus(t, &opened, false, 0)
	pid := yugabyteManualPID(t, f)
	for _, end := range []string{"rollback", "commit"} {
		checkYugabyteManualPending(t, f, c, opened.ID)
		got := callYugabyteManual(t, c, end, opened.ID, "")
		assertYugabyteManualStatus(t, got.AgentStatus, false, 0)
		want := 1
		if end == "commit" {
			want = 2
		}
		if yugabyteManualPID(t, f) != pid || f.count(t, "SELECT count(*) FROM edits") != want || f.count(t, "SELECT count(*) FROM edits WHERE id=91503") != 0 {
			t.Fatalf("unexpected visibility or connection affinity after %s", end)
		}
	}
	checkYugabyteManualLimit(t, f, c, opened.ID)
	assertYugabyteManualStatus(t, callYugabyteManual(t, c, "execute_in_session", opened.ID, "DELETE FROM edits WHERE id=91501").AgentStatus, true, 2)
	closed := callYugabyteManual(t, c, "close_session", opened.ID, "")
	awaitYugabyteManualGone(t, f, pid)
	if closed.Outcome != "rolled_back" || f.count(t, "SELECT count(*) FROM edits WHERE id=91501") != 1 {
		t.Fatalf("close did not roll back: %+v", closed.AgentStatus)
	}
}

func yugabyteManualPID(t *testing.T, f *targetFixture) int {
	t.Helper()
	var pid, count int
	mustFor(t)(f.admin.QueryRowContext(t.Context(), `SELECT coalesce(min(pid), 0), count(*) FROM pg_stat_activity
		WHERE application_name='sqlwarden_yugabyte_manual_fixture'`).Scan(&pid, &count))
	if count != 1 || pid <= 0 {
		t.Fatalf("found %d fixture backends, want one (pid=%d)", count, pid)
	}
	return pid
}

func awaitYugabyteManualGone(t *testing.T, f *targetFixture, pid int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		var count int
		mustFor(t)(f.admin.QueryRowContext(ctx, "SELECT count(*) FROM pg_stat_activity WHERE pid=$1", pid).Scan(&count))
		if count == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func checkYugabyteManualEnd(t *testing.T, f *targetFixture, expiry bool) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	grant := p.Credential.GrantID
	if expiry {
		original := f.table.get(grant).ExpiresAt
		defer f.grants.change(grant, func(g *access.Grant) { g.ExpiresAt = original })
		f.grants.change(grant, func(g *access.Grant) { g.ExpiresAt = time.Now().Add(3 * time.Second) })
	}
	id := stageYugabyteManual(t, f, p)
	pid := yugabyteManualPID(t, f)
	if !expiry {
		n, err := f.runtime.RevokeGrant(t.Context(), grant)
		mustFor(t)(err)
		if n != 1 {
			t.Fatalf("revoked %d database sessions, want 1", n)
		}
	}
	assertYugabyteManualGone(t, f, p, id, pid)
}

func checkYugabyteManualLost(t *testing.T, f *targetFixture) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := stageYugabyteManual(t, f, p)
	pid := yugabyteManualPID(t, f)
	var terminated bool
	mustFor(t)(f.admin.QueryRowContext(t.Context(), "SELECT pg_terminate_backend($1)", pid).Scan(&terminated))
	if !terminated {
		t.Fatalf("fixture could not terminate backend %d", pid)
	}
	awaitYugabyteManualGone(t, f, pid)
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "commit", ID: id})
	if !errors.Is(err, query.ErrAgentUnknown) || out.Outcome != "unknown" {
		t.Fatalf("lost target connection: %+v, %v", out, err)
	}
	assertYugabyteManualStatus(t, out.AgentStatus, false, 0)
	assertYugabyteManualGone(t, f, p, id, pid)
}

func checkYugabyteManualCancel(t *testing.T, f *targetFixture) {
	t.Helper()
	_, err := f.admin.ExecContext(t.Context(), "CREATE VIEW manual_slow AS SELECT 1 AS id FROM pg_catalog.pg_sleep(30)")
	mustFor(t)(err)
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := stageYugabyteManual(t, f, p)
	pid := yugabyteManualPID(t, f)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type reply struct {
		out query.AgentResult
		err error
	}
	done := make(chan reply, 1)
	go func() {
		out, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "SELECT id FROM manual_slow /* manual_cancel_fixture */"})
		done <- reply{out, err}
	}()
	f.awaitRunning(t, "manual_cancel_fixture", 1)
	cancel()
	select {
	case got := <-done:
		if got.err == nil {
			t.Fatal("cancelled statement succeeded")
		}
		if got.out.Open {
			assertYugabyteManualStatus(t, got.out.AgentStatus, true, 1)
			_, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "close_session", ID: id})
			mustFor(t)(err)
		} else {
			assertYugabyteManualStatus(t, got.out.AgentStatus, false, 0)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled statement did not return")
	}
	assertYugabyteManualGone(t, f, p, id, pid)
}

func assertYugabyteManualGone(t *testing.T, f *targetFixture, p access.Principal, id string, pid int) {
	t.Helper()
	awaitYugabyteManualGone(t, f, pid)
	if f.svc.Query.HasOwnedAgentSession(t.Context(), p) || f.count(t, "SELECT count(*) FROM edits WHERE id=91502") != 0 {
		t.Fatalf("ended database session %s retained state or exposed a pending row", id)
	}
}

func checkYugabyteManualOtherModes(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	checkNamedReadOnlySession(t, c, id)
	checkAutoCommitSession(t, f, c, "SELECT pg_backend_pid()", false)
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": id, "mode": "native"}, false)), &opened))
	const sql = "SELECT 83 AS native_yugabyte"
	out := readNativeResult(t, c, map[string]any{"session_id": opened.ID, "sql": sql, "confirm_execute": true}, sql)
	if out.Result.RowsReturned != 1 || out.Result.Rows[0][0].Integer != 83 {
		t.Fatalf("native query result: %+v", out.Result)
	}
	callRead(t, c, "close_session", map[string]any{"session_id": opened.ID}, false)
}

func checkYugabyteManualEditor(t *testing.T, dsn string) {
	t.Helper()
	d, err := engine.New("yugabyte")
	mustFor(t)(err)
	mustFor(t)(d.Connect(t.Context(), engine.ConnectionConfig{DSN: dsn}))
	defer func() { _ = d.Close() }()
	editor := d.(transaction.SavepointController)
	mustFor(t)(editor.BeginTx(t.Context()))
	name := transaction.NewSavepointName(1)
	mustFor(t)(editor.Savepoint(t.Context(), name))
	_, err = d.Execute(t.Context(), "INSERT INTO edits VALUES (91506)")
	mustFor(t)(err)
	mustFor(t)(editor.RollbackToSavepoint(t.Context(), name))
	mustFor(t)(editor.Commit(t.Context()))
}

func checkYugabyteManualRecheck(t *testing.T, f *targetFixture) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := stageYugabyteManual(t, f, p)
	pid := yugabyteManualPID(t, f)
	narrow := p
	narrow.Credential.Operations = []string{access.PermConnDML}
	for _, req := range []query.AgentRequest{
		{Operation: "execute_in_session", ID: id, SQL: "UPDATE edits SET id=91505 WHERE id=91502"},
		{Operation: "commit", ID: id},
	} {
		if _, err := f.svc.Query.AgentSession(t.Context(), narrow, req); !errors.Is(err, access.ErrForbidden) {
			t.Fatalf("%s accepted a narrower token: %v", req.Operation, err)
		}
	}
	got, err := f.svc.Query.AgentSession(t.Context(), narrow, query.AgentRequest{Operation: "close_session", ID: id})
	mustFor(t)(err)
	if got.Outcome != "rolled_back" {
		t.Fatalf("narrower token could not clean up: %+v", got)
	}
	assertYugabyteManualGone(t, f, p, id, pid)
}

func checkYugabyteManualPending(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	t.Helper()
	assertYugabyteManualStatus(t, callYugabyteManual(t, c, "execute_in_session", id, "INSERT INTO edits VALUES (91501)").AgentStatus, true, 1)
	read := callYugabyteManual(t, c, "execute_in_session", id, "SELECT id FROM edits WHERE id=91501")
	assertYugabyteManualStatus(t, read.AgentStatus, true, 2)
	if read.Result.RowsReturned != 1 || read.Result.Rows[0][0].Integer != 91501 {
		t.Fatal("the pending row was not visible on the pinned connection")
	}
	checkNativeUncommitted(t, f, false)
	for _, sql := range []string{
		"CREATE TABLE refused (id INT)", "ALTER TABLE edits ADD COLUMN extra INT", "TRUNCATE edits",
		"SELECT id INTO copied FROM edits", "SELECT id FROM edits FOR UPDATE", "SELECT abs(id) FROM edits",
		"COMMIT", "ROLLBACK", "SAVEPOINT one", "SELECT 1; SELECT 2", "SET yb_disable_transactional_writes = on",
	} {
		refuseCall(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": sql}, "unsupported")
	}
	refuseCall(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": "UPDATE edits SET id=2"}, "confirmation_required")
	failure := callRead(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": "INSERT INTO edits VALUES (91503), (91501)"}, true)
	if !strings.Contains(failure, `"code":"statement_error"`) {
		t.Fatalf("expected a target statement error: %s", failure)
	}
	var failed query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(failure), &failed))
	assertYugabyteManualStatus(t, &failed, true, 2)
	list := callRead(t, c, "list_sessions", map[string]any{}, false)
	if !strings.Contains(list, `"pending_statements":2`) || strings.Contains(list, "91501") || strings.Contains(list, "INSERT") {
		t.Fatalf("pending status lost its count or disclosed SQL: %s", list)
	}
}

func checkYugabyteManualLimit(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	t.Helper()
	f.table.exec("UPDATE access_grants SET max_rows=1")
	defer f.table.exec("UPDATE access_grants SET max_rows=10")
	out := callYugabyteManual(t, c, "execute_in_session", id, "SELECT id FROM edits ORDER BY id")
	assertYugabyteManualStatus(t, out.AgentStatus, true, 1)
	if out.Result.RowsReturned != 1 || out.Result.TruncationReason != "max_result_rows" {
		t.Fatalf("manual reads did not respect the row limit: %+v", out.Result)
	}
}

func callYugabyteManual(t *testing.T, c *sdk.ClientSession, operation, id, sql string) query.AgentResult {
	t.Helper()
	args := map[string]any{"session_id": id}
	if sql != "" {
		args["sql"] = sql
	}
	var out query.AgentResult
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, operation, args, false)), &out))
	return out
}

func assertYugabyteManualStatus(t *testing.T, status *query.AgentStatus, open bool, pending int) {
	t.Helper()
	if status == nil || status.Mode != "manual" || status.Open != open || status.Pending != pending {
		t.Fatalf("want manual status, open=%v pending=%d: %+v", open, pending, status)
	}
}

func stageYugabyteManual(t *testing.T, f *targetFixture, p access.Principal) string {
	t.Helper()
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID})
	mustFor(t)(err)
	staged, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: out.ID, SQL: "INSERT INTO edits VALUES (91502)"})
	mustFor(t)(err)
	assertYugabyteManualStatus(t, staged.AgentStatus, true, 1)
	return out.ID
}
