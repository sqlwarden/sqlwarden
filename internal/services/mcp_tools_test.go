package services

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/token"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
)

var agentDrivers = []string{"postgres", "mysql", "mariadb", "cockroachdb", "yugabyte", "tidb", "sqlite", "sqlserver", "oracle", "neon", "supabase"}

var sessionModes = []string{"read_only", "write_auto", "write_manual"}

func toolNames(t *testing.T, c *sdk.ClientSession) []string {
	t.Helper()
	list, err := c.ListTools(t.Context(), nil)
	mustFor(t)(err)
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func listedSupport(t *testing.T, c *sdk.ClientSession, id int64) (query.ToolSupport, string) {
	t.Helper()
	var list struct {
		Items []struct {
			ID      int64
			Support json.RawMessage
		}
	}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "list_connections", map[string]any{}, false)), &list))
	for _, item := range list.Items {
		if item.ID == id {
			var support query.ToolSupport
			mustFor(t)(json.Unmarshal(item.Support, &support))
			return support, string(item.Support)
		}
	}
	t.Fatalf("missing connection %d", id)
	return query.ToolSupport{}, ""
}

// grantClient connects with a grant limited to operations, or with a token that
// has only the operations of the grant.
func grantClient(t *testing.T, f *delegationFixture, server *httptest.Server, version string, operations ...string) *sdk.ClientSession {
	t.Helper()
	g := f.table.get(string(access.CredentialAPIKey))
	g.ID, g.Operations = "limited-"+strings.Join(operations, "-"), operations
	f.table.put(g)
	raw := identity.GeneratePersonalAccessToken()
	f.table.exec("INSERT INTO personal_access_tokens (id,grant_id,label,token_hash,suffix,created_at) VALUES (?,?,?,?,?,?)", g.ID, g.ID, g.ID, token.Hash(raw), raw[len(raw)-4:], time.Now())
	return connectMCP(t, server, raw, version)
}

func toolServer(t *testing.T, f *delegationFixture) (*httptest.Server, string) {
	t.Helper()
	h, raw := mcpFixture(t, f, time.Now)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return server, raw
}

// Discovery and calls must agree for each engine: a tool that is unavailable is
// refused before the target opens.
func TestMCPToolSupport(t *testing.T) {
	for _, set := range engine.Engines() {
		if set.Capabilities[engine.CapabilityReadOnly] && !slices.Contains(agentDrivers, string(set.Engine.ID)) {
			t.Errorf("engine %s is not covered", set.Engine.ID)
		}
	}
	for _, driver := range agentDrivers {
		for _, version := range mcpVersions {
			t.Run(driver+"/"+version, func(t *testing.T) {
				f := newDelegationFixture(t, newTestDeps(t))
				f.table.exec("UPDATE connections SET driver=?", driver)
				server, raw := toolServer(t, f)
				c := connectMCP(t, server, raw, version)
				id := f.refs["x"].ConnectionID
				support, _ := listedSupport(t, c, id)
				names := toolNames(t, c)
				checkExecutionToolDiscovery(t, names, support)
				if len(f.denied.reasons) != 0 || len(f.runtime.opens) != 0 {
					t.Fatal("discovery recorded a denial or opened the target")
				}
				insert := "INSERT INTO edits VALUES (1)"
				checkOpens(t, f, c, support.RunQuery, "read_unsupported", "run_query", map[string]any{"connection_id": id, "sql": "SELECT 1"})
				checkOpens(t, f, c, support.ApplyChange, "unsupported_change", "apply_changes", changeArgs(id, false, insert))
				checkOpens(t, f, c, support.ExplainQuery, "explain_unavailable", "explain_query", map[string]any{"connection_id": id, "sql": "SELECT 1"})
				checkOpens(t, f, c, support.ApplyChange, "unsupported_change", "apply_change", map[string]any{"connection_id": id, "sql": insert})
				checkOpens(t, f, c, support.ApplyBatch, "unsupported_change", "apply_batch", map[string]any{"connection_id": id, "statements": []string{insert, insert}})
				for mode, got := range map[string]query.Support{"read_only": support.OpenSession.ReadOnly, "write_auto": support.OpenSession.WriteAuto, "write_manual": support.OpenSession.WriteManual} {
					checkOpens(t, f, c, got, `"code":"unsupported"`, "open_session", map[string]any{"connection_id": id, "mode": mode})
				}
			})
		}
	}
}

