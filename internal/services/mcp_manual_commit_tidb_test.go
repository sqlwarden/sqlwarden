package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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

func TestMCPManualCommitTiDB(t *testing.T) {
	dsn := startAutoCommitTarget(t, "pingcap/tidb:v7.5.1", "4000/tcp", "mysql", "root@tcp(%s)/test", nil)
	t.Run("native_contract", func(t *testing.T) { checkTiDBSavepoints(t, dsn) })
	t.Run("preflight", func(t *testing.T) { checkTiDBManualPreflight(t, dsn) })
	admin, err := sql.Open("mysql", dsn)
	mustFor(t)(err)
	defer func() { _ = admin.Close() }()
	_, err = admin.ExecContext(t.Context(), "CREATE USER 'manual_fixture'@'%' IDENTIFIED BY 'fixture'")
	mustFor(t)(err)
	f := newActionFixtureAs(t, newTestDeps(t), targetCredentials{"tidb", strings.Replace(dsn, "root@", "manual_fixture:fixture@", 1)}, "mysql", dsn)
	f.useDriver(t, "tidb")
	_, err = admin.ExecContext(t.Context(), "GRANT SELECT, INSERT, UPDATE, DELETE ON test.edits TO 'manual_fixture'@'%'")
	mustFor(t)(err)
	_, err = f.admin.ExecContext(t.Context(), "ALTER TABLE edits ADD PRIMARY KEY (id)")
	mustFor(t)(err)
	_, err = f.admin.ExecContext(t.Context(), "INSERT INTO edits VALUES (1)")
	mustFor(t)(err)
	c := sessionClient(t, f, mcpVersions[0])
	t.Run("selectors", func(t *testing.T) { checkTiDBManualSelectors(t, f, c) })
	t.Run("authority", func(t *testing.T) { checkTiDBManualAuthority(t, f) })
	t.Run("visibility", func(t *testing.T) { checkTiDBManualVisibility(t, f, c) })
	t.Run("narrow_token", func(t *testing.T) { checkTiDBManualNarrowToken(t, f) })
	for i, reason := range []string{"revocation", "connection_revocation", "expiry", "grant_recheck", "connection_loss", "cancellation"} {
		t.Run(reason, func(t *testing.T) { checkTiDBManualEnd(t, f, reason, 91600+i) })
	}
	t.Run("write_auto", func(t *testing.T) { checkAutoCommitSession(t, f, c, "SELECT CONNECTION_ID()", false) })
	t.Run("native", func(t *testing.T) { checkTiDBNativeUnchanged(t, f, c) })
	t.Run("editor", func(t *testing.T) { checkTiDBEditorUnchanged(t, f, dsn) })
}

func checkTiDBManualPreflight(t *testing.T, dsn string) {
	t.Helper()
	for _, params := range []string{"", "tidb_txn_mode=%27optimistic%27", "tidb_batch_insert=1", "tidb_disable_txn_auto_retry=0", "autocommit=0"} {
		name := params
		if name == "" {
			name = "default"
		}
		t.Run(name, func(t *testing.T) {
			d, err := engine.New("tidb")
			mustFor(t)(err)
			mustFor(t)(d.Connect(t.Context(), engine.ConnectionConfig{DSN: dsn + "?" + params}))
			defer func() { _ = d.Close() }()
			err = d.(transaction.ManualCommitSession).PinManualCommit(t.Context())
			if (err == nil) != (params == "") {
				t.Fatalf("unexpected preflight result: %v", err)
			}
		})
	}
}

