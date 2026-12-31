package services

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"

	"github.com/moby/moby/api/types/container"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/testcontainers/testcontainers-go"
	tccockroachdb "github.com/testcontainers/testcontainers-go/modules/cockroachdb"
	tcmariadb "github.com/testcontainers/testcontainers-go/modules/mariadb"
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

func TestMCPSessionsSQLite(t *testing.T) {
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newSQLiteFixture(t, newTestDeps(t))
			c := sessionClient(t, f, version)
			checkNamedReadOnlySession(t, c, f.refs["x"].ConnectionID)
			checkSQLiteSession(t, f, c)
		})
	}
}

func newSQLiteFixture(t *testing.T, deps Deps) *targetFixture {
	f := newActionFixture(t, deps, targetCredentials{"sqlite", filepath.Join(t.TempDir(), "target.db")}, "sqlite")
	f.useDriver(t, "sqlite")
	return f
}

func startMariaDB(t *testing.T) string {
	t.Helper()
	container, err := tcmariadb.Run(t.Context(), "mariadb:11.4")
	testcontainers.CleanupContainer(t, container)
	mustFor(t)(err)
	dsn, err := container.ConnectionString(t.Context(), "multiStatements=true")
	mustFor(t)(err)
	return dsn
}

func newMariaDBFixture(t *testing.T, dsn string) *targetFixture {
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"mariadb", dsn}, "mysql")
	f.useDriver(t, "mariadb")
	return f
}

func TestMCPSessionsMariaDB(t *testing.T) {
	dsn := startMariaDB(t)
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newMariaDBFixture(t, dsn)
			c := sessionClient(t, f, version)
			checkNamedReadOnlySession(t, c, f.refs["x"].ConnectionID)
			checkMariaDBSession(t, f, c)
		})
	}
}

func checkMariaDBSession(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	id := f.refs["x"].ConnectionID
	checkModes(t, c, id, "single_read", "plain_explain", "auto_commit_dml", "auto_commit_ddl", "may_require_confirmation", "read_only_session")
	refuseLegacyWritableSessions(t, c, id)
	_, err := f.admin.ExecContext(t.Context(), `DROP FUNCTION IF EXISTS allow_changes; DROP FUNCTION IF EXISTS write_edit; CREATE FUNCTION allow_changes() RETURNS int BEGIN SET SESSION tx_read_only=OFF; RETURN 1; END; CREATE FUNCTION write_edit() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO edits VALUES(4); RETURN 1; END`)
	mustFor(t)(err)
	checkProtectedSession(t, f, c, "SELECT CONNECTION_ID()", "SELECT allow_changes()", "SELECT GET_LOCK('read_lock',0)", "SELECT IS_USED_LOCK('read_lock') IS NOT NULL")
	checkReadOnlyTarget(t, f, c, func() { f.awaitMySQL(t, "", 0) })
}

// checkReadOnlyTarget covers a target with write_edit() that supports only
// protected sessions. ended waits until the target has no other session.
func checkReadOnlyTarget(t *testing.T, f *targetFixture, c *sdk.ClientSession, ended func()) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": id, "access": "read_only"}, false)), &opened))
	session := map[string]any{"session_id": opened.ID}
	statement := func(sql string) map[string]any { return map[string]any{"session_id": opened.ID, "sql": sql} }
	for sql, code := range map[string]string{
		"INSERT INTO edits VALUES (5)": "not_available", "CREATE TABLE other (id int)": "not_available",
		"EXPLAIN SELECT 1": "unsupported", "SHOW TABLES": "unsupported", "SELECT id FROM edits FOR UPDATE": "unsupported",
		"BEGIN": "unsupported", "SELECT 1; SELECT 2": "unsupported", "SELECT write_edit()": "failed",
	} {
		refuseCall(t, c, "execute_in_session", statement(sql), code)
	}
	for _, end := range []string{"commit", "rollback"} {
		refuseCall(t, c, end, session, "failed")
	}
	f.table.exec("UPDATE access_grants SET max_rows=1,max_bytes=900")
	body := callRead(t, c, "execute_in_session", statement("SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3"), false)
	if len(body) > 900 || !strings.Contains(body, `"rows_returned":1`) || !strings.Contains(body, "max_result_rows") || !strings.Contains(body, `"open":false`) {
		t.Fatalf("result bounds not applied: %s", body)
	}
	f.table.exec("UPDATE access_grants SET max_rows=10,max_bytes=0")
	if body := callRead(t, c, "close_session", session, false); !strings.Contains(body, `"outcome":"closed"`) {
		t.Fatal("close not confirmed")
	}
	refuseCall(t, c, "execute_in_session", statement("SELECT 1"), "not_available")
	ended()
	if f.count(t, "SELECT COUNT(*) FROM edits") != 0 {
		t.Fatal("a refused statement changed the table")
	}
	// One-action tools keep their own protection and never join a session.
	callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": "SELECT 1"}, false)
	callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": "SELECT write_edit()"}, true)
	checkApply(t, c, changeArgs(id, false, "INSERT INTO edits VALUES (1)"), "applied", "", 0, 1)
	checkApply(t, c, changeArgs(id, false, "INSERT INTO edits VALUES (2)", "INSERT INTO edits VALUES (3)"), "not_started", "unsupported_change", 0)
}

