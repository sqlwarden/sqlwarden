package services

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/token"
	"github.com/uptrace/bun"
)

type catalogScans struct{ count atomic.Int32 }

func (s *catalogScans) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	if strings.Contains(event.Query, "w.name AS workspace_name, e.name AS environment_name") {
		s.count.Add(1)
	}
	return ctx
}

func (*catalogScans) AfterQuery(context.Context, *bun.QueryEvent) {}

// checkChangeTools expects the tools for PostgreSQL, without those in absent.
func checkChangeTools(t *testing.T, c *sdk.ClientSession, read, change bool, absent ...string) {
	t.Helper()
	list, err := c.ListTools(t.Context(), nil)
	mustFor(t)(err)
	want := []string{"browse_schema", "describe_tables", "find_tables", "list_connections"}
	if change {
		want = append([]string{"apply_change", "apply_changes"}, want...)
	}
	if read {
		want = append(want, "explain_query", "run_query")
	}
	if read && change {
		want = append(want, "analyze_query", "apply_batch")
	}
	want = slices.DeleteFunc(want, func(name string) bool { return slices.Contains(absent, name) })
	if read || change {
		want = append(want, "close_session", "commit", "execute_in_session", "list_sessions", "open_session", "rollback")
		slices.Sort(want)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		if tool.Name == "execute_in_session" && (!strings.Contains(tool.Description, "conn:dml") || !strings.Contains(tool.Description, "conn:dql") || !strings.Contains(tool.Description, "restricted target login")) {
			t.Fatal("missing writable SELECT warning")
		}
		if tool.Name == "commit" && (!strings.Contains(tool.Description, "close_session") || !strings.Contains(tool.Description, "Never retry an unknown outcome")) {
			t.Fatal("missing session cleanup or unknown outcome guidance for commit")
		}
		if tool.Name == "analyze_query" || strings.HasPrefix(tool.Name, "apply_") || tool.Name == "execute_in_session" {
			a := tool.Annotations
			if a == nil || a.ReadOnlyHint || a.IdempotentHint || a.DestructiveHint == nil || !*a.DestructiveHint {
				t.Fatal("missing destructive change annotations")
			}
		}
	}
	if !slices.Equal(names, want) {
		t.Fatalf("tools %v, want %v", names, want)
	}
}

func changeArgs(id int64, confirm bool, sql ...string) map[string]any {
	return map[string]any{"connection_id": id, "statements": sql, "confirm_unsafe": confirm}
}

func checkApply(t *testing.T, c *sdk.ClientSession, args map[string]any, outcome, code string, failed int, rows ...int64) {
	t.Helper()
	body := callRead(t, c, "apply_changes", args, outcome != "applied")
	var got struct {
		Outcome string
		Code    string
		Failed  int     `json:"failed_statement"`
		Rows    []int64 `json:"rows_affected"`
		Message string
	}
	mustFor(t)(json.Unmarshal([]byte(body), &got))
	if got.Outcome != outcome || got.Code != code || got.Failed != failed || !slices.Equal(got.Rows, rows) {
		t.Fatalf("unexpected apply result: outcome=%q code=%q failed=%d", got.Outcome, got.Code, got.Failed)
	}
	if strings.Contains(body, "edits") || strings.Contains(body, "INSERT") || strings.Contains(body, "91427") {
		t.Fatal("target data in change response")
	}
	if code == "confirmation_required" && !strings.Contains(got.Message, "confirm_unsafe") || outcome == "unknown" && !strings.Contains(got.Message, "do not retry") {
		t.Fatal("missing next step")
	}
}

func checkHiddenApply(t *testing.T, c *sdk.ClientSession, id int64) {
	t.Helper()
	_, err := c.CallTool(t.Context(), &sdk.CallToolParams{Name: "apply_changes", Arguments: changeArgs(id, false, "INSERT INTO edits VALUES (1)")})
	if err == nil || strings.Contains(err.Error(), "apply_changes") || strings.Contains(err.Error(), "edits") {
		t.Fatal("hidden tool not refused safely")
	}
}

