package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	mysqlconfig "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
)

func TestMCPNativeMySQL(t *testing.T) {
	target, err := tcmysql.Run(t.Context(), "mysql:8.0.36")
	testcontainers.CleanupContainer(t, target)
	mustFor(t)(err)
	dsn, err := target.ConnectionString(t.Context(), "multiStatements=true")
	mustFor(t)(err)
	f := nativeTarget(t, "mysql", "mysql", dsn)
	c, _ := checkNativeTarget(t, f, "EXPLAIN ANALYZE SELECT id FROM edits", "actual time", "SELECT CONNECTION_ID()")
	checkNativeMySQLAdmission(t, f, c, 1064)
	f.awaitMySQL(t, "", 0)
	checkNativeMySQLRows(t, f, c)
	checkNativeMySQLStatementErrors(t, f, c, true)
	checkNativeMySQLCancellation(t, f)
	checkNativeMySQLInterrupted(t, f, true)
}

func TestMCPNativeMariaDB(t *testing.T) {
	f := nativeTarget(t, "mariadb", "mysql", startMariaDB(t))
	c, _ := checkNativeTarget(t, f, "SELECT 47 AS native_mariadb", "native_mariadb", "SELECT CONNECTION_ID()")
	checkNativeMySQLAdmission(t, f, c, 1064,
		"INSERT INTO edits VALUES (50) RETURNING id",
		"ANALYZE SELECT id FROM edits",
		"CREATE SEQUENCE native_ids",
		"SELECT NEXT VALUE FOR native_ids",
	)
	checkNativeMySQLStatementErrors(t, f, c, true)
	checkNativeMySQLCancellation(t, f)
	checkNativeMySQLInterrupted(t, f, true)
}

func TestMCPNativeTiDB(t *testing.T) {
	dsn := startAutoCommitTarget(t, "pingcap/tidb:v7.5.1", "4000/tcp", "mysql", "root@tcp(%s)/test", nil)
	f := nativeTarget(t, "tidb", "mysql", dsn)
	c, _ := checkNativeTarget(t, f, "EXPLAIN ANALYZE SELECT id FROM edits", "execution info", "SELECT CONNECTION_ID()")
	checkNativeMySQLAdmission(t, f, c, 8115, "ADMIN SHOW DDL", "TRACE SELECT id FROM edits")
	checkNativeMySQLStatementErrors(t, f, c, false)
	checkNativeMySQLCancellation(t, f)
}

func TestMCPNativeCockroachDB(t *testing.T) {
	f := nativeTarget(t, "cockroachdb", "pgx", startCockroachDB(t))
	c, _ := checkNativeTarget(t, f, "EXPLAIN ANALYZE SELECT id FROM edits", "execution time", "SELECT current_setting('session_id')", true)
	assertNativeSyntaxError(t, c, nativeOneShot(f, "SELECT 1; SELECT 2"), "prepared statement had 2 statements")
	checkNativeCockroachDialect(t, f, c)
	f.awaitCockroachDB(t, "", 0)
}

func TestMCPNativeYugabyteDB(t *testing.T) {
	dsn := startAutoCommitTarget(t, "yugabytedb/yugabyte:2024.2.11.0-b36", "5433/tcp", "pgx", "postgres://yugabyte:yugabyte@%s/yugabyte?sslmode=disable", []string{"bin/yugabyted", "start", "--background=false"})
	f := nativeTarget(t, "yugabyte", "pgx", dsn)
	c, pinned := checkNativeTarget(t, f, "EXPLAIN ANALYZE SELECT id FROM edits", "Execution Time", "SELECT pg_backend_pid()")
	assertNativeSyntaxError(t, c, nativeOneShot(f, "SELECT 1; SELECT 2"), "multiple")
	awaitNativeYSQLBackend(t, f, pinned.Integer)
	out := readNativeResult(t, c, nativeOneShot(f, "SELECT pg_backend_pid()"), "SELECT pg_backend_pid()")
	awaitNativeYSQLBackend(t, f, out.Result.Rows[0][0].Integer)
}