func startCockroachDB(t *testing.T) string {
	t.Helper()
	target, err := tccockroachdb.Run(t.Context(), "cockroachdb/cockroach:v25.4.24@sha256:8c9855c1309f65b588ba12c7cc20323f3f34d53a7048763da4d27efc20ffb32d",
		tccockroachdb.WithInsecure(),
		tccockroachdb.WithStoreSize("640MiB"),
		testcontainers.WithCmdArgs("--cache=128MiB", "--max-sql-memory=128MiB"),
		testcontainers.WithHostConfigModifier(func(c *container.HostConfig) { c.Memory = 2 << 30 }))
	testcontainers.CleanupContainer(t, target)
	mustFor(t)(err)
	dsn, err := target.ConnectionString(t.Context())
	mustFor(t)(err)
	return dsn
}

func newCockroachDBFixture(t *testing.T, dsn string) *targetFixture {
	db, err := sql.Open("pgx", dsn)
	mustFor(t)(err)
	// The function of an earlier fixture would keep its table.
	_, err = db.ExecContext(t.Context(), "DROP FUNCTION IF EXISTS write_edit")
	mustFor(t)(err)
	mustFor(t)(db.Close())
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"cockroachdb", dsn}, "pgx")
	f.useDriver(t, "cockroachdb")
	_, err = f.admin.ExecContext(t.Context(), "CREATE FUNCTION write_edit() RETURNS INT LANGUAGE SQL AS $$ INSERT INTO edits VALUES (4); SELECT 1 $$")
	mustFor(t)(err)
	return f
}

// awaitCockroachDB waits until condition matches want sessions besides the observer.
func (f *targetFixture) awaitCockroachDB(t *testing.T, condition string, want int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for f.count(t, "SELECT count(*) FROM [SHOW CLUSTER SESSIONS] WHERE session_id <> current_setting('session_id') "+condition) != want {
		if time.Now().After(deadline) {
			t.Fatalf("expected %d other CockroachDB sessions", want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestMCPSessionsCockroachDB(t *testing.T) {
	dsn := startCockroachDB(t)
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newCockroachDBFixture(t, dsn)
			c := sessionClient(t, f, version)
			id := f.refs["x"].ConnectionID
			checkNamedReadOnlySession(t, c, id)
			checkModes(t, c, id, "single_read", "plain_explain", "auto_commit_dml", "auto_commit_ddl", "may_require_confirmation", "read_only_session")
			refuseLegacyWritableSessions(t, c, id)
			checkProtectedSession(t, f, c, "SELECT current_setting('session_id')", "SELECT set_config('application_name','agent',false)", "SELECT pg_try_advisory_lock(789)", "SELECT (NOT pg_try_advisory_lock(789))::INT8")
			checkCommittedReads(t, f, c)
			checkReadOnlyTarget(t, f, c, func() { f.awaitCockroachDB(t, "", 0) })
		})
	}
}

// checkCommittedReads reads the same rows again after each change from outside,
// and checks what protects the read.
func checkCommittedReads(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "access": "read_only"}, false)), &opened))
	read := map[string]any{"session_id": opened.ID, "sql": "SELECT current_setting('transaction_read_only'), current_setting('autocommit_before_ddl'), count(*) FROM edits"}
	for want := range int64(3) {
		var out, list query.AgentResult
		mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "execute_in_session", read, false)), &out))
		row := out.Result.Rows[0]
		if out.ID != opened.ID || out.Open || out.Pending != 0 || row[0].Text != "on" || row[1].Text != "off" || row[2].Integer != want {
			t.Fatalf("read %d: %+v %+v", want, out.AgentStatus, row)
		}
		mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "list_sessions", map[string]any{}, false)), &list))
		if len(*list.Sessions) != 1 || (*list.Sessions)[0].ID != opened.ID || (*list.Sessions)[0].SessionIdleDeadlineAt.IsZero() || !(*list.Sessions)[0].TransactionIdleDeadlineAt.IsZero() {
			t.Fatalf("listed %+v", *list.Sessions)
		}
		_, err := f.admin.ExecContext(t.Context(), "INSERT INTO edits VALUES (1)")
		mustFor(t)(err)
	}
	callRead(t, c, "close_session", map[string]any{"session_id": opened.ID}, false)
	_, err := f.admin.ExecContext(t.Context(), "DELETE FROM edits WHERE true")
	mustFor(t)(err)
}