func checkMCPChangeAccess(t *testing.T, f *targetFixture, server *httptest.Server, c *sdk.ClientSession, version string) {
	id := f.refs["x"].ConnectionID
	insert := changeArgs(id, false, "INSERT INTO edits VALUES (1)")
	create := changeArgs(id, false, "CREATE TABLE scoped_edits (id int)")
	g := f.table.get(string(access.CredentialAPIKey))
	for _, permission := range []string{access.PermConnRead, access.PermConnDQL, access.PermConnDML, access.PermConnDDL} {
		g.ID, g.Operations = permission, []string{permission}
		f.table.put(g)
		raw := identity.GeneratePersonalAccessToken()
		f.table.exec("INSERT INTO personal_access_tokens (id,grant_id,label,token_hash,suffix,created_at) VALUES (?,?,?,?,?,?)", g.ID, g.ID, g.ID, token.Hash(raw), raw[len(raw)-4:], time.Now())
		narrow := connectMCP(t, server, raw, version)
		checkChangeTools(t, narrow, permission == access.PermConnDQL, permission == access.PermConnDML || permission == access.PermConnDDL)
		switch permission {
		case access.PermConnDML:
			checkModes(t, narrow, id, "auto_commit_dml", "may_require_confirmation", "atomic_batch_eligible", "write_transaction")
			checkApply(t, narrow, create, "not_started", "not_available", 0)
			checkApply(t, narrow, insert, "applied", "", 0, 1)
			f.table.exec("DELETE FROM grant_selections WHERE grant_id=? AND resource_id=?", g.ID, id)
			checkChangeTools(t, narrow, false, false)
			checkApply(t, narrow, insert, "not_started", "not_available", 0)
		case access.PermConnDDL:
			checkModes(t, narrow, id, "auto_commit_ddl", "atomic_batch_eligible", "write_transaction", "transactional_ddl")
			checkApply(t, narrow, insert, "not_started", "not_available", 0)
			checkApply(t, narrow, create, "applied", "", 0, 0)
		default:
			checkHiddenApply(t, narrow, id)
		}
	}
	checkApply(t, c, changeArgs(f.refs["v"].ConnectionID, false, "DELETE FROM edits"), "not_started", "not_available", 0)
	checkApply(t, c, changeArgs(f.refs["z"].ConnectionID, false, "DELETE FROM edits"), "not_started", "not_available", 0)
	f.table.exec("UPDATE organization_runtime_settings SET mcp_read_only=TRUE WHERE org_id=?", f.orgA)
	checkChangeTools(t, c, true, false)
	checkModes(t, c, id, "single_read", "plain_explain", "read_only_session")
	checkHiddenApply(t, c, id)
	f.table.exec("UPDATE organization_runtime_settings SET mcp_read_only=FALSE WHERE org_id=?", f.orgA)
	checkChangeTools(t, c, true, true)
	f.table.exec("UPDATE role_bindings SET expires_at=? WHERE resource_type='connection' AND resource_id=?", time.Now().Add(-time.Minute), id)
	checkChangeTools(t, c, true, false)
	checkApply(t, c, insert, "not_started", "not_available", 0)
	if f.count(t, "SELECT count(*) FROM edits") != 1 {
		t.Fatal("wrong durable changes under restricted permissions")
	}
}

func checkMCPOrgRemoval(t *testing.T, f *delegationFixture, version string) {
	h, raw := mcpFixture(t, f, time.Now)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	c := connectMCP(t, server, raw, version)
	checkChangeTools(t, c, true, true)
	mustFor(t)(f.deps.DB.RemoveOrgMember(t.Context(), f.orgA, f.alice))
	checkChangeTools(t, c, false, false)
	if len(f.denied.reasons) != 0 {
		t.Fatal("tool discovery recorded a denial")
	}
	checkApply(t, c, changeArgs(f.refs["x"].ConnectionID, false, "INSERT INTO edits VALUES (1)"), "not_started", "not_available", 0)
	if !strings.Contains(callRead(t, c, "list_connections", map[string]any{}, true), "not_available") {
		t.Fatal("removed member could list connections")
	}
	if !strings.Contains(callRead(t, c, "browse_schema", map[string]any{"connection_id": f.refs["x"].ConnectionID}, true), "not_available") {
		t.Fatal("removed member could browse")
	}
	if !slices.Equal(f.denied.reasons, []string{access.DenyReasonNotOrgMember, access.DenyReasonNotOrgMember, access.DenyReasonNotOrgMember}) {
		t.Fatal("expected a membership denial for each explicit call")
	}
	f.untouched(t)
}