func checkExecutionToolDiscovery(t *testing.T, names []string, support query.ToolSupport) {
	t.Helper()
	canOpen := support.OpenSession.ReadOnly
	if support.OpenSession.WriteAuto == query.ToolSupported {
		canOpen = query.ToolSupported
	}
	for name, want := range map[string]query.Support{
		"run_query": support.RunQuery, "explain_query": support.ExplainQuery, "analyze_query": support.AnalyzeQuery,
		"apply_change": support.ApplyChange, "apply_changes": support.ApplyChange, "apply_batch": support.ApplyBatch,
		// This fixture gives the named and legacy forms the same access.
		"open_session": canOpen, "execute_in_session": canOpen,
		"commit": canOpen, "rollback": canOpen, "list_sessions": canOpen, "close_session": canOpen,
	} {
		if slices.Contains(names, name) != (want != query.ToolUnavailable) {
			t.Errorf("%s: support %q, listed %v", name, want, names)
		}
	}
}

// checkOpens expects one attempt to open the target only if the tool is available.
func checkOpens(t *testing.T, f *delegationFixture, c *sdk.ClientSession, support query.Support, code, name string, args map[string]any) {
	t.Helper()
	f.runtime.opens = nil
	body := callRead(t, c, name, args, true)
	want := 1
	if support == query.ToolUnavailable {
		want = 0
		if !strings.Contains(body, code) {
			t.Errorf("%s %v: %s, want %s", name, args["mode"], body, code)
		}
	}
	if len(f.runtime.opens) != want {
		t.Errorf("%s %v: opened %d times, want %d", name, args["mode"], len(f.runtime.opens), want)
	}
}

func TestMCPToolDiscoveryMultipleConnections(t *testing.T) {
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newDelegationFixture(t, newTestDeps(t))
			// The remaining PostgreSQL connection grants Alice only conn:dql.
			f.table.exec("UPDATE connections SET driver='neon' WHERE id=?", f.refs["x"].ConnectionID)
			server, raw := toolServer(t, f)
			c := connectMCP(t, server, raw, version)
			checkChangeTools(t, c, true, false)
			if len(f.runtime.opens) != 0 || len(f.denied.reasons) != 0 {
				t.Fatal("discovery opened a target or recorded a denial")
			}
		})
	}
}

func TestMCPToolSupportWire(t *testing.T) {
	f := newDelegationFixture(t, newTestDeps(t))
	server, raw := toolServer(t, f)
	c := connectMCP(t, server, raw, mcpVersions[0])
	_, wire := listedSupport(t, c, f.refs["x"].ConnectionID)
	const want = `{"run_query":"supported","explain_query":"supported","analyze_query":"conditional","apply_change":"supported","apply_batch":"supported","open_session":{"read_only":"supported","write_auto":"supported","write_manual":"conditional","native":"unavailable"},"execute_native":"unavailable"}`
	var got, expected map[string]any
	mustFor(t)(json.Unmarshal([]byte(wire), &got))
	mustFor(t)(json.Unmarshal([]byte(want), &expected))
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(expected)
	if string(a) != string(b) {
		t.Errorf("support %s, want %s", a, b)
	}
}

