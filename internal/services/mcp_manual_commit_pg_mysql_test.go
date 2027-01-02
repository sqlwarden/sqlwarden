package services

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/query"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
)

func TestMCPManualCommitPostgres(t *testing.T) {
	dsn := startTarget(t)
	t.Run("refusal", func(t *testing.T) {
		readOnlyDSN := dsn + "&default_transaction_read_only=on"
		f := newActionFixtureAs(t, newTestDeps(t), targetCredentials{"postgres", readOnlyDSN}, "pgx", dsn)
		checkManualPreflightRefusal(t, f)
		checkEditorReadOnlyTransaction(t, "postgres", readOnlyDSN)
	})
	t.Run("persistent", func(t *testing.T) {
		f := newTargetFixture(t, newTestDeps(t), dsn)
		c := sessionClient(t, f, mcpVersions[0])
		checkNamedManualPersistence(t, f, c, "SELECT pg_backend_pid()")
		checkNamedManualDDL(t, f, c, true)
		checkLegacyWritableAuthority(t, f)
		checkEditorManualTransaction(t, f, "postgres", dsn)
	})
}

func TestMCPManualCommitMySQL(t *testing.T) {
	container, err := tcmysql.Run(t.Context(), "mysql:8.0.36")
	testcontainers.CleanupContainer(t, container)
	mustFor(t)(err)
	dsn, err := container.ConnectionString(t.Context(), "multiStatements=true")
	mustFor(t)(err)
	t.Run("refusal", func(t *testing.T) {
		readOnlyDSN := dsn + "&transaction_read_only=1"
		f := newActionFixtureAs(t, newTestDeps(t), targetCredentials{"mysql", readOnlyDSN}, "mysql", dsn)
		f.useDriver(t, "mysql")
		checkManualPreflightRefusal(t, f)
		checkEditorReadOnlyTransaction(t, "mysql", readOnlyDSN)
	})
	t.Run("persistent", func(t *testing.T) {
		f := newActionFixture(t, newTestDeps(t), targetCredentials{"mysql", dsn}, "mysql")
		f.useDriver(t, "mysql")
		_, err := f.admin.ExecContext(t.Context(), "ALTER TABLE edits ENGINE=InnoDB")
		mustFor(t)(err)
		c := sessionClient(t, f, mcpVersions[0])
		checkNamedManualPersistence(t, f, c, "SELECT CONNECTION_ID()")
		checkNamedManualDDL(t, f, c, false)
		checkLegacyWritableAuthority(t, f)
		checkEditorManualTransaction(t, f, "mysql", dsn)
	})
}

func checkManualPreflightRefusal(t *testing.T, f *targetFixture) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := f.refs["x"].ConnectionID
	in := query.AgentRequest{Operation: "open_session", ConnectionID: id, SessionMode: "write_manual"}
	out, err := f.svc.Query.AgentSession(t.Context(), p, in)
	if !errors.Is(err, query.ErrManualCommitUnsupported) || out.AgentStatus != nil {
		t.Fatalf("named manual open: %+v, error %v", out, err)
	}
	listed, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "list_sessions"})
	mustFor(t)(err)
	if listed.Sessions == nil || len(*listed.Sessions) != 0 {
		t.Fatalf("refused open exposed a database session: %+v", listed.Sessions)
	}
	// The earlier form does not run the named preflight.
	in.SessionMode, in.Access, in.Mode = "", "read_write", "manual"
	legacy, err := f.svc.Query.AgentSession(t.Context(), p, in)
	mustFor(t)(err)
	_, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "close_session", ID: legacy.ID})
	mustFor(t)(err)
}

func checkNamedManualPersistence(t *testing.T, f *targetFixture, c *sdk.ClientSession, identity string) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	support, _ := listedSupport(t, c, id)
	if support.OpenSession.WriteManual != query.ToolConditional {
		t.Fatalf("named manual discovery: %+v", support.OpenSession)
	}
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": id, "mode": "write_manual"}, false)), &opened))
	if opened.ID == "" || opened.Mode != "manual" || opened.Open || opened.Pending != 0 {
		t.Fatalf("unexpected status after preflight: %+v", opened)
	}
	call := func(tool, sql string, fail bool) string {
		t.Helper()
		in := map[string]any{"session_id": opened.ID}
		if sql != "" {
			in["sql"] = sql
		}
		return callRead(t, c, tool, in, fail)
	}
	backend := func() string {
		t.Helper()
		var out query.AgentResult
		mustFor(t)(json.Unmarshal([]byte(call("execute_in_session", identity, false)), &out))
		if out.Result == nil || out.Result.RowsReturned != 1 {
			t.Fatalf("missing physical connection identity: %+v", out.Result)
		}
		rows, err := json.Marshal(out.Result.Rows)
		mustFor(t)(err)
		return string(rows)
	}
	first := backend()
	for _, end := range []string{"rollback", "commit"} {
		call("execute_in_session", "INSERT INTO edits VALUES (91371)", false)
		failure := call("execute_in_session", "INSERT INTO missing_edits VALUES (91372)", true)
		if !strings.Contains(failure, `"open":true`) {
			t.Fatalf("statement failure ended the transaction: %s", failure)
		}
		if out := call("execute_in_session", "SELECT id FROM edits", false); !strings.Contains(out, "91371") {
			t.Fatalf("session cannot see its pending edit: %s", out)
		}
		if got := f.count(t, "SELECT count(*) FROM edits WHERE id=91371"); got != 0 || backend() != first {
			t.Fatalf("before %s: observer count %d or changed target connection", end, got)
		}
		var status query.AgentStatus
		mustFor(t)(json.Unmarshal([]byte(call(end, "", false)), &status))
		want := 0
		if end == "commit" {
			want = 1
		}
		if got := f.count(t, "SELECT count(*) FROM edits WHERE id=91371"); got != want || backend() != first || status.Open || status.Pending != 0 {
			t.Fatalf("after %s: observer count %d (want %d), status %+v", end, got, want, status)
		}
	}
	call("close_session", "", false)
}

