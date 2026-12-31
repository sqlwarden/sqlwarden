//go:build integration

package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"
)

func TestMCPNativeOracle(t *testing.T) {
	dsn, endpoint := startMCPOracle(t)
	observer, err := sql.Open("oracle", (&url.URL{Scheme: "oracle", User: url.UserPassword("sys", "warden_sys"), Host: endpoint, Path: "/FREEPDB1", RawQuery: url.Values{"DBA PRIVILEGE": {"SYSDBA"}}.Encode()}).String())
	mustFor(t)(err)
	t.Cleanup(func() { _ = observer.Close() })
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"oracle", dsn}, "oracle")
	f.table.exec("UPDATE connections SET driver='oracle'")
	var version string
	mustFor(t)(observer.QueryRowContext(t.Context(), "SELECT banner_full FROM v$version").Scan(&version))
	t.Logf("Target Oracle: %s", version)
	c := sessionClient(t, f, mcpVersions[0])
	if slices.Contains(toolNames(t, c), "execute_native") {
		t.Fatal("native tool listed without opt-in")
	}
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	t.Run("discovery and enforcement", func(t *testing.T) { checkNativeOracleDiscovery(t, f, c, observer) })
	t.Run("one statement, exact SQL and commit visibility", func(t *testing.T) { checkNativeOracleStatements(t, f, c, observer) })
	t.Run("limits and errors", func(t *testing.T) { checkNativeOracleLimits(t, f, c, observer) })
	t.Run("cancellation", func(t *testing.T) { checkNativeOracleCancel(t, f, observer) })
	t.Run("manual preflight and legacy refusal", func(t *testing.T) { checkOracleManagedManualPreflight(t, f, c) })
	t.Run("managed modes", func(t *testing.T) { checkNativeOracleManaged(t, f, c, observer) })
	t.Run("managed manual transaction", func(t *testing.T) { checkOracleManagedManual(t, f, c, observer) })
	t.Run("managed manual cancellation", func(t *testing.T) { checkOracleManualCancel(t, f, observer) })
	t.Run("managed manual revocation", func(t *testing.T) { checkOracleManualRevoke(t, f, observer) })
	t.Run("editor manual transaction", func(t *testing.T) { checkNativeOracleEditor(t, f, observer) })
}

func TestMCPNativeSSHOracle(t *testing.T) {
	dsn, endpoint := startMCPOracle(t)
	observer, err := sql.Open("oracle", (&url.URL{Scheme: "oracle", User: url.UserPassword("sys", "warden_sys"), Host: endpoint, Path: "/FREEPDB1", RawQuery: url.Values{"DBA PRIVILEGE": {"SYSDBA"}}.Encode()}).String())
	mustFor(t)(err)
	t.Cleanup(func() { _ = observer.Close() })
	f, bastion := nativeSSHTarget(t, "oracle", "oracle", dsn)
	var version string
	mustFor(t)(observer.QueryRowContext(t.Context(), "SELECT banner_full FROM v$version").Scan(&version))
	t.Logf("Target Oracle: %s", version)
	c := sessionClient(t, f, mcpVersions[0])
	checkNativeOracleDiscovery(t, f, c, observer)
	if bastion.forwarded.Load() != 0 {
		t.Fatal("unsupported Oracle persistent open reached the database")
	}
	checkNativeOracleStatements(t, f, c, observer)
	checkNativeOracleLimits(t, f, c, observer)
	bastion.await(t, 0)
	checkNativeOracleCancel(t, f, observer)
	bastion.await(t, 0)
}

func checkNativeOracleDiscovery(t *testing.T, f *targetFixture, c *sdk.ClientSession, observer *sql.DB) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	support, _ := listedSupport(t, c, id)
	if support.ExecuteNative != query.ToolConditional || support.OpenSession.Native != query.ToolUnavailable {
		t.Fatalf("Oracle native support: %+v", support)
	}
	names := toolNames(t, c)
	if !slices.Contains(names, "execute_native") || !slices.Contains(names, "open_session") {
		t.Fatalf("expected one-shot native and managed session tools: %v", names)
	}
	refuseCall(t, c, "open_session", map[string]any{"connection_id": id, "mode": "native"}, "native_unavailable")
	sc := execution.Scope{OrgID: "1", WorkspaceID: "1", AccountID: "1", ConnectionID: "1", GrantID: "test"}
	_, err := f.runtime.Open(t.Context(), execution.OpenRequest{Scope: sc, Ephemeral: true, AgentNative: true, AgentEnded: func(bool, bool, string) {}})
	if !errors.Is(err, transaction.ErrNativeStatement) {
		t.Fatalf("runtime admitted Oracle persistent native: %v", err)
	}
	awaitOracleCount(t, observer, "SELECT COUNT(*) FROM v$session WHERE username='WARDEN'", 1)
}