func TestMCPToolPermissions(t *testing.T) {
	const insert = "INSERT INTO edits VALUES (1)"
	dql, dml, ddl := access.PermConnDQL, access.PermConnDML, access.PermConnDDL
	for _, version := range mcpVersions {
		f := newDelegationFixture(t, newTestDeps(t))
		server, _ := toolServer(t, f)
		id := f.refs["x"].ConnectionID
		for _, tc := range []struct {
			operations []string
			listed     []string
			modes      []string
		}{
			{[]string{access.PermConnRead}, nil, nil},
			{[]string{dql}, []string{"explain_query", "run_query"}, sessionModes[:1]},
			{[]string{dml}, []string{"apply_change", "apply_changes"}, nil},
			{[]string{ddl}, []string{"apply_change", "apply_changes"}, nil},
			{[]string{dql, dml}, []string{"analyze_query", "apply_batch", "apply_change", "apply_changes", "explain_query", "run_query"}, sessionModes},
			{[]string{access.PermConnExecute}, []string{"analyze_query", "apply_batch", "apply_change", "apply_changes", "explain_query", "run_query"}, sessionModes},
		} {
			c := grantClient(t, f, server, version, tc.operations...)
			var got []string
			for _, name := range toolNames(t, c) {
				if slices.Contains([]string{"analyze_query", "apply_batch", "apply_change", "apply_changes", "explain_query", "run_query"}, name) {
					got = append(got, name)
				}
			}
			if !slices.Equal(got, tc.listed) {
				t.Errorf("%v: tools %v, want %v", tc.operations, got, tc.listed)
			}
			if len(tc.listed) == 0 {
				continue
			}
			for _, mode := range sessionModes {
				support := query.ToolUnavailable
				if slices.Contains(tc.modes, mode) {
					support = query.ToolSupported
				}
				checkOpens(t, f, c, support, "not_available", "open_session", map[string]any{"connection_id": id, "mode": mode})
			}
			if slices.Equal(tc.operations, []string{dml}) {
				if !slices.Contains(toolNames(t, c), "open_session") {
					t.Fatal("the legacy writable session form still qualifies for discovery")
				}
				checkOpens(t, f, c, query.ToolUnavailable, "not_available", "apply_batch", map[string]any{"connection_id": id, "statements": []string{insert}})
				// The earlier forms still need only conn:dml.
				checkOpens(t, f, c, query.ToolSupported, "", "open_session", map[string]any{"connection_id": id, "access": "read_write"})
				checkOpens(t, f, c, query.ToolSupported, "", "apply_changes", changeArgs(id, false, insert, insert))
			}
		}
	}
}

func TestMCPToolReadOnlyCap(t *testing.T) {
	for _, driver := range []string{"postgres", "oracle"} {
		t.Run(driver, func(t *testing.T) {
			f := newDelegationFixture(t, newTestDeps(t))
			server, raw := toolServer(t, f)
			c := connectMCP(t, server, raw, mcpVersions[0])
			id := f.refs["x"].ConnectionID
			f.table.exec("UPDATE connections SET driver=? WHERE id=?", driver, id)
			f.table.exec("UPDATE organization_runtime_settings SET mcp_read_only=TRUE WHERE org_id=?", f.orgA)
			checkChangeTools(t, c, true, false)
			support, _ := listedSupport(t, c, id)
			want := query.DelegatedTools(driver, []string{access.PermConnDQL})
			if support != want || support.OpenSession.WriteManual != query.ToolUnavailable {
				t.Errorf("support under a read-only cap = %+v, want %+v", support, want)
			}
			for _, mode := range sessionModes[1:] {
				checkOpens(t, f, c, query.ToolUnavailable, "not_available", "open_session", map[string]any{"connection_id": id, "mode": mode})
			}
			checkOpens(t, f, c, want.OpenSession.ReadOnly, "", "open_session", map[string]any{"connection_id": id, "mode": "read_only"})
		})
	}
}

