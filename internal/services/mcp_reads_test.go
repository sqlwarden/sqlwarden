package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/query"
)

func TestAgentPlans(t *testing.T) {
	f := newDelegationFixture(t, newTestDeps(t))
	p := f.delegate(t, access.CredentialAPIKey)
	for _, driver := range []string{"postgres", "yugabyte", "cockroachdb", "mysql", "mariadb", "tidb", "sqlite", "oracle", "sqlserver"} {
		t.Run(driver, func(t *testing.T) {
			f.table.exec("UPDATE connections SET driver=? WHERE id=?", driver, f.refs["x"].ConnectionID)
			for _, stmt := range []string{"SELECT 1", "EXPLAIN SELECT 1", "EXPLAIN ANALYZE SELECT 1", "EXPLAIN PLAN FOR SELECT 1 FROM dual", "EXPLAIN (ANALYZE) SELECT 1", "EXPLAIN UPDATE edits SET id=1", "SELECT 1; SELECT 2"} {
				err := f.read(t, p, "x", stmt)
				allow := stmt == "SELECT 1" || stmt == "EXPLAIN SELECT 1" && driver != "oracle" && driver != "sqlserver"
				if allow && err != nil || !allow && !errors.Is(err, access.ErrForbidden) {
					t.Errorf("%s: unexpected authorization %T", stmt, err)
				}
			}
		})
	}
}

func TestMCPPlainPlanRefusals(t *testing.T) {
	f := newDelegationFixture(t, newTestDeps(t))
	h, raw := mcpFixture(t, f, time.Now)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	c := connectMCP(t, server, raw, mcpVersions[0])
	id := f.refs["x"].ConnectionID
	for _, driver := range []string{"oracle", "sqlite", "sqlserver"} {
		f.table.exec("UPDATE connections SET driver=? WHERE id=?", driver, id)
		args := map[string]any{"connection_id": id, "sql": "SELECT 1", "explain": "plain"}
		if driver != "sqlserver" {
			if !strings.Contains(callRead(t, c, "run_query", args, true), "unsupported_read") {
				t.Errorf("%s: missing unsupported plan", driver)
			}
			continue
		}
		for _, mode := range []any{"", "analyze", "ANALYZE", "unknown", nil} {
			args["explain"] = mode
			res, err := c.CallTool(t.Context(), &sdk.CallToolParams{Name: "run_query", Arguments: args})
			if err == nil && !res.IsError {
				t.Errorf("accepted mode %v", mode)
			}
		}
		args["explain"] = "plain"
		for _, stmt := range []string{"SELECT 1; SELECT 2", "SELECT * INTO copy FROM edits", "SELECT * FROM edits WITH (UPDLOCK)", "SELECT NEXT VALUE FOR seq", "SELECT * FROM remote.db.dbo.edits", "SELECT * FROM OPENQUERY(other,'SELECT 1')", "SET SHOWPLAN_XML ON", "BEGIN TRANSACTION", "EXEC sp_who", "EXPLAIN SELECT 1", "EXPLAIN ANALYZE SELECT 1", "DELETE FROM edits", "UPDATE edits SET id=1", "CREATE TABLE t(id int)", "nonsense"} {
			args["sql"] = stmt
			callRead(t, c, "run_query", args, true)
		}
	}
	f.untouched(t)
}

func mcpReadClient(t *testing.T, f *targetFixture) *sdk.ClientSession {
	h, raw := mcpFixture(t, f.delegationFixture, time.Now)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return connectMCP(t, server, raw, mcpVersions[0])
}

func callRead(t *testing.T, c *sdk.ClientSession, name string, args map[string]any, fail bool) string {
	t.Helper()
	res, err := c.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil || res.IsError != fail || len(res.Content) == 0 {
		t.Fatalf("%s: unexpected response (%T)", name, err)
	}
	return res.Content[0].(*sdk.TextContent).Text
}

