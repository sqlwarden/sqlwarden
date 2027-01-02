package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/revocation"
	"github.com/sqlwarden/internal/settings"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
)

func analyzeArgs(id int64, sql string) map[string]any {
	return map[string]any{"connection_id": id, "sql": sql, "confirm_execute": true}
}

func TestAnalyzeAdmission(t *testing.T) {
	f := newDelegationFixture(t, newTestDeps(t))
	h, raw := mcpFixture(t, f, time.Now)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	c := connectMCP(t, server, raw, mcpVersions[0])
	id := f.refs["x"].ConnectionID
	for _, driver := range []string{"postgres", "mysql", "cockroachdb", "yugabyte", "mariadb", "tidb", "oracle", "sqlite", "sqlserver", "neon", "supabase"} {
		f.table.exec("UPDATE connections SET driver=? WHERE id=?", driver, id)
		tools, err := c.ListTools(t.Context(), nil)
		mustFor(t)(err)
		found := false
		for _, tool := range tools.Tools {
			if tool.Name == "analyze_query" {
				found = true
			}
		}
		if found != (driver == "postgres" || driver == "mysql") {
			t.Fatalf("wrong discovery for %s", driver)
		}
		if !found {
			callRead(t, c, "analyze_query", analyzeArgs(id, "SELECT 1"), true)
			continue
		}
		for _, sql := range []string{"BEGIN", "SET TRANSACTION READ ONLY", "SHOW TABLES", "VALUES (1)", "TABLE edits", "SELECT * FROM edits FOR UPDATE", "SELECT * FROM edits FOR SHARE", "SELECT * FROM edits LOCK IN SHARE MODE", "SELECT 1; SELECT 2", "EXPLAIN SELECT 1", "EXPLAIN ANALYZE SELECT 1", "EXPLAIN (FORMAT JSON) SELECT 1", "SELECT 1 INTO t", "SELECT 1 INTO OUTFILE 'file'", "SELECT 1 INTO @v", "WITH changed AS (DELETE FROM edits RETURNING *) SELECT * FROM changed", "WITH t AS (SELECT * FROM edits FOR UPDATE) SELECT * FROM t", "SELECT 1 /*! FOR UPDATE */", "UPDATE edits SET id=1", "DROP TABLE edits", "nonsense"} {
			if !strings.Contains(callRead(t, c, "analyze_query", analyzeArgs(id, sql), true), "analyze_unavailable") {
				t.Fatalf("%s did not refuse %q before open", driver, sql)
			}
		}
	}
	args := analyzeArgs(id, "SELECT 1")
	f.table.exec("UPDATE connections SET driver='postgres' WHERE id=?", id)
	args["confirm_execute"] = false
	callRead(t, c, "analyze_query", args, true)
	delete(args, "confirm_execute")
	if r, err := c.CallTool(t.Context(), &sdk.CallToolParams{Name: "analyze_query", Arguments: args}); err == nil && !r.IsError {
		t.Fatal("missing confirmation accepted")
	}
	f.untouched(t)
}

type denyAnalyze struct{ access.PolicyEvaluator }

func (denyAnalyze) RestrictsRoleBindings() {}
func (d denyAnalyze) Can(ctx context.Context, account, org int64, owner, kind string, id int64, perm string) bool {
	return perm != access.PermConnDML && perm != access.PermConnExecute && d.PolicyEvaluator.Can(ctx, account, org, owner, kind, id, perm)
}

func TestAnalyzePermissions(t *testing.T) {
	for _, mode := range []string{"org", "edition", "grant", "token", "account", "dml"} {
		t.Run(mode, func(t *testing.T) {
			deps := newTestDeps(t)
			if mode == "edition" {
				deps.Policy = denyAnalyze{deps.Enforcer}
			}
			f := newDelegationFixture(t, deps)
			id := f.refs["x"].ConnectionID
			ops := []string{access.PermConnExecute}
			switch mode {
			case "org":
				f.table.exec("UPDATE organization_runtime_settings SET mcp_read_only=TRUE WHERE org_id=?", f.orgA)
			case "grant":
				g := f.grant(access.CredentialOAuthToken)
				g.Operations = []string{access.PermConnDQL}
				f.table.put(g)
			case "token":
				ops = []string{access.PermConnDQL}
			case "dml":
				ops = []string{access.PermConnDML}
			case "account":
				id = f.refs["v"].ConnectionID
			case "edition":
				f.bind(t, "x", access.PermConnDQL)
			}
			p := f.delegate(t, access.CredentialOAuthToken, ops...)
			_, err := f.svc.Query.AnalyzeDelegated(t.Context(), p, query.AnalyzeInput{ConnectionID: id, SQL: "SELECT 1", ConfirmExecute: true})
			if !errors.Is(err, access.ErrForbidden) && !errors.Is(err, access.ErrNotFound) {
				t.Fatalf("not refused: %v", err)
			}
			f.untouched(t)
		})
	}
}

