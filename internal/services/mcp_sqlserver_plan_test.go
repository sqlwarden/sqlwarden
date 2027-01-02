package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/testcontainers/testcontainers-go"
	tcmssql "github.com/testcontainers/testcontainers-go/modules/mssql"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/query"
)

func TestMCPSQLServerPlan(t *testing.T) {
	ctx := t.Context()
	must := mustFor(t)
	server, err := tcmssql.Run(ctx, "mcr.microsoft.com/mssql/server:2022-latest", tcmssql.WithAcceptEULA(), tcmssql.WithPassword("Warden!Test123"), testcontainers.WithEnv(map[string]string{"MSSQL_MEMORY_LIMIT_MB": "2048"}))
	testcontainers.CleanupContainer(t, server)
	must(err)
	dsn, err := server.ConnectionString(ctx)
	must(err)
	admin, err := sql.Open("sqlserver", dsn)
	must(err)
	defer func() { _ = admin.Close() }()
	for _, cmd := range []string{"CREATE DATABASE estimates", "CREATE LOGIN estimator WITH PASSWORD='OnlyPlans!123'", "USE estimates; CREATE USER estimator FOR LOGIN estimator"} {
		_, err = admin.ExecContext(ctx, cmd)
		must(err)
	}
	u, err := url.Parse(dsn)
	must(err)
	params := u.Query()
	params.Set("database", "estimates")
	u.RawQuery = params.Encode()
	adminDSN := u.String()
	u.User = url.UserPassword("estimator", "OnlyPlans!123")
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newActionFixtureAs(t, newTestDeps(t), targetCredentials{"sqlserver", u.String()}, "sqlserver", adminDSN)
			f.useDriver(t, "sqlserver")
			c := sessionClient(t, f, version)
			if version == mcpVersions[0] {
				f.table.exec("UPDATE grant_permissions SET permission=? WHERE grant_id=? AND permission=?", access.PermConnDQL, string(access.CredentialAPIKey), access.PermConnExecute)
				f.table.exec("UPDATE organization_runtime_settings SET mcp_read_only=? WHERE org_id=?", true, f.orgA)
				checkModes(t, c, f.refs["x"].ConnectionID, "single_read", "plain_explain")
			}
			checkSQLServerPlan(t, f, c)
		})
	}
}

func checkSQLServerPlan(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	must := mustFor(t)
	exec := func(cmd string) {
		t.Helper()
		_, err := f.admin.ExecContext(t.Context(), cmd)
		must(err)
	}
	exec("INSERT dbo.edits VALUES (987654321); GRANT SELECT ON dbo.edits TO estimator; REVOKE SHOWPLAN TO estimator")
	args := map[string]any{"connection_id": f.refs["x"].ConnectionID, "sql": "SELECT id FROM dbo.edits", "explain": "plain", "max_rows": 1}
	fail := func() {
		t.Helper()
		if body := callRead(t, c, "run_query", args, true); !strings.Contains(body, `"code":"failed"`) || strings.Contains(body, "edits") {
			t.Fatalf("unexpected target failure: %s", body)
		}
	}
	fail()
	exec("GRANT SHOWPLAN TO estimator; REVOKE SELECT ON dbo.edits FROM estimator")
	fail()
	exec("GRANT SELECT ON dbo.edits TO estimator")
	var rs query.ResultSet
	must(json.Unmarshal([]byte(callRead(t, c, "run_query", args, false)), &rs))
	if rs.RowsReturned != 1 || rs.PageSize != 1 || rs.Truncated || len(rs.Rows[0]) != 1 || rs.QueryCursorID != "" {
		t.Fatal("expected one bounded plan")
	}
	plan := rs.Rows[0][0].Text
	if !strings.Contains(plan, "ShowPlanXML") || !strings.Contains(plan, "EstimateRows") || strings.Contains(plan, "RunTimeCountersPerThread") || strings.Contains(plan, "987654321") {
		t.Fatal("not an estimated plan")
	}
	f.table.exec("UPDATE access_grants SET max_bytes=100 WHERE id=?", string(access.CredentialAPIKey))
	if body := callRead(t, c, "run_query", args, true); !strings.Contains(body, "result_too_large") || strings.Contains(body, "ShowPlanXML") {
		t.Fatal("expected byte refusal without partial XML")
	}
	f.table.exec("UPDATE access_grants SET max_bytes=0 WHERE id=?", string(access.CredentialAPIKey))
	args["sql"] = "SELECT private_column FROM dbo.edits"
	fail()
	args["sql"] = "SELECT id FROM dbo.edits"
	cancelSQLServerPlan(t, f, c, args)
	delete(args, "explain")
	if !strings.Contains(callRead(t, c, "run_query", args, false), "987654321") {
		t.Fatal("expected ordinary query data")
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	must(err)
	var actions []audit.Event
	for _, e := range events {
		if e.Action == "agent.action" {
			actions = append(actions, e)
		}
	}
	data, err := json.Marshal(actions)
	must(err)
	if len(actions) != 7 || actions[2].Outcome != audit.OutcomeSuccess || actions[3].DecisionReason != "result_too_large" || actions[5].DecisionReason != "cancelled" || strings.Contains(string(data), "edits") || strings.Contains(string(data), "ShowPlanXML") || strings.Contains(string(data), "987654321") {
		t.Fatalf("unexpected plan audit: count %d", len(actions))
	}
	estimate := callRead(t, c, "explain_query", map[string]any{"connection_id": f.refs["x"].ConnectionID, "sql": "SELECT id FROM dbo.edits"}, false)
	if !strings.Contains(estimate, "ShowPlanXML") || strings.Contains(estimate, "RunTimeCountersPerThread") || strings.Contains(estimate, "987654321") {
		t.Fatal("explain_query did not return an estimated plan")
	}
}

func cancelSQLServerPlan(t *testing.T, f *targetFixture, c *sdk.ClientSession, args map[string]any) {
	must := mustFor(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tx, err := f.admin.BeginTx(ctx, nil)
	must(err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, "ALTER TABLE dbo.edits ADD block_estimate int NULL")
	must(err)
	var blocker int
	must(tx.QueryRowContext(ctx, "SELECT @@SPID").Scan(&blocker))
	request, abort := context.WithCancel(ctx)
	defer abort()
	done := make(chan bool, 1)
	go func() {
		res, err := c.CallTool(request, &sdk.CallToolParams{Name: "run_query", Arguments: args})
		done <- err != nil || res.IsError
	}()
	wait := func(q string, want int) {
		t.Helper()
		for {
			var n int
			must(f.admin.QueryRowContext(ctx, q, blocker).Scan(&n))
			if n == want {
				return
			}
		}
	}
	wait("SELECT COUNT(*) FROM sys.dm_exec_requests WHERE blocking_session_id=@p1 AND wait_type LIKE 'LCK_M_SCH%'", 1)
	abort()
	if !<-done {
		t.Fatal("cancel returned a plan")
	}
	wait("SELECT COUNT(*) FROM sys.dm_exec_sessions WHERE login_name='estimator' AND session_id<>@p1", 0)
	// The HTTP request can finish before the server records the cancellation.
	for {
		events, err := audit.NewSQLStore(f.deps.DB.DB).Events(ctx, 0)
		must(err)
		for _, e := range events {
			if e.Action == "agent.action" && e.DecisionReason == "cancelled" {
				return
			}
		}
		if ctx.Err() != nil {
			t.Fatal("missing cancellation audit")
		}
	}
}