func TestMCPSessionArguments(t *testing.T) {
	for _, version := range mcpVersions {
		f := newDelegationFixture(t, newTestDeps(t))
		server, raw := toolServer(t, f)
		c := connectMCP(t, server, raw, version)
		id := f.refs["x"].ConnectionID
		for _, tc := range []struct {
			args map[string]any
			code string // empty if the target opens
		}{
			{map[string]any{"mode": "write_auto", "access": "read_write"}, "invalid_arguments"},
			{map[string]any{"mode": "read_only", "access": "read_only"}, "invalid_arguments"},
			{map[string]any{"mode": "write_manual", "commit_mode": "manual"}, "invalid_arguments"},
			{map[string]any{"mode": "read_only", "access": "", "commit_mode": ""}, "invalid_arguments"},
			{map[string]any{"mode": "read_write"}, "invalid_arguments"},
			{map[string]any{"mode": ""}, "invalid_arguments"},
			{map[string]any{"mode": nil, "access": "read_only"}, "invalid_arguments"},
			{map[string]any{"access": "read_write", "commit_mode": nil}, "invalid_arguments"},
			{map[string]any{"commit_mode": "manual"}, "invalid_arguments"},
			{map[string]any{}, "invalid_arguments"},
			{map[string]any{"access": ""}, `"code":"unsupported"`},
			{map[string]any{"access": "write_auto"}, `"code":"unsupported"`},
			{map[string]any{"access": "read_only", "commit_mode": "manual"}, `"code":"unsupported"`},
			{map[string]any{"access": "read_write", "commit_mode": ""}, ""},
			{map[string]any{"access": "read_write", "commit_mode": "manual"}, ""},
			{map[string]any{"access": "read_only"}, ""},
			{map[string]any{"mode": "write_manual"}, ""},
		} {
			tc.args["connection_id"] = id
			support := query.ToolSupported
			if tc.code != "" {
				support = query.ToolUnavailable
			}
			checkOpens(t, f, c, support, tc.code, "open_session", tc.args)
		}
	}
}

func TestMCPToolSchemas(t *testing.T) {
	f := newDelegationFixture(t, newTestDeps(t))
	server, raw := toolServer(t, f)
	for _, version := range mcpVersions {
		list, err := connectMCP(t, server, raw, version).ListTools(t.Context(), nil)
		mustFor(t)(err)
		for _, tc := range []struct {
			name, required        string
			properties            string
			readOnly, destructive bool
		}{
			{"apply_batch", "connection_id statements", "confirm_unsafe connection_id statements", false, true},
			{"apply_change", "connection_id sql", "confirm_unsafe connection_id sql", false, true},
			{"apply_changes", "connection_id statements", "confirm_unsafe connection_id statements", false, true},
			{"explain_query", "connection_id sql", "connection_id sql", true, false},
			{"open_session", "connection_id", "access commit_mode connection_id mode", false, false},
			{"run_query", "connection_id sql", "connection_id explain max_rows sql", true, false},
		} {
			i := slices.IndexFunc(list.Tools, func(tool *sdk.Tool) bool { return tool.Name == tc.name })
			if i < 0 {
				t.Fatalf("missing %s", tc.name)
			}
			var schema struct {
				Required   []string
				Properties map[string]struct {
					Type any
					Enum []string
				}
				Additional any `json:"additionalProperties"`
			}
			data, err := json.Marshal(list.Tools[i].InputSchema)
			mustFor(t)(err)
			mustFor(t)(json.Unmarshal(data, &schema))
			var properties []string
			for name := range schema.Properties {
				properties = append(properties, name)
			}
			slices.Sort(properties)
			slices.Sort(schema.Required)
			if strings.Join(schema.Required, " ") != tc.required || strings.Join(properties, " ") != tc.properties || schema.Additional == nil {
				t.Errorf("%s schema: %s", tc.name, data)
			}
			if tc.name == "open_session" && (!slices.Equal(schema.Properties["mode"].Enum, append(slices.Clone(sessionModes), "native")) || schema.Properties["access"].Type != "string") {
				t.Errorf("open_session modes: %s", data)
			}
			if a := list.Tools[i].Annotations; a.ReadOnlyHint != tc.readOnly || *a.DestructiveHint != tc.destructive {
				t.Errorf("%s: wrong annotations", tc.name)
			}
		}
	}
}

