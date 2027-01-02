package services

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"
)

func TestMCPManualCommitSQLite(t *testing.T) {
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newSQLiteFixture(t, newTestDeps(t))
			var targetVersion string
			mustFor(t)(f.admin.QueryRowContext(t.Context(), "SELECT sqlite_version()").Scan(&targetVersion))
			t.Logf("SQLite %s", targetVersion)
			setupSQLiteManual(t, f, `CREATE TABLE unique_edits (id INTEGER UNIQUE ON CONFLICT FAIL)`,
				`CREATE VIEW edit_view AS SELECT id FROM unique_edits`, `CREATE VIRTUAL TABLE edit_search USING fts5(label)`)
			c := sessionClient(t, f, version)
			id := f.refs["x"].ConnectionID
			support, _ := listedSupport(t, c, id)
			if got := support.OpenSession; got.WriteManual != query.ToolConditional || got.Native != query.ToolUnavailable ||
				got.WriteAuto != query.ToolSupported || got.ReadOnly != query.ToolSupported || support.ApplyBatch != query.ToolSupported {
				t.Fatalf("SQLite capabilities: %+v", support)
			}
			refuseLegacyWritableSessions(t, c, id)
			var opened query.AgentStatus
			mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", map[string]any{"connection_id": id, "mode": "write_manual"}, false)), &opened))
			assertSQLiteManualStatus(t, &opened, false, 0)
			checkSQLiteManualSavepoint(t, f, c, opened.ID)
			checkSQLiteManualLimits(t, f, c, opened.ID)
			callSQLiteManual(t, c, "rollback", opened.ID, "")
			callSQLiteManual(t, c, "execute_in_session", opened.ID, "DELETE FROM unique_edits WHERE id=31")
			if out := callSQLiteManual(t, c, "close_session", opened.ID, ""); out.Outcome != "rolled_back" || f.count(t, "SELECT count(*) FROM unique_edits") != 2 {
				t.Fatalf("close did not roll back: %+v", out)
			}
		})
	}
}

func setupSQLiteManual(t *testing.T, f *targetFixture, statements ...string) {
	t.Helper()
	for _, sql := range statements {
		_, err := f.admin.ExecContext(t.Context(), sql)
		mustFor(t)(err)
	}
}

func callSQLiteManual(t *testing.T, c *sdk.ClientSession, op, id, sql string) query.AgentResult {
	t.Helper()
	args := map[string]any{"session_id": id}
	if sql != "" {
		args["sql"] = sql
	}
	var out query.AgentResult
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, op, args, false)), &out))
	return out
}

func assertSQLiteManualStatus(t *testing.T, s *query.AgentStatus, open bool, pending int) {
	t.Helper()
	if s == nil || s.ID == "" || s.Access != "read_write" || s.Mode != "manual" || s.Open != open || s.Pending != pending {
		t.Fatalf("want manual status, open=%v pending=%d: %+v", open, pending, s)
	}
}

func checkSQLiteManualSavepoint(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	t.Helper()
	const op = "execute_in_session"
	for _, sql := range []string{"PRAGMA table_list", "SAVEPOINT sample", "CREATE TABLE sample (id int)", "SELECT 1; SELECT 2"} {
		refuseCall(t, c, op, map[string]any{"session_id": id, "sql": sql}, "unsupported")
	}
	for _, table := range []string{"edit_view", "edit_search", "edit_search_data"} {
		callRead(t, c, op, map[string]any{"session_id": id, "sql": "SELECT * FROM " + table}, true)
	}
	for _, finish := range []string{"rollback", "commit"} {
		assertSQLiteManualStatus(t, callSQLiteManual(t, c, op, id, "INSERT INTO unique_edits VALUES (31), (32)").AgentStatus, true, 1)
		body := callRead(t, c, op, map[string]any{"session_id": id, "sql": "INSERT INTO unique_edits VALUES (33), (31)"}, true)
		if !strings.Contains(body, `"code":"statement_error"`) || strings.Contains(body, "VALUES") {
			t.Fatalf("unexpected constraint error: %s", body)
		}
		out := callSQLiteManual(t, c, op, id, "SELECT COUNT(*) FROM unique_edits")
		assertSQLiteManualStatus(t, out.AgentStatus, true, 2)
		if out.Result.Rows[0][0].Integer != 2 || f.count(t, "SELECT count(*) FROM unique_edits") != 0 {
			t.Fatal("pending rows were not isolated or the statement savepoint kept a partial write")
		}
		list := callRead(t, c, "list_sessions", map[string]any{}, false)
		if !strings.Contains(list, `"pending_statements":2`) || strings.Contains(list, "VALUES") || strings.Contains(list, "unique_edits") {
			t.Fatalf("pending status lost its count or disclosed SQL: %s", list)
		}
		out = callSQLiteManual(t, c, finish, id, "")
		assertSQLiteManualStatus(t, out.AgentStatus, false, 0)
		want, outcome := 0, "rolled_back"
		if finish == "commit" {
			want, outcome = 2, "committed"
		}
		if out.Outcome != outcome || f.count(t, "SELECT count(*) FROM unique_edits") != want {
			t.Fatalf("%s did not produce the expected visibility: %+v", finish, out)
		}
	}
}