func testMCPReads(t *testing.T, f *targetFixture, driver string) {
	c := mcpReadClient(t, f)
	id := f.refs["x"].ConnectionID
	var list struct {
		Items []struct {
			Driver     string
			ID         int64
			Operations []string
		}
	}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "list_connections", map[string]any{}, false)), &list))
	if len(list.Items) != 2 || list.Items[0].Driver != driver || list.Items[0].ID != id || len(list.Items[0].Operations) != 4 || !slices.Equal(list.Items[1].Operations, []string{access.PermConnDQL}) {
		t.Fatal("wrong connection operations")
	}
	for _, sql := range []string{"CREATE TABLE invoices (id int PRIMARY KEY, edit_id int)", "CREATE INDEX invoices_idx ON invoices(edit_id)", "CREATE VIEW open_invoices AS SELECT id FROM invoices"} {
		_, err := f.admin.ExecContext(t.Context(), sql)
		mustFor(t)(err)
	}
	t.Cleanup(func() { _, _ = f.admin.Exec("DROP VIEW open_invoices"); _, _ = f.admin.Exec("DROP TABLE invoices") })
	testBrowse(t, c, id, "target", map[string]string{"postgres": "public"}[driver])
	var found query.TableMatches
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "find_tables", map[string]any{"connection_id": id, "name": "InVoIcE"}, false)), &found))
	if found.Partial || len(found.Items) != 2 || found.Items[0].Scope == "" {
		t.Fatalf("unexpected search coverage: %d %s", len(found.Items), found.Reason)
	}
	args := map[string]any{"connection_id": id, "refs": found.Items}
	desc := callRead(t, c, "describe_tables", args, false)
	if strings.Contains(desc, `"body"`) || !strings.Contains(desc, "invoices_idx") || !strings.Contains(desc, "primary_key") || !strings.Contains(desc, "columns") {
		t.Error("unexpected table detail")
	}
	args["source"] = true
	if !strings.Contains(callRead(t, c, "describe_tables", args, false), `"body"`) {
		t.Error("missing source")
	}
	read := map[string]any{"connection_id": id, "sql": "EXPLAIN SELECT id FROM invoices"}
	var plan query.ResultSet
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "run_query", read, false)), &plan))
	if plan.RowsReturned == 0 {
		t.Error("empty plan")
	}
	read["sql"] = "SELECT 1 UNION ALL SELECT 2"
	read["max_rows"] = 1
	var result query.ResultSet
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "run_query", read, false)), &result))
	if result.RowsReturned != 1 || result.QueryCursorID != "" || result.TruncationReason != "max_result_rows" {
		t.Error("wrong row limit")
	}
	if driver == "postgres" {
		testWireValues(t, c, id)
		testScopedReads(t, c, f)
	}
}

func testWireValues(t *testing.T, c *sdk.ClientSession, id int64) {
	stmt := `SELECT 9223372036854775807::bigint,decode('00ff','hex'),DATE '2025-01-02',TIMESTAMP '2025-01-02 12:34:56',NULL,'उदाहरण','NaN'::float8,'Infinity'::float8,'-Infinity'::float8,12345678901234567890.123456789::numeric`
	wire := callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": stmt}, false)
	var result query.ResultSet
	mustFor(t)(json.Unmarshal([]byte(wire), &result))
	if len(result.Rows) != 1 || len(result.Rows[0]) != 10 {
		t.Fatal("missing cells")
	}
	row := result.Rows[0]
	if row[0].Integer != 9223372036854775807 || string(row[1].Bytes) != "\x00\xff" || row[2].Time == nil || row[2].Time.Format(time.DateOnly) != "2025-01-02" || row[3].Time == nil || row[3].Time.Format(time.DateTime) != "2025-01-02 12:34:56" || row[4].Type != "null" {
		t.Error("wrong typed values")
	}
	for i, want := range []string{"उदाहरण", "NaN", "Infinity", "-Infinity", "12345678901234567890.123456789"} {
		if row[i+5].Type != "text" || row[i+5].Text != want {
			t.Errorf("wrong text cell %d", i+5)
		}
	}
}