func checkNativeMySQLAdmission(t *testing.T, f *targetFixture, c *sdk.ClientSession, parseCode uint16, dialect ...string) {
	t.Helper()
	const script = "SELECT 1; SELECT 2"
	// The parser gate and the target's binary prepare must each refuse a script.
	stmt, err := f.admin.PrepareContext(t.Context(), script)
	if stmt != nil {
		_ = stmt.Close()
	}
	var target *mysqlconfig.MySQLError
	if !errors.As(err, &target) || target.Number != parseCode {
		t.Fatalf("binary prepare of two SELECTs did not return target error %d: %v", parseCode, err)
	}
	refuseCall(t, c, "execute_native", nativeOneShot(f, script), "native_unavailable")
	for _, sql := range dialect {
		refuseCall(t, c, "execute_native", nativeOneShot(f, sql), "native_unavailable")
		verifyNativeMySQLDialect(t, f, sql)
	}
}

func verifyNativeMySQLDialect(t *testing.T, f *targetFixture, sql string) {
	t.Helper()
	stmt, err := f.admin.PrepareContext(t.Context(), sql)
	if err != nil {
		t.Fatalf("binary prepare of %q: %v", sql, err)
	}
	defer func() { mustFor(t)(stmt.Close()) }()
	rows, err := stmt.QueryContext(t.Context())
	if err != nil {
		t.Fatalf("binary execute of %q: %v", sql, err)
	}
	mustFor(t)(rows.Close())
	t.Logf("Target accepted %s; native admission refused it", sql)
}

func checkNativeCockroachDialect(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	run := func(sql string) query.AgentResult {
		return readNativeResult(t, c, nativeOneShot(f, sql), sql)
	}
	run("CREATE TABLE native_dialect (id INT PRIMARY KEY)")
	run("UPSERT INTO native_dialect VALUES (47)")
	show := run("SHOW CREATE TABLE native_dialect")
	if show.Result.RowsReturned != 1 {
		t.Fatalf("SHOW CREATE TABLE did not return a row: %+v", show.Result)
	}
	read := run("SELECT id FROM native_dialect AS OF SYSTEM TIME '-1us'")
	if read.Result.RowsReturned != 1 || read.Result.Rows[0][0].Integer != 47 {
		t.Fatalf("time-travel read did not return the upsert: %+v", read.Result)
	}
}

func nativeTarget(t *testing.T, engineID, driver, dsn string) *targetFixture {
	t.Helper()
	f := newActionFixture(t, newTestDeps(t), targetCredentials{engineID, dsn}, driver)
	f.useDriver(t, engineID)
	logNativeVersion(t, f, engineID)
	setNativePolicy(t, f, settings.MCPChanges{NativeExecution: new(true)})
	return f
}

func logNativeVersion(t *testing.T, f *targetFixture, engineID string) {
	t.Helper()
	var version string
	mustFor(t)(f.admin.QueryRowContext(t.Context(), "SELECT VERSION()").Scan(&version))
	t.Logf("Target %s: %s", engineID, version)
}

func nativeOneShot(f *targetFixture, statement string) map[string]any {
	return map[string]any{"connection_id": f.refs["x"].ConnectionID, "sql": statement, "confirm_execute": true}
}

func checkNativeTarget(t *testing.T, f *targetFixture, statement, wantOutput, identity string, observerMayWait ...bool) (*sdk.ClientSession, result.Value) {
	t.Helper()
	c := sessionClient(t, f, mcpVersions[0])
	support, _ := listedSupport(t, c, f.refs["x"].ConnectionID)
	if support.ExecuteNative != query.ToolConditional || support.OpenSession.Native != query.ToolConditional {
		t.Fatalf("native support: %+v", support)
	}
	if body := callRead(t, c, "execute_native", nativeOneShot(f, statement), false); !strings.Contains(body, wantOutput) {
		t.Fatalf("missing native output: %s", body)
	}
	callRead(t, c, "execute_native", nativeOneShot(f, "INSERT INTO edits VALUES (1)"), false)
	checkNativeMissingColumn(t, f, c)
	if f.count(t, "SELECT count(*) FROM edits") != 1 {
		t.Fatal("one-shot insert was not committed")
	}
	first := readNativeResult(t, c, nativeOneShot(f, identity), identity).Result.Rows[0][0]
	second := readNativeResult(t, c, nativeOneShot(f, identity), identity).Result.Rows[0][0]
	if reflect.DeepEqual(first, second) {
		t.Fatalf("one-shot calls reused backend %v", first)
	}
	return c, checkNativeTransactions(t, f, c, identity, len(observerMayWait) > 0 && observerMayWait[0])
}

