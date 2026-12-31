package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/query"
	"github.com/testcontainers/testcontainers-go"
	tcmssql "github.com/testcontainers/testcontainers-go/modules/mssql"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestMCPAutoCommitSQLite(t *testing.T) {
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newSQLiteFixture(t, newTestDeps(t))
			c := sessionClient(t, f, version)
			checkAutoCommitSession(t, f, c, "SELECT id FROM edits", false)
			checkSQLiteAutoCommitPin(t, f, c)
		})
	}
}

func TestMCPAutoCommitPostgres(t *testing.T) {
	checkAutoCommitTarget(t, "postgres", "pgx", startTarget(t), "SELECT pg_backend_pid()", true, mysqlOrPostgresLocks{
		take: "SELECT pg_advisory_lock(187)", count: "SELECT count(*) FROM pg_locks WHERE locktype='advisory'",
	})
}

func TestMCPAutoCommitMySQL(t *testing.T) {
	target, err := tcmysql.Run(t.Context(), "mysql:8.0.36")
	testcontainers.CleanupContainer(t, target)
	mustFor(t)(err)
	dsn, err := target.ConnectionString(t.Context())
	mustFor(t)(err)
	checkAutoCommitTarget(t, "mysql", "mysql", dsn, "SELECT CONNECTION_ID()", true, namedAutoCommitLock)
}

func TestMCPAutoCommitMariaDB(t *testing.T) {
	checkAutoCommitTarget(t, "mariadb", "mysql", startMariaDB(t), "SELECT CONNECTION_ID()", false, namedAutoCommitLock)
}

func TestMCPAutoCommitCockroachDB(t *testing.T) {
	checkAutoCommitTarget(t, "cockroachdb", "pgx", startCockroachDB(t), "SELECT current_setting('session_id')", false)
}

func TestMCPAutoCommitYugabyteDB(t *testing.T) {
	dsn := startAutoCommitTarget(t, "yugabytedb/yugabyte:2024.2.11.0-b36", "5433/tcp", "pgx", "postgres://yugabyte:yugabyte@%s/yugabyte?sslmode=disable", []string{"bin/yugabyted", "start", "--background=false"})
	checkAutoCommitTarget(t, "yugabyte", "pgx", dsn, "SELECT pg_backend_pid()", false)
}

func TestMCPAutoCommitTiDB(t *testing.T) {
	dsn := startAutoCommitTarget(t, "pingcap/tidb:v7.5.1", "4000/tcp", "mysql", "root@tcp(%s)/test", nil)
	checkAutoCommitTarget(t, "tidb", "mysql", dsn, "SELECT CONNECTION_ID()", false, namedAutoCommitLock)
}

func TestMCPAutoCommitSQLServer(t *testing.T) {
	target, err := tcmssql.Run(t.Context(), "mcr.microsoft.com/mssql/server:2022-latest", tcmssql.WithAcceptEULA(), tcmssql.WithPassword("Warden!Test123"), testcontainers.WithEnv(map[string]string{"MSSQL_MEMORY_LIMIT_MB": "2048"}))
	testcontainers.CleanupContainer(t, target)
	mustFor(t)(err)
	dsn, err := target.ConnectionString(t.Context())
	mustFor(t)(err)
	checkAutoCommitTarget(t, "sqlserver", "sqlserver", dsn, "SELECT @@SPID", false)
}