func TestMCPAnalyzePostgres(t *testing.T) {
	admin := startTarget(t)
	u, err := url.Parse(admin)
	mustFor(t)(err)
	u.User = url.UserPassword("reader", "test")
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newActionFixtureAs(t, newTestDeps(t), targetCredentials{"postgres", u.String()}, "pgx", admin)
			if version == mcpVersions[0] {
				_, err := f.admin.ExecContext(t.Context(), "CREATE ROLE reader LOGIN PASSWORD 'test'")
				mustFor(t)(err)
			}
			_, err := f.admin.ExecContext(t.Context(), "GRANT SELECT ON edits TO reader")
			mustFor(t)(err)
			checkActual(t, f, version, "json", "Actual Rows")
		})
	}
}

func TestMCPAnalyzeMySQL(t *testing.T) {
	container, err := tcmysql.Run(t.Context(), "mysql:8.0.36", tcmysql.WithUsername("root"))
	testcontainers.CleanupContainer(t, container)
	mustFor(t)(err)
	admin, err := container.ConnectionString(t.Context())
	mustFor(t)(err)
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newActionFixtureAs(t, newTestDeps(t), targetCredentials{"mysql", "reader:test@" + strings.SplitN(admin, "@", 2)[1]}, "mysql", admin)
			f.useDriver(t, "mysql")
			_, err := f.admin.ExecContext(t.Context(), "CREATE USER IF NOT EXISTS 'reader'@'%' IDENTIFIED BY 'test'")
			mustFor(t)(err)
			_, err = f.admin.ExecContext(t.Context(), "GRANT SELECT ON test.edits TO 'reader'@'%'")
			mustFor(t)(err)
			checkActual(t, f, version, "tree", "actual time=")
		})
	}
	t.Run("lost rollback", func(t *testing.T) {
		f, hit := frozenMySQL(t, admin, "rollback")
		owner := accountPrincipal(f.alice)
		owner.InstanceAdmin = true
		_, err := f.svc.Settings.UpdateInstance(t.Context(), owner, settings.UpdateInstanceInput{AgentMaxSessionsPerGrant: new(1)})
		mustFor(t)(err)
		p := f.delegate(t, access.CredentialAPIKey)
		input := query.AnalyzeInput{ConnectionID: f.refs["x"].ConnectionID, SQL: "SELECT id FROM edits WHERE id>0", ConfirmExecute: true}
		done := make(chan error, 1)
		go func() { _, err := f.svc.Query.AnalyzeDelegated(t.Context(), p, input); done <- err }()
		select {
		case conn := <-hit:
			t.Cleanup(func() { _ = conn.Close() })
		case <-time.After(10 * time.Second):
			t.Fatal("rollback never started")
		}
		if _, err := f.svc.Query.AnalyzeDelegated(t.Context(), p, input); !errors.Is(err, query.ErrAgentSessionLimit) {
			t.Fatal("capacity released before cleanup")
		}
		select {
		case err := <-done:
			if !errors.Is(err, query.ErrStopUnconfirmed) {
				t.Fatal("unconfirmed rollback accepted")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("rollback missed cleanup deadline")
		}
		f.awaitMySQL(t, "", 0)
	})
}