func testScopedReads(t *testing.T, c *sdk.ClientSession, f *targetFixture) {
	id := f.refs["x"].ConnectionID
	for _, sql := range []string{"CREATE SCHEMA billing", "CREATE TABLE billing.invoices (other_id int)", "CREATE TABLE billing.parents (id int PRIMARY KEY)", "ALTER TABLE billing.invoices ADD FOREIGN KEY (other_id) REFERENCES billing.parents(id)"} {
		_, err := f.admin.ExecContext(t.Context(), sql)
		mustFor(t)(err)
	}
	t.Cleanup(func() { _, _ = f.admin.Exec("DROP SCHEMA billing CASCADE") })
	refs := []query.ObjectRef{}
	for _, schema := range []string{"public", "billing"} {
		refs = append(refs, query.ObjectRef{Scope: path("database", "target", "schema", schema), Kind: "table", Name: "invoices"})
	}
	args := map[string]any{"connection_id": id, "refs": refs}
	var details query.TableDetails
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "describe_tables", args, false)), &details))
	if len(details.Items) != 2 || details.Items[0].Ref == details.Items[1].Ref || len(details.Relationships) != 1 || details.Relationships[0].Source != refs[1] {
		t.Error("lost schema scope")
	}
	args["refs"] = slices.Repeat(refs, 11)
	if !strings.Contains(callRead(t, c, "describe_tables", args, true), "invalid_arguments") {
		t.Error("accepted over 20 references")
	}
}

func TestMCPReadAuthorization(t *testing.T) {
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"sqlite", filepath.Join(t.TempDir(), "target.db")}, "sqlite")
	f.useDriver(t, "sqlite")
	c := mcpReadClient(t, f)
	id := f.refs["x"].ConnectionID
	for _, cap := range []bool{false, true} {
		f.table.exec("UPDATE organization_runtime_settings SET mcp_read_only=? WHERE org_id=?", cap, f.orgA)
		for _, sql := range []string{"DELETE FROM edits", "DROP TABLE edits"} {
			msg := callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": sql}, true)
			if !strings.Contains(msg, "Use the SQL editor for changes.") || strings.Contains(msg, "edits") {
				t.Error("wrong change refusal")
			}
		}
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	if len(events) != 4 {
		t.Fatal("want one denial per change")
	}
	for _, e := range events {
		if e.Action != audit.ActionAccessDenied {
			t.Error("change reached target")
		}
	}
	for _, tool := range []string{"find_tables", "run_query"} {
		args := map[string]any{"connection_id": f.refs["z"].ConnectionID}
		if tool == "find_tables" {
			args["name"] = "edit"
		} else {
			args["sql"] = "DELETE FROM edits"
		}
		if !strings.Contains(callRead(t, c, tool, args, true), "not_available") {
			t.Error("disclosed another connection")
		}
	}
	for _, n := range []int{0, -1} {
		if !strings.Contains(callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": "SELECT 1", "max_rows": n}, true), "invalid_arguments") {
			t.Error("invalid row cap")
		}
	}
	search := map[string]any{"connection_id": id, "name": "edit"}
	callRead(t, c, "find_tables", search, false)
	f.table.exec("UPDATE role_bindings SET expires_at=? WHERE resource_type='connection' AND resource_id=?", time.Now().Add(-time.Minute), id)
	if !strings.Contains(callRead(t, c, "find_tables", search, true), "not_available") {
		t.Error("served cache after access removal")
	}
}

func TestMCPConcurrentReads(t *testing.T) {
	f := newTargetFixture(t, newTestDeps(t), startTarget(t))
	h, raw := mcpFixture(t, f.delegationFixture, time.Now)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			c := connectMCP(t, server, raw, version)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			called := make(chan error, 2)
			args := map[string]any{"connection_id": f.refs["x"].ConnectionID, "sql": "SELECT pg_sleep(60) AS mcp_parallel"}
			for range 2 {
				go func() {
					_, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "run_query", Arguments: args})
					called <- err
				}()
			}
			f.awaitRunning(t, "mcp_parallel", 2)
			cancel()
			for range 2 {
				if !errors.Is(<-called, context.Canceled) {
					t.Fatal("call not cancelled")
				}
			}
			f.awaitRunning(t, "mcp_parallel", 0)
			f.awaitSessions(t, 0)
		})
	}
}