func awaitNativeYSQLBackend(t *testing.T, f *targetFixture, pid int64) {
	t.Helper()
	if pid <= 0 {
		t.Fatalf("invalid backend PID %d", pid)
	}
	deadline := time.Now().Add(10 * time.Second)
	for f.count(t, "SELECT count(*) FROM pg_stat_activity WHERE pid=$1", pid) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("target did not close backend %d", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func checkNativeTransactions(t *testing.T, f *targetFixture, c *sdk.ClientSession, identity string, observerMayWait bool) result.Value {
	t.Helper()
	var opened query.AgentStatus
	open := map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "native"}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", open, false)), &opened))
	exec := func(statement string) query.AgentResult {
		args := map[string]any{"session_id": opened.ID, "sql": statement, "confirm_execute": true}
		return readNativeResult(t, c, args, statement)
	}
	before := exec(identity).Result.Rows[0][0]
	exec("BEGIN")
	exec("INSERT INTO edits VALUES (2)")
	checkNativeUncommitted(t, f, observerMayWait)
	exec("COMMIT")
	if f.count(t, "SELECT count(*) FROM edits WHERE id=2") != 1 {
		t.Fatal("commit did not reach the observer")
	}
	exec("BEGIN")
	exec("INSERT INTO edits VALUES (3)")
	exec("ROLLBACK")
	if after := exec(identity).Result.Rows[0][0]; !reflect.DeepEqual(before, after) {
		t.Fatalf("target session changed: %v -> %v", before, after)
	}
	exec("BEGIN")
	exec("INSERT INTO edits VALUES (4)")
	if body := callRead(t, c, "close_session", map[string]any{"session_id": opened.ID}, false); !strings.Contains(body, `"outcome":"closed"`) || strings.Contains(body, "rolled_back") {
		t.Fatalf("unexpected close result: %s", body)
	}
	if f.count(t, "SELECT count(*) FROM edits") != 2 {
		t.Fatal("an insert survived rollback or disconnect")
	}
	return before
}

func checkNativeUncommitted(t *testing.T, f *targetFixture, mayWait bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	observer, err := f.admin.Conn(ctx)
	mustFor(t)(err)
	defer func() { _ = observer.Close() }()
	if mayWait {
		// A CockroachDB observer can wait on an uncommitted write intent.
		_, err = observer.ExecContext(ctx, "SET lock_timeout = '1s'")
		mustFor(t)(err)
		defer func() { _, _ = observer.ExecContext(ctx, "RESET lock_timeout") }()
	}
	var count int
	err = observer.QueryRowContext(ctx, "SELECT count(*) FROM edits").Scan(&count)
	var target *pgconn.PgError
	if mayWait && errors.As(err, &target) && target.Code == "55P03" {
		return
	}
	mustFor(t)(err)
	if count != 1 {
		t.Fatal("uncommitted insert reached the observer")
	}
}

func readNativeResult(t *testing.T, c *sdk.ClientSession, args map[string]any, statement string) query.AgentResult {
	t.Helper()
	res, err := c.CallTool(t.Context(), &sdk.CallToolParams{Name: "execute_native", Arguments: args})
	mustFor(t)(err)
	if len(res.Content) == 0 {
		t.Fatalf("%s returned no result", statement)
	}
	body := res.Content[0].(*sdk.TextContent).Text
	if res.IsError {
		t.Fatalf("%s failed: %s", statement, body)
	}
	var out query.AgentResult
	mustFor(t)(json.Unmarshal([]byte(body), &out))
	return out
}

func checkNativeMySQLRows(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	f.table.exec("UPDATE access_grants SET max_rows=1")
	const selectRows = "SELECT 1 UNION ALL SELECT 2"
	rows := readNativeResult(t, c, nativeOneShot(f, selectRows), selectRows).Result
	if rows.RowsReturned != 1 || rows.TruncationReason != "max_result_rows" {
		t.Fatalf("result limits: %+v", rows)
	}
	f.awaitMySQL(t, "", 0)
}

func checkNativeMySQLStatementErrors(t *testing.T, f *targetFixture, c *sdk.ClientSession, routines bool) {
	t.Helper()
	for _, sql := range []string{
		"CREATE TABLE native_parent (id INT PRIMARY KEY)",
		"CREATE TABLE native_child (id INT PRIMARY KEY, parent_id INT, label VARCHAR(4), " +
			"CONSTRAINT native_fk FOREIGN KEY (parent_id) REFERENCES native_parent(id), " +
			"CONSTRAINT native_positive CHECK (id > 0))",
	} {
		_, err := f.admin.ExecContext(t.Context(), sql)
		mustFor(t)(err)
	}
	assertMySQLNativeError(t, c, nativeOneShot(f, "CREATE TABLE native_child (id INT)"), "already exists")
	if routines {
		_, err := f.admin.ExecContext(t.Context(), "CREATE PROCEDURE native_report_error() BEGIN SELECT 1 UNION ALL SELECT 2; "+
			"SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'native fixture reported an error'; END")
		mustFor(t)(err)
	}
	checkNativeMySQLPendingWrites(t, f, c, routines)
	f.awaitMySQL(t, "", 0)
}

func checkNativeMySQLPendingWrites(t *testing.T, f *targetFixture, c *sdk.ClientSession, routines bool) {
	t.Helper()
	var opened query.AgentStatus
	open := map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "native"}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", open, false)), &opened))
	args := func(sql string) map[string]any {
		return map[string]any{"session_id": opened.ID, "sql": sql, "confirm_execute": true}
	}
	run := func(sql string) query.AgentResult {
		return readNativeResult(t, c, args(sql), sql)
	}
	const identity = "SELECT CONNECTION_ID()"
	before := run(identity).Result.Rows[0][0]
	run("BEGIN")
	run("INSERT INTO edits VALUES (41)")
	assertMySQLNativeError(t, c, args("INSERT INTO native_child VALUES (1, 999, 'ok')"), "foreign key constraint")
	assertMySQLNativeError(t, c, args("INSERT INTO native_child VALUES (1, NULL, 'too long')"), "data too long")
	if routines {
		assertMySQLNativeError(t, c, args("INSERT INTO native_child VALUES (-1, NULL, 'ok')"), "native_positive")
		assertMySQLNativeError(t, c, args("CALL native_report_error()"), "native fixture reported an error")
	}
	if after := run(identity).Result.Rows[0][0]; !reflect.DeepEqual(before, after) {
		t.Fatalf("statement errors changed the target connection: %v -> %v", before, after)
	}
	const pending = "SELECT COUNT(*) FROM edits WHERE id=41"
	if run(pending).Result.Rows[0][0].Integer != 1 || f.count(t, pending) != 0 {
		t.Fatal("the prior write did not stay pending after the statement errors")
	}
	run("COMMIT")
	if f.count(t, pending) != 1 {
		t.Fatal("the prior write was not visible after explicit commit")
	}
	callRead(t, c, "close_session", map[string]any{"session_id": opened.ID}, false)
}