func checkActual(t *testing.T, f *targetFixture, version, format, metric string) {
	ctx := t.Context()
	var server string
	mustFor(t)(f.admin.QueryRowContext(ctx, "SELECT version()").Scan(&server))
	t.Log(server)
	_, err := f.admin.ExecContext(ctx, "INSERT INTO edits VALUES (91427),(91428)")
	mustFor(t)(err)
	c := sessionClient(t, f, version)
	id := f.refs["x"].ConnectionID
	var absent []string
	if format == "tree" {
		absent = []string{"apply_batch"} // MySQL has no atomic batches.
	}
	checkChangeTools(t, c, true, true, absent...)
	sql := "WITH sample AS (SELECT id FROM edits) SELECT id FROM sample WHERE id>0"
	args := analyzeArgs(id, sql)
	body := callRead(t, c, "analyze_query", args, false)
	var response map[string]any
	mustFor(t)(json.Unmarshal([]byte(body), &response))
	if len(response) != 3 || response["duration_ms"] == nil || response["format"] != format || !strings.Contains(body, metric) || strings.Contains(body, "91427") {
		t.Fatal("expected only actual plan and duration")
	}
	failed := callRead(t, c, "analyze_query", analyzeArgs(id, "SELECT * FROM missing_private_table"), true)
	if !strings.Contains(failed, "analyze_unavailable") || strings.Contains(failed, "missing_private_table") {
		t.Fatal("unsanitized target error")
	}
	f.table.exec("UPDATE access_grants SET max_bytes=10 WHERE id=?", string(access.CredentialAPIKey))
	if !strings.Contains(callRead(t, c, "analyze_query", args, true), "result_too_large") {
		t.Fatal("oversized plan accepted")
	}
	f.table.exec("UPDATE access_grants SET max_bytes=0 WHERE id=?", string(access.CredentialAPIKey))
	checkAnalyzeAudit(t, f, metric)
	if !strings.Contains(callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": "SELECT id FROM edits"}, false), "91427") {
		t.Fatal("ordinary read lost report rows")
	}
	callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": "EXPLAIN SELECT * FROM edits"}, false)
	callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": "EXPLAIN ANALYZE SELECT * FROM edits"}, true)
	for _, stmt := range []string{"DELETE FROM edits", "EXPLAIN SELECT * FROM edits", "SELECT * FROM edits FOR UPDATE", "SELECT * FROM edits; SELECT 1"} {
		callRead(t, c, "analyze_query", analyzeArgs(id, stmt), true)
	}
	grant := string(access.CredentialAPIKey)
	f.table.exec("DELETE FROM grant_permissions WHERE grant_id=?", grant)
	f.table.exec("INSERT INTO grant_permissions (grant_id,permission) VALUES (?,?),(?,?)", grant, access.PermConnDQL, grant, access.PermConnDML)
	callRead(t, c, "analyze_query", args, false)
	f.table.exec("UPDATE organization_runtime_settings SET mcp_read_only=TRUE WHERE org_id=?", f.orgA)
	checkChangeTools(t, c, true, false)
	if r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "analyze_query", Arguments: args}); err == nil && !r.IsError {
		t.Fatal("read-only cap accepted analysis")
	}
	f.table.exec("UPDATE organization_runtime_settings SET mcp_read_only=FALSE WHERE org_id=?", f.orgA)
	for _, stop := range []string{"cancel", "grant", "read-only cap"} {
		checkAnalyzeStop(t, f, c, format, stop)
	}
}

func checkAnalyzeAudit(t *testing.T, f *targetFixture, metric string) {
	ctx := t.Context()
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(ctx, 0)
	mustFor(t)(err)
	var reasons []string
	for _, ev := range events {
		if ev.Action != "agent.action" {
			continue
		}
		reasons = append(reasons, ev.DecisionReason)
		data, _ := json.Marshal(ev)
		if ev.Metadata["operation"] != "queries:analyze" || ev.Metadata["mode"] != "analyze" || strings.Contains(string(data), "missing_private_table") || strings.Contains(string(data), metric) || strings.Contains(string(data), "SELECT") {
			t.Fatal("wrong audit metadata")
		}
	}
	if strings.Join(reasons, ",") != ",analyze_unavailable,result_too_large" {
		t.Fatalf("action reasons: %v", reasons)
	}
}

func checkAnalyzeStop(t *testing.T, f *targetFixture, c *sdk.ClientSession, format, stop string) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	sql := "SELECT pg_sleep(60) AS slow_plan FROM edits"
	if format == "tree" {
		sql = "SELECT id FROM edits WHERE SLEEP(60)=0"
	}
	done := make(chan bool, 1)
	go func() {
		r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "analyze_query", Arguments: analyzeArgs(f.refs["x"].ConnectionID, sql)})
		done <- err != nil || r.IsError
	}()
	if format == "tree" {
		f.awaitMySQL(t, "AND INFO LIKE '%SLEEP(60)%'", 1)
	} else {
		f.awaitRunning(t, "slow_plan", 1)
	}
	if stop == "read-only cap" {
		n, err := f.runtime.RevokeAgents(ctx, fmt.Sprint(f.orgA), true)
		if n != 1 || err != nil {
			t.Fatalf("read-only cap: %d, %v", n, err)
		}
	} else if stop == "grant" {
		if status := revocation.Revoke(ctx, f.revoker, nil, revocation.Grant(string(access.CredentialAPIKey))); status.Revoked != 1 {
			t.Fatalf("revoke: %v", status)
		}
	} else {
		cancel()
	}
	if !<-done {
		t.Fatal("late plan returned")
	}
	if format == "tree" {
		f.awaitMySQL(t, "", 0)
	} else {
		f.awaitSessions(t, 0)
	}
}