func checkTiDBSavepoints(t *testing.T, dsn string) {
	t.Helper()
	ctx := t.Context()
	must := mustFor(t)
	db, err := sql.Open("mysql", dsn)
	must(err)
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(ctx, "CREATE TABLE manual_probe (id INT PRIMARY KEY)")
	must(err)
	defer func() { _, _ = db.ExecContext(ctx, "DROP TABLE manual_probe") }()
	c, err := db.Conn(ctx)
	must(err)
	defer func() { _ = c.Close() }()
	var version, mode, retry string
	must(c.QueryRowContext(ctx, "SELECT VERSION(), @@tidb_txn_mode, @@tidb_disable_txn_auto_retry").Scan(&version, &mode, &retry))
	t.Logf("VERSION=%s tidb_txn_mode=%s tidb_disable_txn_auto_retry=%s", version, mode, retry)
	tx, err := c.BeginTx(ctx, nil)
	must(err)
	defer func() { _ = tx.Rollback() }()
	var ts string
	must(tx.QueryRowContext(ctx, "SELECT @@tidb_current_ts").Scan(&ts))
	t.Logf("@@tidb_current_ts after BEGIN: %s", ts)
	if ts == "0" || ts == "" {
		t.Fatal("BEGIN did not expose an active transaction timestamp")
	}
	for _, stmt := range []string{"INSERT INTO manual_probe VALUES (1)", "SAVEPOINT probe", "INSERT INTO manual_probe VALUES (2)", "ROLLBACK TO SAVEPOINT probe", "RELEASE SAVEPOINT probe"} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	var count int
	must(tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM manual_probe").Scan(&count))
	if count != 1 {
		t.Fatalf("savepoint rollback left %d rows, want 1", count)
	}
	must(db.QueryRowContext(ctx, "SELECT COUNT(*) FROM manual_probe").Scan(&count))
	if count != 0 {
		t.Fatalf("observer saw %d uncommitted rows", count)
	}
	must(tx.Commit())
	must(db.QueryRowContext(ctx, "SELECT COUNT(*) FROM manual_probe").Scan(&count))
	if count != 1 {
		t.Fatalf("observer saw %d committed rows, want 1", count)
	}
}

func checkTiDBManualSelectors(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	support, _ := listedSupport(t, c, id)
	if support.OpenSession.WriteManual != query.ToolConditional || support.OpenSession.ReadOnly != query.ToolUnavailable ||
		support.OpenSession.WriteAuto != query.ToolSupported || support.ApplyBatch != query.ToolUnavailable {
		t.Fatalf("unexpected discovery: %+v", support)
	}
	refuseLegacyWritableSessions(t, c, id)
	refuseCall(t, c, "open_session", map[string]any{"connection_id": id, "mode": "read_only"}, "unsupported")
	refuseCall(t, c, "open_session", map[string]any{"connection_id": id, "mode": "write_manual", "access": "read_write"}, "invalid_arguments")
}

func checkTiDBManualAuthority(t *testing.T, f *targetFixture) {
	t.Helper()
	in := query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID}
	assertDenied := func(p access.Principal) {
		t.Helper()
		if _, err := f.svc.Query.AgentSession(t.Context(), p, in); !errors.Is(err, access.ErrForbidden) {
			t.Fatalf("writable open was not denied: %v", err)
		}
	}
	for _, p := range []string{access.PermConnDQL, access.PermConnDML} {
		assertDenied(f.delegate(t, access.CredentialOAuthToken, p))
	}
	setNativePolicy(t, f, settings.MCPChanges{ReadOnly: new(true)})
	defer setNativePolicy(t, f, settings.MCPChanges{ReadOnly: new(false)})
	assertDenied(f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute))
}

func checkTiDBManualVisibility(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "write_manual"}, false)), &opened))
	assertTiDBManualStatus(t, &opened, false, 0)
	t.Cleanup(func() {
		_, _ = f.runtime.RevokeConnection(context.Background(), strconv.FormatInt(opened.ConnectionID, 10))
	})
	pid := tiDBManualPID(t, f)
	for _, end := range []string{"rollback", "commit"} {
		checkTiDBManualPending(t, f, c, opened.ID)
		out := callTiDBManual(t, c, end, opened.ID, "")
		assertTiDBManualStatus(t, out.AgentStatus, false, 0)
		want, outcome := 0, "rolled_back"
		if end == "commit" {
			want, outcome = 1, "committed"
		}
		if out.Outcome != outcome || tiDBManualPID(t, f) != pid || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91501") != want ||
			f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91503") != 0 {
			t.Fatalf("unexpected outcome %q, visibility or affinity after %s", out.Outcome, end)
		}
	}
	checkTiDBManualLimits(t, f, c, opened.ID)
	assertTiDBManualStatus(t, callTiDBManual(t, c, "execute_in_session", opened.ID, "DELETE FROM edits WHERE id=91501").AgentStatus, true, 3)
	closed := callTiDBManual(t, c, "close_session", opened.ID, "")
	if closed.Outcome != "rolled_back" || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91501") != 1 {
		t.Fatalf("close did not roll back: %+v", closed)
	}
	awaitTiDBManualGone(t, f, pid)
}