func startAutoCommitTarget(t *testing.T, image, port, driver, format string, command []string) string {
	t.Helper()
	target, err := testcontainers.Run(t.Context(), image, testcontainers.WithExposedPorts(port), testcontainers.WithCmd(command...), testcontainers.WithWaitStrategy(wait.ForListeningPort(port).WithStartupTimeout(2*time.Minute)))
	testcontainers.CleanupContainer(t, target)
	mustFor(t)(err)
	endpoint, err := target.PortEndpoint(t.Context(), port, "")
	mustFor(t)(err)
	dsn := fmt.Sprintf(format, endpoint)
	db, err := sql.Open(driver, dsn)
	mustFor(t)(err)
	defer func() { _ = db.Close() }()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err := db.PingContext(t.Context()); err == nil {
			return dsn
		} else if time.Now().After(deadline) {
			t.Fatalf("%s did not accept SQL connections: %v", image, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type mysqlOrPostgresLocks struct{ take, count string }

var namedAutoCommitLock = mysqlOrPostgresLocks{
	take: "SELECT GET_LOCK('sqlwarden_autocommit_test', 0)", count: "SELECT 1 - IS_FREE_LOCK('sqlwarden_autocommit_test')",
}

func checkAutoCommitTarget(t *testing.T, engine, driver, dsn, read string, manual bool, locks ...mysqlOrPostgresLocks) {
	t.Helper()
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newActionFixture(t, newTestDeps(t), targetCredentials{engine, dsn}, driver)
			f.useDriver(t, engine)
			c := sessionClient(t, f, version)
			checkAutoCommitSession(t, f, c, read, manual)
			for _, lock := range locks {
				checkAutoCommitLock(t, f, c, lock)
			}
		})
	}
}

func checkAutoCommitLock(t *testing.T, f *targetFixture, c *sdk.ClientSession, lock mysqlOrPostgresLocks) {
	t.Helper()
	var opened query.AgentStatus
	open := map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "write_auto"}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", open, false)), &opened))
	args := map[string]any{"session_id": opened.ID, "sql": lock.take}
	callRead(t, c, "execute_in_session", args, false)
	if f.count(t, lock.count) != 0 {
		t.Fatal("a statement left a lock held between calls")
	}
	callRead(t, c, "close_session", map[string]any{"session_id": opened.ID}, false)
}

func checkAutoCommitSession(t *testing.T, f *targetFixture, c *sdk.ClientSession, read string, manual bool) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	support, _ := listedSupport(t, c, id)
	if support.OpenSession.WriteAuto != query.ToolSupported || (support.OpenSession.WriteManual == query.ToolSupported) != manual || !slices.Contains(toolNames(t, c), "open_session") {
		t.Fatalf("session support: %+v", support.OpenSession)
	}
	if support.OpenSession.WriteManual == query.ToolUnavailable {
		refuseCall(t, c, "open_session", map[string]any{"connection_id": id, "mode": "write_manual"}, "unsupported")
	}
	if !manual {
		refuseCall(t, c, "open_session", map[string]any{"connection_id": id, "access": "read_write"}, "unsupported")
	}
	var opened query.AgentStatus
	body := callRead(t, c, "open_session", map[string]any{"connection_id": id, "mode": "write_auto"}, false)
	mustFor(t)(json.Unmarshal([]byte(body), &opened))
	if opened.ID == "" || opened.Access != "read_write" || opened.Mode != "auto" || opened.Open {
		t.Fatalf("opened %+v", opened)
	}
	args := map[string]any{"session_id": opened.ID}
	exec := func(sql string) map[string]any { return map[string]any{"session_id": opened.ID, "sql": sql} }
	for _, op := range []string{"commit", "rollback"} {
		refuseCall(t, c, op, args, "unsupported")
	}
	refuseCall(t, c, "execute_in_session", exec("COMMIT"), "unsupported")
	refuseCall(t, c, "execute_in_session", exec("DELETE FROM edits"), "confirmation_required")
	before := autoCommitRead(t, c, exec(read))
	callRead(t, c, "execute_in_session", exec("INSERT INTO edits VALUES (41)"), false)
	callRead(t, c, "execute_in_session", exec("UPDATE edits SET id=42 WHERE id=41"), false)
	if f.count(t, "SELECT count(*) FROM edits WHERE id=42") != 1 {
		t.Fatal("the observer did not see the committed row")
	}
	if read != "SELECT id FROM edits" && before != autoCommitRead(t, c, exec(read)) {
		t.Fatal("statements did not keep the same backend session")
	}
	callRead(t, c, "close_session", args, false)
	if f.count(t, "SELECT count(*) FROM edits WHERE id=42") != 1 || strings.Contains(callRead(t, c, "list_sessions", map[string]any{}, false), opened.ID) {
		t.Fatal("close undid a committed change or kept the session")
	}
}