func checkNativeOracleStatements(t *testing.T, f *targetFixture, c *sdk.ClientSession, observer *sql.DB) {
	t.Helper()
	const write = "iNsErT /* native_oracle_exact */ INTO edits VALUES (7)"
	const exact = "SELECT NVL(SUM(executions), 0) FROM v$sql WHERE sql_text=:1 AND parsing_schema_name='WARDEN'"
	readNativeResult(t, c, nativeOneShot(f, "CREATE TABLE native_edits (id NUMBER)"), "create table")
	const merge = "MERGE INTO native_edits dst USING (SELECT 19 AS id FROM DUAL) src ON (dst.id = src.id) WHEN NOT MATCHED THEN INSERT (id) VALUES (src.id)"
	readNativeResult(t, c, nativeOneShot(f, merge), "merge")
	if f.count(t, "SELECT COUNT(*) FROM native_edits WHERE id=19") != 1 {
		t.Fatal("Oracle did not commit MERGE to the table created by a previous call")
	}
	out := readNativeResult(t, c, nativeOneShot(f, write), "single insert")
	if out.Outcome != "completed" || out.Result.RowsAffected == nil || *out.Result.RowsAffected != 1 {
		t.Fatalf("native insert: %+v", out)
	}
	awaitOracleCount(t, observer, exact, 1, write)
	for _, statement := range []string{"INSERT INTO edits VALUES (8); INSERT INTO edits VALUES (9)", "INSERT INTO edits VALUES (8);"} {
		refuseCall(t, c, "execute_native", nativeOneShot(f, statement), "native_unavailable")
	}
	if got := f.count(t, "SELECT COUNT(*) FROM edits WHERE id=7"); got != 1 || f.count(t, "SELECT COUNT(*) FROM edits") != 1 {
		t.Fatalf("observer could not see exactly one committed insert: %d", got)
	}
	const identity = "SELECT SYS_CONTEXT('USERENV','SID') FROM DUAL"
	for range 2 {
		q := readNativeResult(t, c, nativeOneShot(f, identity), identity)
		sid := q.Result.Rows[0][0].Text
		if sid == "" {
			t.Fatal("target did not return the database session id")
		}
		awaitOracleCount(t, observer, "SELECT COUNT(*) FROM v$session WHERE sid=TO_NUMBER(:1)", 0, sid)
		t.Logf("disposable Oracle session %s ended", sid)
	}
}

func checkNativeOracleLimits(t *testing.T, f *targetFixture, c *sdk.ClientSession, observer *sql.DB) {
	t.Helper()
	checkNativeMissingColumn(t, f, c)
	f.table.exec("UPDATE access_grants SET max_rows=1")
	defer f.table.exec("UPDATE access_grants SET max_rows=10,max_bytes=0")
	const rows = "SELECT 1 FROM DUAL UNION ALL SELECT 2 FROM DUAL"
	out := readNativeResult(t, c, nativeOneShot(f, rows), rows)
	if out.Result.RowsReturned != 1 || out.Result.TruncationReason != "max_result_rows" {
		t.Fatalf("incorrect result limit: %+v", out.Result)
	}
	f.table.exec("UPDATE access_grants SET max_bytes=512")
	refuseCall(t, c, "execute_native", nativeOneShot(f, "SELECT RPAD('x', 4000, 'x') FROM DUAL"), "result_too_large")
	awaitOracleCount(t, observer, "SELECT COUNT(*) FROM v$session WHERE username='WARDEN'", 1)
}