func checkNamedManualDDL(t *testing.T, f *targetFixture, c *sdk.ClientSession, transactionalDDL bool) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": id, "mode": "write_manual"}, false)), &opened))
	args := map[string]any{"session_id": opened.ID, "sql": "CREATE TABLE pending_edits (id int)"}
	if transactionalDDL {
		callRead(t, c, "execute_in_session", args, false)
		callRead(t, c, "rollback", map[string]any{"session_id": opened.ID}, false)
	} else {
		refuseCall(t, c, "execute_in_session", args, "unsupported")
	}
	if got := f.count(t, "SELECT count(*) FROM information_schema.tables WHERE table_name='pending_edits'"); got != 0 {
		t.Fatalf("observer found %d pending tables", got)
	}
	callRead(t, c, "close_session", map[string]any{"session_id": opened.ID}, false)
}

func checkLegacyWritableAuthority(t *testing.T, f *targetFixture) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	for _, permission := range []string{access.PermConnDML, access.PermConnDDL} {
		p := f.delegate(t, access.CredentialOAuthToken, permission)
		for _, mode := range []string{"auto", "manual"} {
			out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", ConnectionID: id, Access: "read_write", Mode: mode})
			mustFor(t)(err)
			checkLegacyWritableStatement(t, f, p, out.ID, permission, mode)
			_, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "close_session", ID: out.ID})
			mustFor(t)(err)
		}
		in := query.AgentRequest{Operation: "open_session", ConnectionID: id, SessionMode: "write_manual"}
		if _, err := f.svc.Query.AgentSession(t.Context(), p, in); !errors.Is(err, access.ErrForbidden) {
			t.Fatalf("named manual open with only %s: %v", permission, err)
		}
	}
}

func checkLegacyWritableStatement(t *testing.T, f *targetFixture, p access.Principal, id, permission, mode string) {
	t.Helper()
	switch {
	case permission == access.PermConnDML && mode == "manual":
		_, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (91375)"})
		mustFor(t)(err)
		_, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "rollback", ID: id})
		mustFor(t)(err)
		if f.count(t, "SELECT count(*) FROM edits WHERE id=91375") != 0 {
			t.Fatal("legacy rollback did not discard the edit")
		}
	case permission == access.PermConnDDL && mode == "auto":
		_, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "CREATE TABLE legacy_edits (id int)"})
		mustFor(t)(err)
		_, err = f.admin.ExecContext(t.Context(), "DROP TABLE legacy_edits")
		mustFor(t)(err)
	}
}

func checkEditorReadOnlyTransaction(t *testing.T, driver, dsn string) {
	t.Helper()
	d, err := engine.New(driver)
	mustFor(t)(err)
	mustFor(t)(d.Connect(t.Context(), engine.ConnectionConfig{DSN: dsn}))
	t.Cleanup(func() { _ = d.Close() })
	tx := d.(transaction.SavepointController)
	mustFor(t)(tx.BeginTx(t.Context()))
	_, err = d.Query(t.Context(), "SELECT 1")
	mustFor(t)(err)
	mustFor(t)(tx.Rollback(t.Context()))
}

func checkEditorManualTransaction(t *testing.T, f *targetFixture, driver, dsn string) {
	t.Helper()
	d, err := engine.New(driver)
	mustFor(t)(err)
	mustFor(t)(d.Connect(t.Context(), engine.ConnectionConfig{DSN: dsn}))
	t.Cleanup(func() { _ = d.Close() })
	tx := d.(transaction.SavepointController)
	mustFor(t)(tx.BeginTx(t.Context()))
	_, err = d.Execute(t.Context(), "INSERT INTO edits VALUES (91373)")
	mustFor(t)(err)
	name := transaction.NewSavepointName(1)
	mustFor(t)(tx.Savepoint(t.Context(), name))
	_, err = d.Execute(t.Context(), "INSERT INTO edits VALUES (91374)")
	mustFor(t)(err)
	mustFor(t)(tx.RollbackToSavepoint(t.Context(), name))
	if f.count(t, "SELECT count(*) FROM edits WHERE id IN (91373, 91374)") != 0 {
		t.Fatal("observer saw the editor's pending work")
	}
	mustFor(t)(tx.Commit(t.Context()))
	if f.count(t, "SELECT count(*) FROM edits WHERE id=91373") != 1 || f.count(t, "SELECT count(*) FROM edits WHERE id=91374") != 0 {
		t.Fatal("editor commit or savepoint recovery failed")
	}
}