func checkSQLiteManualLimits(t *testing.T, f *targetFixture, c *sdk.ClientSession, id string) {
	t.Helper()
	f.table.exec("UPDATE access_grants SET max_rows=1")
	defer f.table.exec("UPDATE access_grants SET max_rows=10,max_bytes=0")
	out := callSQLiteManual(t, c, "execute_in_session", id, "SELECT id FROM unique_edits ORDER BY id")
	if out.Result.RowsReturned != 1 || out.Result.TruncationReason != "max_result_rows" {
		t.Fatalf("manual read did not honor the row limit: %+v", out.Result)
	}
	f.table.exec("UPDATE access_grants SET max_rows=10,max_bytes=1500")
	out = callSQLiteManual(t, c, "execute_in_session", id, "SELECT '"+strings.Repeat("a", 1000)+"' AS label FROM unique_edits")
	if out.Result.RowsReturned != 1 || out.Result.TruncationReason != "max_result_bytes" {
		t.Fatalf("manual read did not honor the byte limit: %+v", out.Result)
	}
}

func TestMCPManualCommitSQLiteAuthority(t *testing.T) {
	f := newSQLiteFixture(t, newTestDeps(t))
	in := query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID}
	deny := func(p access.Principal) {
		t.Helper()
		if _, err := f.svc.Query.AgentSession(t.Context(), p, in); !errors.Is(err, access.ErrForbidden) {
			t.Fatalf("open was not denied: %v", err)
		}
	}
	for _, perm := range []string{access.PermConnDQL, access.PermConnDML} {
		deny(f.delegate(t, access.CredentialOAuthToken, perm))
	}
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := stageSQLiteManual(t, f, p, "INSERT INTO edits VALUES (41)")
	narrow := p
	narrow.Credential.Operations = []string{access.PermConnDML}
	for _, tc := range []struct {
		request query.AgentRequest
		want    error
	}{
		{query.AgentRequest{Operation: "commit", ID: id}, access.ErrForbidden},
		{query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "UPDATE edits SET id=43 WHERE id=41"}, access.ErrForbidden},
		{query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "SELECT id FROM edits"}, query.ErrAgentSelect},
	} {
		if _, err := f.svc.Query.AgentSession(t.Context(), narrow, tc.request); !errors.Is(err, tc.want) {
			t.Fatalf("narrower token could %s: %v", tc.request.Operation, err)
		}
	}
	out, err := f.svc.Query.AgentSession(t.Context(), narrow, query.AgentRequest{Operation: "rollback", ID: id})
	mustFor(t)(err)
	if out.Outcome != "rolled_back" {
		t.Fatalf("narrower token could not end pending work: %+v", out)
	}
	id = stageSQLiteManual(t, f, p, "INSERT INTO edits VALUES (42)")
	setNativePolicy(t, f, settings.MCPChanges{ReadOnly: new(true)})
	deny(p)
	if _, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "commit", ID: id}); err == nil {
		t.Fatal("commit succeeded under the organization read-only cap")
	}
	awaitSQLiteManualClosed(t, f, p)
}

func stageSQLiteManual(t *testing.T, f *targetFixture, p access.Principal, sql string) string {
	t.Helper()
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "open_session", SessionMode: "write_manual", ConnectionID: f.refs["x"].ConnectionID})
	mustFor(t)(err)
	out, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: out.ID, SQL: sql})
	mustFor(t)(err)
	assertSQLiteManualStatus(t, out.AgentStatus, true, 1)
	return out.ID
}