func TestMCPTableScan(t *testing.T) {
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"sqlite", filepath.Join(t.TempDir(), "target.db")}, "sqlite")
	f.useDriver(t, "sqlite")
	tx, err := f.admin.BeginTx(t.Context(), nil)
	mustFor(t)(err)
	defer func() { _ = tx.Rollback() }()
	for i := range 2999 {
		_, err := tx.ExecContext(t.Context(), fmt.Sprintf("CREATE TABLE invoice_%04d(id int)", i))
		mustFor(t)(err)
	}
	mustFor(t)(tx.Commit())
	c := mcpReadClient(t, f)
	for _, tc := range []struct {
		name, reason string
		want         int
	}{{"absent", "entry_limit", 0}, {"invoice", "match_limit", 20}} {
		var found query.TableMatches
		body := callRead(t, c, "find_tables", map[string]any{"connection_id": f.refs["x"].ConnectionID, "name": tc.name}, false)
		mustFor(t)(json.Unmarshal([]byte(body), &found))
		if !found.Partial || found.Reason != tc.reason || len(found.Items) != tc.want {
			t.Errorf("wrong scan bound: %s", tc.reason)
		}
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	if len(events) != 2 {
		t.Fatalf("want database and table lists only, got %d loads", len(events))
	}
}

func TestMCPLimitsAndErrors(t *testing.T) {
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"sqlite", filepath.Join(t.TempDir(), "target.db")}, "sqlite")
	f.useDriver(t, "sqlite")
	c := mcpReadClient(t, f)
	id := f.refs["x"].ConnectionID
	args := map[string]any{"connection_id": id, "sql": "SELECT 1 UNION ALL SELECT 2", "max_rows": 100}
	f.table.exec("UPDATE access_grants SET max_rows=1 WHERE id=?", string(access.CredentialAPIKey))
	body := callRead(t, c, "run_query", args, false)
	if !strings.Contains(body, `"rows_returned":1`) || !strings.Contains(body, "max_result_rows") {
		t.Fatal("raised grant row limit")
	}
	f.table.exec("UPDATE access_grants SET max_rows=10,max_bytes=1800 WHERE id=?", string(access.CredentialAPIKey))
	args["sql"] = "SELECT printf('%1000s','x') UNION ALL SELECT printf('%1000s','y')"
	res, err := c.CallTool(t.Context(), &sdk.CallToolParams{Name: "run_query", Arguments: args})
	mustFor(t)(err)
	body = res.Content[0].(*sdk.TextContent).Text
	if res.IsError || !strings.Contains(body, "max_result_bytes") || !strings.Contains(body, `"rows_returned":1`) || res.Meta["sqlwarden/next_step"] == nil || strings.Contains(body, "session_id") || strings.Contains(body, "cursor_id") {
		t.Error("missing byte truncation advice")
	}
	args["sql"] = "SELECT * FROM missing_table"
	body = callRead(t, c, "run_query", args, true)
	if !strings.Contains(body, `"code":"statement_error"`) || !strings.Contains(body, "no such table: missing_table") {
		t.Fatal("missing target diagnostic")
	}
	for _, driver := range []string{"oracle", "sqlserver"} {
		f.useDriver(t, driver)
		args["sql"] = "EXPLAIN SELECT 1"
		if !strings.Contains(callRead(t, c, "run_query", args, true), "EXPLAIN") {
			t.Error("missing plan refusal")
		}
	}
}

func TestMCPSearchLimits(t *testing.T) {
	deps := newTestDeps(t)
	deps.Config.MCP.SearchLiveLoads = 1
	deps.Config.MCP.SchemaLiveLoadsPerMinute = 2
	deps.Config.MCP.SchemaRequestsPerMinute = 3
	f := newActionFixture(t, deps, targetCredentials{"sqlite", filepath.Join(t.TempDir(), "target.db")}, "sqlite")
	f.useDriver(t, "sqlite")
	c := mcpReadClient(t, f)
	args := map[string]any{"connection_id": f.refs["x"].ConnectionID, "name": "edit"}
	for i, reason := range []string{"load_limit", "load_limit", "schema_live_rate", "schema_request_rate"} {
		body := callRead(t, c, "find_tables", args, i == 3)
		if !strings.Contains(body, reason) || i >= 2 && !strings.Contains(body, "retry_after_seconds") || i == 2 && !strings.Contains(body, "edits") {
			t.Errorf("wrong search coverage %d", i)
		}
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	if len(events) != 2 {
		t.Errorf("got %d events, want two loads", len(events))
	}
}