func TestMCPToolsSQLite(t *testing.T) {
	for _, version := range mcpVersions {
		f := newActionFixture(t, newTestDeps(t), targetCredentials{"sqlite", filepath.Join(t.TempDir(), "target.db")}, "sqlite")
		f.useDriver(t, "sqlite")
		c := sessionClient(t, f, version)
		id := f.refs["x"].ConnectionID
		_, err := f.admin.ExecContext(t.Context(), "INSERT INTO edits VALUES (91427)")
		mustFor(t)(err)
		plan := callRead(t, c, "explain_query", map[string]any{"connection_id": id, "sql": "SELECT id FROM edits"}, false)
		if !strings.Contains(plan, "SCAN") || strings.Contains(plan, "91427") {
			t.Fatalf("not an estimated plan: %s", plan)
		}
		checkSingleChange(t, f, c)
		checkSQLiteNamedBatch(t, f, c)
	}
}

func checkSQLiteNamedBatch(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	args := func(sql ...string) map[string]any { return map[string]any{"connection_id": id, "statements": sql} }
	body := callRead(t, c, "apply_batch", args("INSERT INTO edits VALUES (20)", "UPDATE edits SET id=21 WHERE id=20"), false)
	if !strings.Contains(body, `"outcome":"applied"`) || f.count(t, "SELECT count(*) FROM edits WHERE id=21") != 1 {
		t.Fatalf("SQLite batch did not commit: %s", body)
	}
	body = callRead(t, c, "apply_batch", args("INSERT INTO edits VALUES (22)", "INSERT INTO missing_edits VALUES (1)"), true)
	if !strings.Contains(body, `"outcome":"rolled_back"`) || f.count(t, "SELECT count(*) FROM edits WHERE id=22") != 0 {
		t.Fatalf("SQLite batch did not roll back: %s", body)
	}
	checkOneRefusal(t, c, "apply_batch", args("INSERT INTO edits VALUES (22)", "ALTER TABLE edits ADD COLUMN extra int"), "unsupported_change")
	checkOneRefusal(t, c, "apply_batch", args("INSERT INTO edits VALUES (22)", "SELECT 1"), "unsupported_change")
}

func checkOneRefusal(t *testing.T, c *sdk.ClientSession, name string, args map[string]any, code string) {
	t.Helper()
	if body := callRead(t, c, name, args, true); !strings.Contains(body, code) || strings.Contains(body, "edits") {
		t.Errorf("%s: %s, want %s", name, body, code)
	}
}

func checkSingleChange(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	id := f.refs["x"].ConnectionID
	before := f.count(t, "SELECT count(*) FROM edits")
	body := callRead(t, c, "apply_change", map[string]any{"connection_id": id, "sql": "INSERT INTO edits VALUES (5)"}, false)
	if !strings.Contains(body, `"outcome":"applied"`) || !strings.Contains(body, `"rows_affected":[1]`) || f.count(t, "SELECT count(*) FROM edits") != before+1 {
		t.Fatalf("change: %s", body)
	}
	checkOneRefusal(t, c, "apply_change", map[string]any{"connection_id": id, "sql": "DELETE FROM edits"}, "confirmation_required")
	checkOneRefusal(t, c, "apply_change", map[string]any{"connection_id": id, "sql": "SELECT 1"}, "unsupported_change")
	checkOneRefusal(t, c, "apply_change", map[string]any{"connection_id": id, "sql": "INSERT INTO edits VALUES (6); INSERT INTO edits VALUES (7)"}, "unsupported_change")
	checkOneRefusal(t, c, "apply_change", map[string]any{"connection_id": id, "sql": " "}, "invalid_arguments")
	if f.count(t, "SELECT count(*) FROM edits") != before+1 {
		t.Fatal("a refused change ran")
	}
}