func checkTiDBManualLimits(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	t.Helper()
	f.table.exec("UPDATE access_grants SET max_rows=1")
	defer f.table.exec("UPDATE access_grants SET max_rows=10,max_bytes=0")
	out := callTiDBManual(t, c, "execute_in_session", id, "SELECT id FROM edits ORDER BY id")
	assertTiDBManualStatus(t, out.AgentStatus, true, 1)
	if out.Result.RowsReturned != 1 || out.Result.TruncationReason != "max_result_rows" {
		t.Fatalf("manual reads did not respect the row limit: %+v", out.Result)
	}
	f.table.exec("UPDATE access_grants SET max_rows=10,max_bytes=1500")
	out = callTiDBManual(t, c, "execute_in_session", id, "SELECT '"+strings.Repeat("a", 1000)+"' AS label FROM edits ORDER BY id")
	assertTiDBManualStatus(t, out.AgentStatus, true, 2)
	if out.Result.RowsReturned != 1 || out.Result.TruncationReason != "max_result_bytes" {
		t.Fatalf("manual reads did not respect the byte limit: %+v", out.Result)
	}
}

func checkTiDBManualPending(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	t.Helper()
	assertTiDBManualStatus(t, callTiDBManual(t, c, "execute_in_session", id, "INSERT INTO edits VALUES (91500)").AgentStatus, true, 1)
	assertTiDBManualStatus(t, callTiDBManual(t, c, "execute_in_session", id, "UPDATE edits SET id=91501 WHERE id=91500").AgentStatus, true, 2)
	read := callTiDBManual(t, c, "execute_in_session", id, "SELECT id FROM edits WHERE id=91501")
	assertTiDBManualStatus(t, read.AgentStatus, true, 3)
	if read.Result.RowsReturned != 1 || read.Result.Rows[0][0].Integer != 91501 || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91501") != 0 {
		t.Fatal("pending row was not visible only on the pinned target")
	}
	for _, sql := range []string{
		"CREATE TABLE refused (id INT)", "ALTER TABLE edits ADD COLUMN extra INT", "TRUNCATE TABLE edits",
		"SELECT id FROM edits FOR UPDATE", "SELECT abs(id) FROM edits", "INSERT INTO edits SELECT 12", "REPLACE INTO edits VALUES (1)",
		"COMMIT", "ROLLBACK", "SAVEPOINT one", "SELECT 1; SELECT 2", "SET autocommit = 1",
	} {
		refuseCall(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": sql}, "unsupported")
	}
	refuseCall(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": "DELETE FROM edits"}, "confirmation_required")
	failure := callRead(t, c, "execute_in_session", map[string]any{"session_id": id, "sql": "INSERT INTO edits VALUES (91503), (91501)"}, true)
	if !strings.Contains(failure, `"code":"statement_error"`) {
		t.Fatalf("expected a target statement error: %s", failure)
	}
	var failed query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(failure), &failed))
	assertTiDBManualStatus(t, &failed, true, 3)
	list := callRead(t, c, "list_sessions", map[string]any{}, false)
	if !strings.Contains(list, `"pending_statements":3`) || strings.Contains(list, "91501") || strings.Contains(list, "INSERT") {
		t.Fatalf("pending status lost its count or disclosed SQL: %s", list)
	}
}