func checkNativeOracleCancel(t *testing.T, f *targetFixture, observer *sql.DB) {
	t.Helper()
	_, err := f.admin.ExecContext(t.Context(), "INSERT INTO edits VALUES (70)")
	mustFor(t)(err)
	tx, err := f.admin.BeginTx(t.Context(), nil)
	mustFor(t)(err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(t.Context(), "UPDATE edits SET id=70 WHERE id=70")
	mustFor(t)(err)
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const write = "UPDATE /* native_oracle_cancel */ edits SET id=71 WHERE id=70"
	done := make(chan error, 1)
	go func() {
		out, err := f.svc.Query.ExecuteNative(ctx, p, query.NativeInput{ConnectionID: f.refs["x"].ConnectionID, SQL: write, ConfirmExecute: true})
		if out.Outcome != "unknown" {
			err = errors.New("interrupted write did not return unknown outcome")
		}
		done <- err
	}()
	awaitOracleCount(t, observer, "SELECT COUNT(*) FROM v$session s JOIN v$sql q ON q.sql_id=s.sql_id AND q.child_number=s.sql_child_number WHERE s.username='WARDEN' AND q.sql_text=:1 AND s.blocking_session IS NOT NULL", 1, write)
	cancel()
	awaitNativeUnknown(t, done)
	// A busy Oracle server can keep a session record until its lock wait ends.
	mustFor(t)(tx.Rollback())
	awaitOracleCount(t, observer, "SELECT COUNT(*) FROM v$session WHERE username='WARDEN'", 1)
	if n := f.count(t, "SELECT COUNT(*) FROM edits WHERE id IN (70, 71)"); n != 1 {
		t.Fatalf("unexpected state after cancellation: %d rows", n)
	}
	t.Logf("cancel returned unknown; observer saw the update committed: %t", f.count(t, "SELECT COUNT(*) FROM edits WHERE id=71") == 1)
}

func checkNativeOracleManaged(t *testing.T, f *targetFixture, c *sdk.ClientSession, observer *sql.DB) {
	t.Helper()
	_, err := observer.ExecContext(t.Context(), "GRANT SELECT ON SYS.V_$LOCK TO warden")
	mustFor(t)(err)
	id := f.refs["x"].ConnectionID
	for _, mode := range []string{"read_only", "write_auto"} {
		var opened query.AgentStatus
		mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": id, "mode": mode}, false)), &opened))
		args := map[string]any{"session_id": opened.ID, "sql": "SELECT COUNT(*) FROM edits"}
		callRead(t, c, "execute_in_session", args, false)
		args["confirm_execute"] = true
		refuseCall(t, c, "execute_native", args, "unsupported")
		callRead(t, c, "close_session", map[string]any{"session_id": opened.ID}, false)
	}
	awaitOracleCount(t, observer, "SELECT COUNT(*) FROM v$session WHERE username='WARDEN'", 1)
}

func checkOracleManagedManualPreflight(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	support, _ := listedSupport(t, c, id)
	if support.OpenSession.WriteManual != query.ToolConditional {
		t.Fatalf("expected conditional manual transaction: %+v", support.OpenSession)
	}
	body := callRead(t, c, "open_session", map[string]any{"connection_id": id, "mode": "write_manual"}, true)
	if !strings.Contains(body, `"code":"unsupported"`) || strings.Contains(body, "V_$LOCK") || strings.Contains(body, "session_id") {
		t.Fatalf("expected a safe preflight refusal: %s", body)
	}
	refuseCall(t, c, "open_session", map[string]any{"connection_id": id, "access": "read_write", "commit_mode": "manual"}, "unsupported")
}

func checkNativeOracleEditor(t *testing.T, f *targetFixture, observer *sql.DB) {
	t.Helper()
	ctx, who, ref := t.Context(), accountPrincipal(f.alice), f.refs["x"]
	sess, err := f.svc.Query.Connect(ctx, who, ref)
	mustFor(t)(err)
	defer func() { _ = f.svc.Query.Disconnect(ctx, who, query.DisconnectInput{Ref: ref, ID: sess.ID}) }()
	_, err = f.svc.Query.SetTransactionMode(ctx, who, query.SetTransactionModeInput{Ref: ref, ID: sess.ID, Mode: "manual"})
	mustFor(t)(err)
	out, err := f.svc.Query.Execute(ctx, who, query.ExecuteInput{Ref: ref, SessionID: sess.ID, SQL: "INSERT INTO edits VALUES (12);"})
	mustFor(t)(err)
	if !out.Transaction.Open || out.Transaction.PendingStatements != 1 || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=12") != 0 {
		t.Fatal("editor did not retain the uncommitted write in its transaction")
	}
	status, err := f.svc.Query.Commit(ctx, who, query.CommitInput{Ref: ref, ID: sess.ID})
	mustFor(t)(err)
	if status.Open || status.PendingStatements != 0 || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=12") != 1 {
		t.Fatal("editor commit did not reach the observer or clear transaction status")
	}

	out, err = f.svc.Query.Execute(ctx, who, query.ExecuteInput{Ref: ref, SessionID: sess.ID, SQL: "INSERT INTO edits VALUES (13)"})
	mustFor(t)(err)
	if !out.Transaction.Open || out.Transaction.PendingStatements != 1 {
		t.Fatal("editor could not reuse the database session after commit")
	}
	status, err = f.svc.Query.Rollback(ctx, who, query.RollbackInput{Ref: ref, ID: sess.ID})
	mustFor(t)(err)
	if status.Open || status.PendingStatements != 0 || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=13") != 0 {
		t.Fatal("editor rollback did not discard the change or clear transaction status")
	}

	out, err = f.svc.Query.Execute(ctx, who, query.ExecuteInput{Ref: ref, SessionID: sess.ID, SQL: "INSERT INTO edits VALUES (14)"})
	mustFor(t)(err)
	if !out.Transaction.Open || out.Transaction.PendingStatements != 1 {
		t.Fatal("editor could not reuse the database session after rollback")
	}
	mustFor(t)(f.svc.Query.Disconnect(ctx, who, query.DisconnectInput{Ref: ref, ID: sess.ID}))
	awaitOracleCount(t, observer, "SELECT COUNT(*) FROM v$session WHERE username='WARDEN'", 1)
	if f.count(t, "SELECT COUNT(*) FROM edits WHERE id=14") != 0 {
		t.Fatal("editor disconnect did not discard the change")
	}
}

func awaitOracleCount(t *testing.T, observer *sql.DB, statement string, want int, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for {
		var got int
		mustFor(t)(observer.QueryRowContext(ctx, statement, args...).Scan(&got))
		if got == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("Oracle observer saw %d, want %d: %s", got, want, statement)
		case <-ticker.C:
		}
	}
}