func assertMySQLNativeError(t *testing.T, c *sdk.ClientSession, args map[string]any, want string) {
	t.Helper()
	body := callRead(t, c, "execute_native", args, true)
	var problem struct{ Code, Message string }
	mustFor(t)(json.Unmarshal([]byte(body), &problem))
	if problem.Code != "statement_error" || !strings.Contains(strings.ToLower(problem.Message), want) {
		t.Fatalf("want actionable target diagnostic containing %q, got %s", want, body)
	}
}

func checkNativeMySQLCancellation(t *testing.T, f *targetFixture) {
	t.Helper()
	checkNativeMySQLInterrupted(t, f, false)
}

func checkNativeMySQLInterrupted(t *testing.T, f *targetFixture, byServer bool) {
	t.Helper()
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	open := query.AgentRequest{Operation: "open_session", ConnectionID: f.refs["x"].ConnectionID, SessionMode: "native"}
	session, err := f.svc.Query.AgentSession(t.Context(), p, open)
	mustFor(t)(err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const running = "AND INFO LIKE '%native_mysql_cancel%'"
	done := startNativeCall(ctx, f, p, session.ID, "SELECT id FROM edits WHERE id = 1 AND SLEEP(8) = 0 /* native_mysql_cancel */")
	f.awaitMySQL(t, running, 1)
	if byServer {
		pid := f.count(t, "SELECT ID FROM information_schema.processlist WHERE DB=DATABASE() AND ID<>CONNECTION_ID() "+running)
		_, err := f.admin.ExecContext(t.Context(), fmt.Sprintf("KILL QUERY %d", pid))
		mustFor(t)(err)
	} else {
		cancel()
	}
	awaitNativeUnknown(t, done)
	f.awaitMySQL(t, "", 0)
	assertNativeGone(t, f, p, session.ID)
}