func checkTiDBManualNarrowToken(t *testing.T, f *targetFixture) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	const row = 91502
	id, pid := stageTiDBManual(t, f, p, row)
	narrow := p
	narrow.Credential.Operations = []string{access.PermConnDML}
	for _, in := range []query.AgentRequest{
		{Operation: "execute_in_session", ID: id, SQL: "UPDATE edits SET id=91505 WHERE id=91502"},
		{Operation: "commit", ID: id},
	} {
		if _, err := f.svc.Query.AgentSession(t.Context(), narrow, in); !errors.Is(err, access.ErrForbidden) {
			t.Fatalf("%s was not denied with a narrower token: %v", in.Operation, err)
		}
	}
	out, err := f.svc.Query.AgentSession(t.Context(), narrow, query.AgentRequest{Operation: "close_session", ID: id})
	mustFor(t)(err)
	if out.Outcome != "rolled_back" {
		t.Fatalf("narrower token could not close with rollback: %+v", out)
	}
	assertTiDBManualGone(t, f, p, pid, row)
}

func checkTiDBManualEnd(t *testing.T, f *targetFixture, reason string, row int) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	grant := p.Credential.GrantID
	original := f.table.get(grant)
	defer f.grants.change(grant, func(g *access.Grant) { *g = original })
	if reason == "expiry" {
		f.grants.change(grant, func(g *access.Grant) { g.ExpiresAt = time.Now().Add(3 * time.Second) })
	}
	id, pid := stageTiDBManual(t, f, p, row)
	switch reason {
	case "revocation":
		n, err := f.runtime.RevokeGrant(t.Context(), grant)
		mustFor(t)(err)
		if n != 1 {
			t.Fatalf("revoked %d database sessions, want 1", n)
		}
	case "connection_revocation":
		n, err := f.runtime.RevokeConnection(t.Context(), strconv.FormatInt(f.refs["x"].ConnectionID, 10))
		mustFor(t)(err)
		if n != 1 {
			t.Fatalf("revoked %d database sessions, want 1", n)
		}
	case "grant_recheck":
		f.grants.change(grant, func(g *access.Grant) { g.Operations = []string{access.PermConnDQL} })
		_, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "commit", ID: id})
		if !errors.Is(err, access.ErrForbidden) && !errors.Is(err, access.ErrNotFound) {
			t.Fatalf("commit after loss of permission: %v", err)
		}
	case "connection_loss":
		_, err := f.admin.ExecContext(t.Context(), fmt.Sprintf("KILL TIDB CONNECTION %d", pid))
		mustFor(t)(err)
		awaitTiDBManualGone(t, f, pid)
		out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "commit", ID: id})
		assertTiDBManualUnknown(t, out, err)
	case "cancellation":
		checkTiDBManualCancel(t, f, p, id, pid)
	}
	assertTiDBManualGone(t, f, p, pid, row)
}

func checkTiDBManualCancel(t *testing.T, f *targetFixture, p access.Principal, id string, pid int) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	gate, err := f.admin.BeginTx(t.Context(), nil)
	mustFor(t)(err)
	defer func() { _ = gate.Rollback() }()
	_, err = gate.ExecContext(t.Context(), "UPDATE edits SET id=91504 WHERE id=1")
	mustFor(t)(err)
	const update = "UPDATE edits SET id=91505 WHERE id=1"
	type reply struct {
		out query.AgentResult
		err error
	}
	done := make(chan reply, 1)
	go func() {
		out, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: update})
		done <- reply{out, err}
	}()
	awaitTiDBFixture(t, func() bool {
		return f.count(t, "SELECT COUNT(*) FROM information_schema.processlist WHERE id=? AND info=?", pid, update) == 1
	}, "target did not start the blocked update")
	cancel()
	select {
	case got := <-done:
		assertTiDBManualUnknown(t, got.out, got.err)
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled update did not return")
	}
	mustFor(t)(gate.Rollback())
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id IN (91504, 91505)") != 0 {
		t.Fatal("cancellation changed committed data")
	}
}

func assertTiDBManualUnknown(t *testing.T, out query.AgentResult, err error) {
	t.Helper()
	if !errors.Is(err, query.ErrAgentUnknown) || out.Outcome != "unknown" {
		t.Fatalf("wanted closed database session with unknown outcome: %+v, %v", out, err)
	}
	assertTiDBManualStatus(t, out.AgentStatus, false, 0)
}