func checkMCPPostgres(t *testing.T, f *targetFixture, version string) {
	_, err := f.admin.ExecContext(t.Context(), "DROP TABLE IF EXISTS scoped_edits, batch_edits")
	mustFor(t)(err)
	h, raw := mcpFixture(t, f.delegationFixture, time.Now)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	scans := &catalogScans{}
	f.deps.DB.AddQueryHook(scans)
	c := connectMCP(t, server, raw, version)
	id := f.refs["x"].ConnectionID
	callRead(t, c, "run_query", map[string]any{"connection_id": id, "sql": "SELECT 1"}, false)
	checkApply(t, c, changeArgs(id, false, "INSERT INTO edits VALUES (1)"), "applied", "", 0, 1)
	if scans.count.Load() != 0 || f.count(t, "SELECT count(*) FROM edits") != 1 {
		t.Fatal("unexpected catalog scan or missing auto-commit")
	}
	checkChangeTools(t, c, true, true)
	if scans.count.Load() != 1 {
		t.Fatal("expected one effective connection list")
	}
	checkModes(t, c, id, postgresModes...)
	batch := []string{"CREATE TABLE batch_edits (id int)", "INSERT INTO edits VALUES (2)", "DELETE FROM edits"}
	checkApply(t, c, changeArgs(id, false, batch...), "not_started", "confirmation_required", 3)
	if f.count(t, "SELECT count(*) FROM edits") != 1 {
		t.Fatal("unconfirmed batch changed rows")
	}
	checkApply(t, c, changeArgs(id, true, batch...), "applied", "", 0, 0, 1, 2)
	checkApply(t, c, changeArgs(id, false, "ALTER TABLE batch_edits ADD COLUMN extra int", "INSERT INTO edits VALUES (3)", "INSERT INTO missing_edits VALUES (91427)", "INSERT INTO edits VALUES (4)"), "rolled_back", "failed", 3)
	if f.count(t, "SELECT count(*) FROM edits") != 0 || f.count(t, "SELECT count(*) FROM information_schema.columns WHERE table_name='batch_edits'") != 1 {
		t.Fatal("unexpected row or schema state after rollback")
	}
	checkApply(t, c, changeArgs(id, false, "INSERT INTO edits VALUES (5)", "DROP TABLE batch_edits"), "not_started", "unsupported_change", 2)
	checkMCPAbortChange(t, f, c)
	checkMCPChangeAccess(t, f, server, c, version)
}

func checkMCPAbortChange(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	gate, err := f.admin.BeginTx(t.Context(), nil)
	mustFor(t)(err)
	defer func() { _ = gate.Rollback() }()
	_, err = gate.ExecContext(t.Context(), "SELECT pg_advisory_xact_lock(42)")
	mustFor(t)(err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	called := make(chan error, 1)
	args := changeArgs(f.refs["x"].ConnectionID, false, "INSERT INTO edits VALUES (3)", "INSERT INTO edits SELECT 2 FROM pg_advisory_xact_lock_shared(42)")
	go func() {
		_, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "apply_changes", Arguments: args})
		called <- err
	}()
	awaitBlockedAgents(t, f, 1)
	cancel()
	if !errors.Is(<-called, context.Canceled) {
		t.Fatal("change call not cancelled")
	}
	awaitBlockedAgents(t, f, 0)
	mustFor(t)(gate.Rollback())
	if f.count(t, "SELECT count(*) FROM edits") != 0 {
		t.Fatal("interrupted batch persisted")
	}
}

func checkMCPMySQL(t *testing.T, f *targetFixture, version string) {
	_, err := f.admin.ExecContext(t.Context(), "DROP TABLE IF EXISTS partial_edits; CREATE TABLE partial_edits (id int PRIMARY KEY) ENGINE=MyISAM")
	mustFor(t)(err)
	h, raw := mcpFixture(t, f.delegationFixture, time.Now)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	c := connectMCP(t, server, raw, version)
	id := f.refs["x"].ConnectionID
	checkModes(t, c, id, mysqlModes...)
	checkApply(t, c, changeArgs(id, false, "INSERT INTO partial_edits VALUES (1)", "INSERT INTO partial_edits VALUES (2)"), "not_started", "unsupported_change", 0)
	if f.count(t, "SELECT count(*) FROM partial_edits") != 0 {
		t.Fatal("unsupported batch started")
	}
	checkApply(t, c, changeArgs(id, false, "INSERT INTO partial_edits VALUES (91427),(91427)"), "unknown", "unknown", 1)
	if f.count(t, "SELECT count(*) FROM partial_edits WHERE id=91427") != 1 {
		t.Fatal("expected a partial auto-commit")
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	if len(events) != 1 || events[0].Action != "agent.action" || events[0].Metadata["result"] != "unknown" {
		t.Fatal("expected one action event for the single change")
	}
}
