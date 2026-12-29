package services

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/settings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
)

func TestMCPSessions(t *testing.T) {
	for db, deps := range map[string]func(*testing.T) Deps{"sqlite": func(t *testing.T) Deps { return newTestDeps(t) }, "postgres": postgresDeps(t)} {
		t.Run(db, func(t *testing.T) { testSessionTargets(t, deps) })
	}
}

func testSessionTargets(t *testing.T, deps func(*testing.T) Deps) {
	t.Run("postgres", func(t *testing.T) {
		dsn := startTarget(t)
		for _, version := range mcpVersions {
			t.Run(version, func(t *testing.T) {
				f := newTargetFixture(t, deps(t), dsn)
				c := sessionClient(t, f, version)
				checkModes(t, c, f.refs["x"].ConnectionID, postgresModes...)
				checkManualSession(t, f, c, "DROP TABLE edits", true)
				_, err := f.admin.ExecContext(t.Context(), `CREATE OR REPLACE FUNCTION write_edit() RETURNS int LANGUAGE plpgsql AS $$ BEGIN INSERT INTO edits VALUES (4); RETURN 1; END $$`)
				mustFor(t)(err)
				checkProtectedSession(t, f, c, "SELECT pg_backend_pid()", "SELECT set_config('default_transaction_read_only','off',false)", "SELECT pg_advisory_lock(789)", "SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND objid=789")
			})
		}
	})
	t.Run("mysql", func(t *testing.T) {
		container, err := tcmysql.Run(t.Context(), "mysql:8.0.36", testcontainers.WithCmd("--log-bin-trust-function-creators=1"))
		testcontainers.CleanupContainer(t, container)
		mustFor(t)(err)
		dsn, err := container.ConnectionString(t.Context(), "multiStatements=true")
		mustFor(t)(err)
		for _, version := range mcpVersions {
			t.Run(version, func(t *testing.T) {
				f := newActionFixture(t, deps(t), targetCredentials{"mysql", dsn}, "mysql")
				f.useDriver(t, "mysql")
				_, err := f.admin.ExecContext(t.Context(), "ALTER TABLE edits ENGINE=InnoDB")
				mustFor(t)(err)
				c := sessionClient(t, f, version)
				checkModes(t, c, f.refs["x"].ConnectionID, mysqlModes...)
				checkManualSession(t, f, c, "ALTER TABLE edits ADD COLUMN extra int", false)
				checkIndirectWrite(t, f, c)
				_, err = f.admin.ExecContext(t.Context(), `DROP FUNCTION IF EXISTS allow_changes; DROP FUNCTION IF EXISTS write_edit; CREATE FUNCTION allow_changes() RETURNS int BEGIN SET SESSION transaction_read_only=OFF; RETURN 1; END; CREATE FUNCTION write_edit() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO edits VALUES(4); RETURN 1; END`)
				mustFor(t)(err)
				checkProtectedSession(t, f, c, "SELECT CONNECTION_ID()", "SELECT allow_changes()", "SELECT GET_LOCK('read_lock',0)", "SELECT IS_USED_LOCK('read_lock') IS NOT NULL")
				if f.count(t, "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='edits'") != 1 {
					t.Fatal("refused DDL ran")
				}
			})
		}
	})
}

func checkIndirectWrite(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	_, err := f.admin.ExecContext(t.Context(), `DROP TABLE IF EXISTS side_edits; CREATE TABLE side_edits (id int) ENGINE=MyISAM; CREATE TRIGGER log_change AFTER INSERT ON edits FOR EACH ROW INSERT INTO side_edits VALUES(NEW.id)`)
	mustFor(t)(err)
	var session struct {
		ID string `json:"session_id"`
	}
	args := map[string]any{"connection_id": f.refs["x"].ConnectionID, "access": "read_write", "commit_mode": "manual"}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", args, false)), &session))
	callRead(t, c, "execute_in_session", map[string]any{"session_id": session.ID, "sql": "INSERT INTO edits VALUES(17)"}, false)
	id := map[string]any{"session_id": session.ID}
	body := callRead(t, c, "rollback", id, false)
	if !strings.Contains(body, "rolled_back") || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=17") != 0 || f.count(t, "SELECT COUNT(*) FROM side_edits WHERE id=17") != 1 {
		t.Fatal("expected only the transaction to roll back")
	}
	callRead(t, c, "close_session", id, false)
}