func TestMCPToolsPostgres(t *testing.T) {
	dsn := startTarget(t)
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newTargetFixture(t, newTestDeps(t), dsn)
			c := sessionClient(t, f, version)
			id := f.refs["x"].ConnectionID
			// The function would add a row if the query ran.
			_, err := f.admin.ExecContext(t.Context(), `CREATE OR REPLACE FUNCTION write_edit() RETURNS int LANGUAGE plpgsql AS $$ BEGIN INSERT INTO edits VALUES (4); RETURN 1; END $$`)
			mustFor(t)(err)
			plan := callRead(t, c, "explain_query", map[string]any{"connection_id": id, "sql": "SELECT write_edit()"}, false)
			if !strings.Contains(plan, "cost=") || strings.Contains(plan, "actual time") {
				t.Fatalf("not an estimated plan: %s", plan)
			}
			checkNativeColumnError(t, c, id, "does not exist")
			checkSingleChange(t, f, c)
			batch := func(sql ...string) map[string]any {
				return map[string]any{"connection_id": id, "statements": sql}
			}
			body := callRead(t, c, "apply_batch", batch("INSERT INTO edits VALUES (10)", "UPDATE edits SET id=11 WHERE id=10"), false)
			if !strings.Contains(body, `"rows_affected":[1,1]`) || f.count(t, "SELECT count(*) FROM edits WHERE id=11") != 1 {
				t.Fatalf("batch: %s", body)
			}
			failed := callRead(t, c, "apply_batch", batch("INSERT INTO edits VALUES (12)", "INSERT INTO missing_edits VALUES (1)"), true)
			if !strings.Contains(failed, "rolled_back") || f.count(t, "SELECT count(*) FROM edits WHERE id=12") != 0 {
				t.Fatalf("failed batch: %s", failed)
			}
			checkOneRefusal(t, c, "apply_batch", batch("INSERT INTO edits VALUES (12)", "ALTER TABLE edits ADD COLUMN extra int"), "unsupported_change")
			checkOneRefusal(t, c, "apply_batch", batch("INSERT INTO edits VALUES (12)", "SELECT 1"), "unsupported_change")
			checkSessionModes(t, f, c)
		})
	}
}

func TestMCPToolDiscoveryOwnedCleanup(t *testing.T) {
	dsn := startTarget(t)
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newTargetFixture(t, newTestDeps(t), dsn)
			checkDiscoveryOwnedCleanup(t, f, version)
		})
	}
}