func awaitSQLiteManualClosed(t *testing.T, f *targetFixture, p access.Principal) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for f.svc.Query.HasOwnedAgentSession(t.Context(), p) {
		if time.Now().After(deadline) {
			t.Fatal("database session did not close")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The observer must be able to write after cleanup, not merely see no uncommitted rows.
	setupSQLiteManual(t, f, "INSERT INTO edits VALUES (99)")
	if f.count(t, "SELECT count(*) FROM edits WHERE id <> 99") != 0 {
		t.Fatal("pending rows survived cleanup")
	}
}

func TestMCPManualCommitSQLiteCleanup(t *testing.T) {
	for _, reason := range []string{"revocation", "connection_revocation", "expiry", "grant_recheck", "target_rollback"} {
		t.Run(reason, func(t *testing.T) {
			f := newSQLiteFixture(t, newTestDeps(t))
			p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
			grant := p.Credential.GrantID
			if reason == "expiry" {
				f.grants.change(grant, func(g *access.Grant) { g.ExpiresAt = time.Now().Add(time.Second) })
			}
			if reason == "target_rollback" {
				setupSQLiteManual(t, f, "CREATE TABLE unique_edits (id INTEGER UNIQUE ON CONFLICT ROLLBACK)", "INSERT INTO unique_edits VALUES (1)")
			}
			id := stageSQLiteManual(t, f, p, "INSERT INTO edits VALUES (41)")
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
			case "target_rollback":
				out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO unique_edits VALUES (1)"})
				if out.Outcome != "rolled_back" || err == nil {
					t.Fatalf("SQLite's automatic rollback was not confirmed: %+v, %v", out, err)
				}
			}
			awaitSQLiteManualClosed(t, f, p)
		})
	}
}

const sqliteManualSlowCount = "SELECT COUNT(*) FROM numbers AS a CROSS JOIN numbers AS b CROSS JOIN numbers AS c CROSS JOIN numbers AS d"

func seedSQLiteManualNumbers(t *testing.T, f *targetFixture) {
	t.Helper()
	setupSQLiteManual(t, f, `CREATE TABLE numbers (n INTEGER)`, `WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<1000) INSERT INTO numbers SELECT n FROM seq`)
}

func TestMCPManualCommitSQLiteCancellation(t *testing.T) {
	f := newSQLiteFixture(t, newTestDeps(t))
	seedSQLiteManualNumbers(t, f)
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := stageSQLiteManual(t, f, p, "INSERT INTO edits VALUES (41)")
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	out, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id,
		SQL: sqliteManualSlowCount})
	if !errors.Is(err, context.DeadlineExceeded) || out.Result != nil {
		t.Fatalf("expensive read did not time out: %+v, %v", out, err)
	}
	assertSQLiteManualStatus(t, out.AgentStatus, true, 1)
	out, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "commit", ID: id})
	mustFor(t)(err)
	if out.Outcome != "committed" || f.count(t, "SELECT count(*) FROM edits WHERE id=41") != 1 {
		t.Fatalf("cancelled read lost previous work: %+v", out)
	}
}

func TestMCPManualCommitSQLiteWriteCancellation(t *testing.T) {
	f := newSQLiteFixture(t, newTestDeps(t))
	seedSQLiteManualNumbers(t, f)
	setupSQLiteManual(t, f, `CREATE TRIGGER slow_update AFTER UPDATE ON numbers BEGIN `+sqliteManualSlowCount+`; END`)
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := stageSQLiteManual(t, f, p, "INSERT INTO edits VALUES (41)")
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	out, err := f.svc.Query.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: id, SQL: "UPDATE numbers SET n=2000 WHERE n=1"})
	if out.Outcome != "rolled_back" || err == nil {
		t.Fatalf("cancelled write did not confirm rollback: %+v, %v", out, err)
	}
	awaitSQLiteManualClosed(t, f, p)
	if f.count(t, "SELECT count(*) FROM numbers WHERE n=2000") != 0 {
		t.Fatal("cancelled write changed committed data")
	}
}

func TestMCPManualCommitSQLiteUnknown(t *testing.T) {
	dsn := "file:" + filepath.Join(t.TempDir(), "target.db")
	f := newActionFixtureAs(t, newTestDeps(t), targetCredentials{"sqlite", dsn + "?_pragma=foreign_keys(1)"}, "sqlite", dsn)
	f.useDriver(t, "sqlite")
	setupSQLiteManual(t, f, `CREATE TABLE parent (id INTEGER PRIMARY KEY)`,
		`CREATE TABLE child (id INTEGER REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED)`)
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnExecute)
	id := stageSQLiteManual(t, f, p, "INSERT INTO child VALUES (41)")
	out, err := f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "commit", ID: id})
	if !errors.Is(err, query.ErrAgentUnknown) || out.Outcome != "unknown" {
		t.Fatalf("failed commit should close with an unknown outcome: %+v, %v", out, err)
	}
	awaitSQLiteManualClosed(t, f, p)
	if f.count(t, "SELECT count(*) FROM child") != 0 {
		t.Fatal("the failed commit saved the pending row")
	}
}