func sessionClient(t *testing.T, f *targetFixture, version string) *sdk.ClientSession {
	h, raw := mcpFixture(t, f.delegationFixture, time.Now)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return connectMCP(t, server, raw, version)
}

func checkProtectedSession(t *testing.T, f *targetFixture, c *sdk.ClientSession, identity, setting, lock, observer string) {
	args := map[string]any{"access": "read_only", "connection_id": f.refs["x"].ConnectionID}
	var opened struct {
		ID   string `json:"session_id"`
		Mode string
	}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", args, false)), &opened))
	if opened.Mode != "auto" {
		t.Fatal("default mode is not auto")
	}
	session := map[string]any{"session_id": opened.ID}
	exec := func(sql string, fail bool) string {
		return callRead(t, c, "execute_in_session", map[string]any{"session_id": opened.ID, "sql": sql}, fail)
	}
	pid := func() string {
		var out struct {
			Result struct{ Rows json.RawMessage }
		}
		mustFor(t)(json.Unmarshal([]byte(exec(identity, false)), &out))
		if len(out.Result.Rows) < 5 {
			t.Fatal("missing target identity")
		}
		return string(out.Result.Rows)
	}
	first := pid()
	exec("INSERT INTO edits VALUES (5)", true)
	args["commit_mode"] = "manual"
	callRead(t, c, "open_session", args, true)
	for range 2 {
		exec(setting, false)
		exec("SELECT write_edit()", true)
		exec(lock, false)
		if f.count(t, observer) != 0 || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=4") != 0 {
			t.Fatal("lock or write survived protected read")
		}
		if pid() != first {
			t.Fatal("target connection changed")
		}
	}
	callRead(t, c, "close_session", session, false)
}

func checkAutoSession(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	args := map[string]any{"access": "read_write", "connection_id": f.refs["x"].ConnectionID}
	var opened struct {
		ID   string `json:"session_id"`
		Mode string
	}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", args, false)), &opened))
	if opened.Mode != "auto" {
		t.Fatal("wrong commit mode")
	}
	input := map[string]any{"session_id": opened.ID, "sql": "UPDATE edits SET id=7", "confirm_unsafe": true}
	body := callRead(t, c, "execute_in_session", input, false)
	if !strings.Contains(body, `"open":false`) || !strings.Contains(body, `"rows_affected":1`) || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=7") != 1 {
		t.Fatal("auto-commit was not durable")
	}
	input["sql"] = "SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3"
	f.table.exec("UPDATE access_grants SET max_rows=1,max_bytes=900")
	body = callRead(t, c, "execute_in_session", input, false)
	if len(body) > 900 || !strings.Contains(body, `"rows_returned":1`) || !strings.Contains(body, "max_result_rows") {
		t.Fatal("result bounds not applied")
	}
	f.table.exec("UPDATE access_grants SET max_rows=10,max_bytes=0")
	callRead(t, c, "close_session", map[string]any{"session_id": opened.ID}, false)
}