func checkSQLiteAutoCommitPin(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	var opened query.AgentStatus
	args := map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "write_auto"}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", args, false)), &opened))
	args = map[string]any{"session_id": opened.ID, "sql": `CREATE TABLE "temp".local_edits (id int)`}
	callRead(t, c, "execute_in_session", args, false)
	args["sql"] = "INSERT INTO local_edits VALUES (91)"
	callRead(t, c, "execute_in_session", args, false)
	args["sql"] = "SELECT id FROM local_edits"
	if !strings.Contains(autoCommitRead(t, c, args), "91") {
		t.Fatal("the next call did not see the session's temporary row")
	}
	callRead(t, c, "close_session", map[string]any{"session_id": opened.ID}, false)
	if f.count(t, "SELECT COUNT(*) FROM sqlite_temp_master WHERE name='local_edits'") != 0 {
		t.Fatal("temporary table leaked to the observer")
	}
}

func TestMCPAutoCommitCancellation(t *testing.T) {
	f := newTargetFixture(t, newTestDeps(t), startTarget(t))
	ctx := t.Context()
	must := mustFor(t)
	p := f.delegate(t, access.CredentialAPIKey)
	svc := f.svc.Query
	open, err := svc.AgentSession(ctx, p, query.AgentRequest{Operation: "open_session", ConnectionID: f.refs["x"].ConnectionID, SessionMode: "write_auto"})
	must(err)
	in := query.AgentRequest{Operation: "execute_in_session", ID: open.ID, SQL: "INSERT INTO edits VALUES (41)"}
	_, err = svc.AgentSession(ctx, p, in)
	must(err)
	gate, err := f.admin.BeginTx(ctx, nil)
	must(err)
	defer func() { _ = gate.Rollback() }()
	_, err = gate.ExecContext(ctx, "UPDATE edits SET id=43 WHERE id=41")
	must(err)
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	in.SQL = "UPDATE edits SET id=42 WHERE id=41 /* auto_commit_cancel */"
	done := make(chan error, 1)
	go func() {
		out, err := svc.AgentSession(call, p, in)
		if !errors.Is(err, query.ErrAgentUnknown) || out.Outcome != "unknown" {
			err = fmt.Errorf("cancelled write: outcome %q, error %v", out.Outcome, err)
		} else {
			err = nil
		}
		done <- err
	}()
	f.awaitRunning(t, "auto_commit_cancel", 1)
	cancel()
	select {
	case err := <-done:
		must(err)
	case <-time.After(20 * time.Second):
		t.Fatal("the cancelled call did not finish")
	}
	must(gate.Rollback())
	if f.count(t, "SELECT count(*) FROM edits WHERE id=41") != 1 || f.count(t, "SELECT count(*) FROM edits WHERE id=42") != 0 {
		t.Fatal("the cancelled statement changed committed data")
	}
	_, err = svc.AgentSession(ctx, p, in)
	if !errors.Is(err, query.ErrNotFound) {
		t.Fatalf("cancelled session could be reused: %v", err)
	}
}