func checkDiscoveryOwnedCleanup(t *testing.T, f *targetFixture, version string) {
	t.Helper()
	server, raw := toolServer(t, f.delegationFixture)
	owner := connectMCP(t, server, raw, version)
	other := grantClient(t, f.delegationFixture, server, version, access.PermConnExecute)
	var opened query.AgentStatus
	body := callRead(t, owner, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": "write_manual"}, false)
	mustFor(t)(json.Unmarshal([]byte(body), &opened))
	args := map[string]any{"session_id": opened.ID}
	callRead(t, owner, "execute_in_session", map[string]any{"session_id": opened.ID, "sql": "INSERT INTO edits VALUES (17)"}, false)

	// Discovery sees no session-capable connection while the runtime still owns the session.
	f.table.exec("UPDATE connections SET driver='neon'")
	for _, name := range []string{"open_session", "execute_in_session", "commit"} {
		if slices.Contains(toolNames(t, owner), name) {
			t.Errorf("an existing session must not advertise %s for an unavailable connection", name)
		}
	}
	ownedNames, otherNames := toolNames(t, owner), toolNames(t, other)
	for _, name := range []string{"list_sessions", "rollback", "close_session"} {
		if !slices.Contains(ownedNames, name) || slices.Contains(otherNames, name) {
			t.Errorf("%s should stay listed only for the grant that owns the session", name)
		}
	}

	f.table.exec("UPDATE connections SET driver='postgres'")
	if !strings.Contains(callRead(t, owner, "list_sessions", map[string]any{}, false), opened.ID) {
		t.Fatal("listing lost the owned session")
	}
	callRead(t, owner, "rollback", args, false)
	callRead(t, owner, "close_session", args, false)
	if f.count(t, "SELECT count(*) FROM edits WHERE id=17") != 0 {
		t.Fatal("the pending change was not rolled back")
	}
}

func TestMCPToolsMySQL(t *testing.T) {
	container, err := tcmysql.Run(t.Context(), "mysql:8.0.36")
	testcontainers.CleanupContainer(t, container)
	mustFor(t)(err)
	dsn, err := container.ConnectionString(t.Context(), "multiStatements=true")
	mustFor(t)(err)
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newActionFixture(t, newTestDeps(t), targetCredentials{"mysql", dsn}, "mysql")
			f.useDriver(t, "mysql")
			c := sessionClient(t, f, version)
			id := f.refs["x"].ConnectionID
			plan := callRead(t, c, "explain_query", map[string]any{"connection_id": id, "sql": "SELECT id FROM edits"}, false)
			if !strings.Contains(plan, "select_type") || strings.Contains(plan, "actual time") {
				t.Fatalf("not an estimated plan: %s", plan)
			}
			checkNativeColumnError(t, c, id, "Unknown column")
			checkSingleChange(t, f, c)
			checkOneRefusal(t, c, "apply_batch", map[string]any{"connection_id": id, "statements": []string{"INSERT INTO edits VALUES (1)"}}, "unsupported_change")
			checkSessionModes(t, f, c)
		})
	}
}

func checkSessionModes(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	t.Helper()
	const insert = "INSERT INTO edits VALUES (31)"
	rows := func() int { return f.count(t, "SELECT count(*) FROM edits WHERE id=31") }
	for _, mode := range sessionModes {
		var opened struct {
			ID           string `json:"session_id"`
			Access, Mode string
		}
		body := callRead(t, c, "open_session", map[string]any{"connection_id": f.refs["x"].ConnectionID, "mode": mode}, false)
		mustFor(t)(json.Unmarshal([]byte(body), &opened))
		session := map[string]any{"session_id": opened.ID}
		exec := func(sql string, fail bool) string {
			return callRead(t, c, "execute_in_session", map[string]any{"session_id": opened.ID, "sql": sql}, fail)
		}
		exec("SELECT id FROM edits", false)
		if out := exec("SELECT 'a; b' AS note", false); !strings.Contains(out, "a; b") {
			t.Fatalf("literal did not round trip: %s", out)
		}
		refuseCall(t, c, "execute_in_session", map[string]any{"session_id": opened.ID, "sql": "SELECT 'a; b'; SELECT 2"}, "unsupported")
		before := rows()
		exec(insert, mode == "read_only")
		switch mode {
		case "write_manual":
			if opened.Mode != "manual" || rows() != before {
				t.Fatal("manual change saved before commit")
			}
			callRead(t, c, "rollback", session, false)
			exec(insert, false)
			callRead(t, c, "commit", session, false)
			if rows() != before+1 {
				t.Fatal("commit did not save one change")
			}
		default:
			for _, op := range []string{"commit", "rollback"} {
				checkOneRefusal(t, c, op, session, `"code":"unsupported"`)
			}
			want := before
			if mode == "write_auto" {
				want++
			}
			if opened.Mode != "auto" || rows() != want {
				t.Fatalf("%s saved %d changes, want %d", mode, rows()-before, want-before)
			}
		}
		if !strings.Contains(callRead(t, c, "list_sessions", map[string]any{}, false), opened.ID) {
			t.Fatal("missing owned session")
		}
		callRead(t, c, "close_session", session, false)
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	for _, e := range events {
		if e.Metadata["grant_id"] == "" || e.Actor.SubjectID == nil || *e.Actor.SubjectID != f.alice {
			t.Fatal("wrong event owner")
		}
	}
}