func checkSessionDeadlines(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	list := func() (time.Time, time.Time) {
		t.Helper()
		var out struct {
			Sessions []struct {
				ID       string    `json:"session_id"`
				Close    time.Time `json:"session_idle_deadline_at"`
				Rollback time.Time `json:"transaction_idle_deadline_at"`
			} `json:"sessions"`
		}
		mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "list_sessions", map[string]any{}, false)), &out))
		if len(out.Sessions) != 1 || out.Sessions[0].ID != id {
			t.Fatalf("unexpected sessions: %+v", out)
		}
		v := out.Sessions[0]
		return v.Close, v.Rollback
	}
	closeAt, rollbackAt := list()
	_, err := f.svc.Settings.UpdateOrg(t.Context(), accountPrincipal(f.ownerA), settings.UpdateOrgInput{
		OrgID:                       f.orgA,
		AgentSessionIdleSeconds:     settings.Patch[int64]{Set: true, Value: new(int64(300))},
		AgentTransactionIdleSeconds: settings.Patch[int64]{Set: true, Value: new(int64(90))},
	})
	mustFor(t)(err)
	closeAfter, rollbackAfter := list()
	if closeAfter.Location() != time.UTC || rollbackAfter.Location() != time.UTC || closeAt.Sub(closeAfter) != 300*time.Second || rollbackAt.Sub(rollbackAfter) != 30*time.Second || closeAfter.Sub(rollbackAfter) != 210*time.Second {
		t.Fatalf("idle deadlines before and after organization override: %v %v -> %v %v", closeAt, rollbackAt, closeAfter, rollbackAfter)
	}
}

func checkManualSession(t *testing.T, f *targetFixture, c *sdk.ClientSession, ddl string, transactionalDDL bool) {
	body := callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "access": "read_write", "commit_mode": "manual"}, false)
	var opened struct {
		ID string `json:"session_id"`
	}
	mustFor(t)(json.Unmarshal([]byte(body), &opened))
	if opened.ID == "" {
		t.Fatal("missing session ID")
	}
	session := map[string]any{"session_id": opened.ID}
	exec := func(sql string, fail bool) string {
		return callRead(t, c, "execute_in_session", map[string]any{"session_id": opened.ID, "sql": sql}, fail)
	}
	for _, end := range []string{"rollback", "commit"} {
		exec("INSERT INTO edits VALUES (91427)", false)
		if end == "rollback" {
			checkSessionDeadlines(t, f, c, opened.ID)
		}
		if !strings.Contains(exec("SELECT id FROM edits", false), "91427") {
			t.Fatal("missing pending edit")
		}
		if !strings.Contains(exec("UPDATE edits SET id=2", true), "confirmation_required") {
			t.Fatal("missing confirmation")
		}
		exec("UPDATE edits SET id=2 WHERE id=91427", false)
		failure := exec("INSERT INTO missing_edits VALUES (3)", true)
		if !strings.Contains(failure, `"pending_statements":3`) || !strings.Contains(failure, `"open":true`) || strings.Contains(failure, "edits") {
			t.Fatalf("unexpected failed statement status: %s", failure)
		}
		exec("COMMIT", true)
		exec("CALL repair()", true)
		exec("EXPLAIN ANALYZE SELECT 1", true)
		exec("SET autocommit=1", true)
		exec("SELECT 1; SELECT 2", true)
		exec(ddl, true)
		if f.count(t, "SELECT COUNT(*) FROM edits") != 0 {
			t.Fatal("premature commit")
		}
		callRead(t, c, end, session, false)
		if got := f.count(t, "SELECT COUNT(*) FROM edits WHERE id=2"); (end == "commit" && got != 1) || (end == "rollback" && got != 0) {
			t.Fatalf("%s: observer saw %d edits", end, got)
		}
	}
	if transactionalDDL {
		exec("CREATE TABLE pending_edits (id int)", false)
		exec("INSERT INTO pending_edits VALUES (1)", false)
		callRead(t, c, "rollback", session, false)
		exec("SELECT * FROM pending_edits", true)
	}
	exec("INSERT INTO edits VALUES (9)", false)
	if !strings.Contains(callRead(t, c, "close_session", session, false), "rolled_back") {
		t.Fatal("missing confirmed cleanup")
	}
	exec("INSERT INTO edits VALUES (5)", true)
	if f.count(t, "SELECT COUNT(*) FROM edits") != 1 {
		t.Fatal("closed session fell back to auto-commit")
	}
	checkAutoSession(t, f, c)
}