func TestMCPAutoCommitPermissions(t *testing.T) {
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newSQLiteFixture(t, newTestDeps(t))
			server, _ := toolServer(t, f.delegationFixture)
			c := grantClient(t, f.delegationFixture, server, version, access.PermConnDQL, access.PermConnDML)
			id := f.refs["x"].ConnectionID
			support, _ := listedSupport(t, c, id)
			if support.OpenSession.WriteAuto != query.ToolSupported || support.OpenSession.WriteManual != query.ToolConditional {
				t.Fatalf("unexpected SQLite support: %+v", support.OpenSession)
			}
			dml := grantClient(t, f.delegationFixture, server, version, access.PermConnDML)
			dmlSupport, _ := listedSupport(t, dml, id)
			if dmlSupport.OpenSession.WriteAuto != query.ToolUnavailable || dmlSupport.OpenSession.WriteManual != query.ToolUnavailable || slices.Contains(toolNames(t, dml), "open_session") {
				t.Fatal("DML alone must not open a SQLite session")
			}
			open := map[string]any{"connection_id": id, "mode": "write_auto"}
			refuseCall(t, dml, "open_session", open, "not_available")
			var opened query.AgentStatus
			mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", open, false)), &opened))
			args := map[string]any{"session_id": opened.ID, "sql": "CREATE TABLE extra (id int)"}
			refuseCall(t, c, "execute_in_session", args, "not_available")
			args["sql"] = "INSERT INTO edits VALUES (4)"
			refuseCall(t, dml, "execute_in_session", args, "not_available")
			callRead(t, c, "execute_in_session", args, false)
			args["sql"] = "INSERT INTO edits VALUES (5)"
			f.table.exec("UPDATE organization_runtime_settings SET mcp_read_only=TRUE WHERE org_id=?", f.orgA)
			refuseCall(t, c, "execute_in_session", args, "not_available")
			if f.count(t, "SELECT count(*) FROM edits") != 1 {
				t.Fatal("a refused change ran")
			}
		})
	}
}

func TestMCPAutoCommitRevocation(t *testing.T) {
	f := newSQLiteFixture(t, newTestDeps(t))
	p := f.delegate(t, access.CredentialAPIKey)
	ctx := t.Context()
	must := mustFor(t)
	open, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{
		Operation: "open_session", ConnectionID: f.refs["x"].ConnectionID, SessionMode: "write_auto",
	})
	must(err)
	in := query.AgentRequest{Operation: "execute_in_session", ID: open.ID, SQL: "INSERT INTO edits VALUES (91)"}
	_, err = f.svc.Query.AgentSession(ctx, p, in)
	must(err)
	n, err := f.runtime.RevokeGrant(ctx, p.Credential.GrantID)
	must(err)
	if n != 1 {
		t.Fatalf("ended %d sessions, want 1", n)
	}
	in.SQL = "INSERT INTO edits VALUES (92)"
	_, err = f.svc.Query.AgentSession(ctx, p, in)
	if !errors.Is(err, query.ErrNotFound) || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=91") != 1 || f.count(t, "SELECT COUNT(*) FROM edits WHERE id=92") != 0 {
		t.Fatalf("revocation did not keep only the committed row: %v", err)
	}
}

func TestMCPAutoCommitUnknownOutcome(t *testing.T) {
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newSQLiteFixture(t, newTestDeps(t))
			c := sessionClient(t, f, version)
			var opened query.AgentStatus
			open := map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "write_auto"}
			mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", open, false)), &opened))
			args := map[string]any{"session_id": opened.ID, "sql": "INSERT INTO edits VALUES (41)"}
			callRead(t, c, "execute_in_session", args, false)
			args["sql"] = "INSERT INTO missing_edits VALUES (42)"
			body := callRead(t, c, "execute_in_session", args, true)
			if !strings.Contains(body, `"outcome":"unknown"`) || strings.Contains(body, "missing_edits") {
				t.Fatalf("not a sanitized unknown outcome: %s", body)
			}
			args["sql"] = "INSERT INTO edits VALUES (42)"
			refuseCall(t, c, "execute_in_session", args, "not_available")
			if f.count(t, "SELECT count(*) FROM edits WHERE id=41") != 1 || f.count(t, "SELECT count(*) FROM edits WHERE id=42") != 0 {
				t.Fatal("the closed session undid or ran committed work")
			}
		})
	}
}

func autoCommitRead(t *testing.T, c *sdk.ClientSession, args map[string]any) string {
	t.Helper()
	var out query.AgentResult
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "execute_in_session", args, false)), &out))
	if out.Result == nil || out.Open || out.Pending != 0 {
		t.Fatalf("unexpected auto-commit read state: %+v", out.AgentStatus)
	}
	rows, err := json.Marshal(out.Result.Rows)
	mustFor(t)(err)
	return string(rows)
}