func refuseCall(t *testing.T, c *sdk.ClientSession, name string, args map[string]any, code string) {
	t.Helper()
	if body := callRead(t, c, name, args, true); !strings.Contains(body, `"code":"`+code+`"`) || strings.Contains(body, "edits") {
		t.Fatalf("%s: unexpected refusal %s", name, body)
	}
}

func checkNamedReadOnlySession(t *testing.T, c *sdk.ClientSession, id int64) {
	t.Helper()
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": id, "mode": "read_only"}, false)), &opened))
	if opened.ID == "" || opened.Access != "read_only" || opened.Mode != "auto" || opened.Open {
		t.Fatalf("opened %+v", opened)
	}
	callRead(t, c, "execute_in_session", map[string]any{"session_id": opened.ID, "sql": "SELECT id FROM edits"}, false)
	args := map[string]any{"session_id": opened.ID}
	refuseCall(t, c, "commit", args, "unsupported")
	refuseCall(t, c, "rollback", args, "unsupported")
	callRead(t, c, "close_session", args, false)
}

func refuseWritableSessions(t *testing.T, c *sdk.ClientSession, id int64) {
	t.Helper()
	refuseCall(t, c, "open_session", map[string]any{"connection_id": id, "mode": "write_manual"}, "unsupported")
	refuseLegacyWritableSessions(t, c, id)
}

func refuseLegacyWritableSessions(t *testing.T, c *sdk.ClientSession, id int64) {
	t.Helper()
	for _, mode := range []map[string]any{
		{"access": "read_write"},
		{"access": "read_write", "commit_mode": "auto"},
		{"access": "read_write", "commit_mode": "manual"},
		{"access": "read_only", "commit_mode": "manual"},
	} {
		mode["connection_id"] = id
		refuseCall(t, c, "open_session", mode, "unsupported")
	}
}

func checkSQLiteSession(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	id := f.refs["x"].ConnectionID
	checkModes(t, c, id, "single_read", "plain_explain", "auto_commit_dml", "auto_commit_ddl", "may_require_confirmation", "read_only_session", "atomic_batch_eligible")
	refuse := func(name string, args map[string]any, code string) {
		t.Helper()
		refuseCall(t, c, name, args, code)
	}
	refuseWritableSessions(t, c, id)
	var opened query.AgentStatus
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": id, "access": "read_only"}, false)), &opened))
	if opened.ID == "" || opened.Access != "read_only" || opened.Mode != "auto" || opened.Open {
		t.Fatalf("opened %+v", opened)
	}
	session := map[string]any{"session_id": opened.ID}
	statement := func(sql string) map[string]any { return map[string]any{"session_id": opened.ID, "sql": sql} }
	for want := range 3 {
		var out query.AgentResult
		mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "execute_in_session", statement("SELECT query_only, (SELECT count(*) FROM edits) FROM pragma_query_only"), false)), &out))
		if out.ID != opened.ID || out.Open || out.Pending != 0 || out.Result.RowsReturned != 1 || out.Result.Rows[0][0].Integer != 1 || out.Result.Rows[0][1].Integer != int64(want) {
			t.Fatalf("read %d: %+v", want, out.AgentStatus)
		}
		for sql, code := range map[string]string{
			"INSERT INTO edits VALUES (5)": "not_available", "CREATE TABLE other (id int)": "not_available", "EXPLAIN SELECT 1": "not_available",
			"PRAGMA user_version": "not_available", "BEGIN": "not_available", "SELECT 1; SELECT 2": "unsupported",
			"SELECT * FROM pragma_optimize(65538)": "failed",
		} {
			refuse("execute_in_session", statement(sql), code)
		}
		for _, end := range []string{"commit", "rollback"} {
			refuse(end, session, "failed")
		}
		var list query.AgentResult
		mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "list_sessions", map[string]any{}, false)), &list))
		if len(*list.Sessions) != 1 || (*list.Sessions)[0].ID != opened.ID || (*list.Sessions)[0].SessionIdleDeadlineAt.IsZero() || !(*list.Sessions)[0].TransactionIdleDeadlineAt.IsZero() {
			t.Fatalf("listed %+v", *list.Sessions)
		}
		_, err := f.admin.ExecContext(t.Context(), "INSERT INTO edits VALUES (1)")
		mustFor(t)(err)
	}
	if f.count(t, "SELECT count(*) FROM edits") != 3 || f.count(t, "SELECT count(*) FROM sqlite_master WHERE name IN ('other','sqlite_stat1')") != 0 {
		t.Fatal("a refused statement changed the file")
	}
	if body := callRead(t, c, "close_session", session, false); !strings.Contains(body, `"outcome":"closed"`) {
		t.Fatal("close not confirmed")
	}
	refuse("execute_in_session", statement("SELECT 1"), "not_available")
	// One-action tools keep their own protection and never join a session.
	callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": "SELECT 1"}, false)
	checkApply(t, c, changeArgs(id, false, "INSERT INTO edits VALUES (1)"), "applied", "", 0, 1)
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