func stageTiDBManual(t *testing.T, f *targetFixture, p access.Principal, row int) (string, int) {
	t.Helper()
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID})
	mustFor(t)(err)
	t.Cleanup(func() { _, _ = f.runtime.RevokeGrant(context.Background(), p.Credential.GrantID) })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	staged, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: out.ID, SQL: fmt.Sprintf("INSERT INTO edits VALUES (%d)", row)})
	if err != nil {
		t.Fatalf("could not stage fixture row %d: %v", row, err)
	}
	assertTiDBManualStatus(t, staged.AgentStatus, true, 1)
	return out.ID, tiDBManualPID(t, f)
}

func tiDBManualPID(t *testing.T, f *targetFixture) int {
	t.Helper()
	var n, pid int
	mustFor(t)(f.admin.QueryRowContext(t.Context(), "SELECT COUNT(*), COALESCE(MIN(id),0) FROM information_schema.processlist WHERE user='manual_fixture'").Scan(&n, &pid))
	if n != 1 || pid <= 0 {
		t.Fatalf("found %d fixture backends, want one (id=%d)", n, pid)
	}
	return pid
}

func awaitTiDBManualGone(t *testing.T, f *targetFixture, pid int) {
	t.Helper()
	awaitTiDBFixture(t, func() bool {
		return f.count(t, "SELECT COUNT(*) FROM information_schema.processlist WHERE id=?", pid) == 0
	}, "target did not discard the physical connection")
}

func awaitTiDBFixture(t *testing.T, ready func() bool, fail string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal(fail)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func assertTiDBManualGone(t *testing.T, f *targetFixture, p access.Principal, pid, row int) {
	t.Helper()
	awaitTiDBManualGone(t, f, pid)
	if f.svc.Query.HasOwnedAgentSession(t.Context(), p) || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=?", row) != 0 {
		t.Fatal("ended database session retained state or exposed a pending row")
	}
}

func callTiDBManual(t *testing.T, c *sdk.ClientSession, op, id, sql string) query.AgentResult {
	t.Helper()
	args := map[string]any{"session_id": id}
	if sql != "" {
		args["sql"] = sql
	}
	res, err := c.CallTool(t.Context(), &sdk.CallToolParams{Name: op, Arguments: args})
	mustFor(t)(err)
	body := res.Content[0].(*sdk.TextContent).Text
	if res.IsError {
		t.Fatalf("%s failed: %s", op, body)
	}
	var out query.AgentResult
	mustFor(t)(json.Unmarshal([]byte(body), &out))
	return out
}

func assertTiDBManualStatus(t *testing.T, s *query.AgentStatus, open bool, pending int) {
	t.Helper()
	if s == nil || s.Access != "read_write" || s.Mode != "manual" || s.Open != open || s.Pending != pending {
		t.Fatalf("want manual status, open=%v pending=%d: %+v", open, pending, s)
	}
}

func checkTiDBEditorUnchanged(t *testing.T, f *targetFixture, dsn string) {
	t.Helper()
	ctx := t.Context()
	must := mustFor(t)
	d, err := engine.New("tidb")
	must(err)
	must(d.Connect(ctx, engine.ConnectionConfig{DSN: dsn}))
	defer func() { _ = d.Close() }()
	tx := d.(transaction.SavepointController)
	must(tx.BeginTx(ctx))
	name := transaction.NewSavepointName(0)
	must(tx.Savepoint(ctx, name))
	_, err = d.Execute(ctx, "INSERT INTO edits VALUES (91506)")
	must(err)
	must(tx.RollbackToSavepoint(ctx, name))
	_, err = d.Execute(ctx, "INSERT INTO edits VALUES (91507)")
	must(err)
	must(tx.Commit(ctx))
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91506") != 0 || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91507") != 1 {
		t.Fatal("editor savepoint or commit changed")
	}
}

func checkTiDBNativeUnchanged(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	var open query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "native"}, false)), &open))
	const sql = "SELECT CONNECTION_ID()"
	out := readNativeResult(t, c, map[string]any{"session_id": open.ID, "sql": sql, "confirm_execute": true}, sql)
	if out.Result.RowsReturned != 1 || out.Result.Rows[0][0].Integer <= 0 {
		t.Fatalf("native result: %+v", out.Result)
	}
	callRead(t, c, "close_session", map[string]any{"session_id": open.ID}, false)
}
