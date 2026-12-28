package services

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/query"
)

func testBrowse(t *testing.T, c *sdk.ClientSession, id int64, database, schema string) {
	t.Helper()
	scope := []query.ScopeSegment{}
	browse := func(folder, kind, name string) query.TableRef {
		t.Helper()
		args := map[string]any{"connection_id": id, "scope": scope}
		var out struct {
			Folders []string
			Items   []query.TableRef
		}
		mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "browse_schema", args, false)), &out))
		if !slices.Contains(out.Folders, folder) {
			t.Fatalf("missing %s in %v", folder, out.Folders)
		}
		args["folder"] = folder
		body := callRead(t, c, "browse_schema", args, false)
		if strings.Contains(body, "attributes") || strings.Contains(body, "password") {
			t.Fatal("unexpected child metadata")
		}
		mustFor(t)(json.Unmarshal([]byte(body), &out))
		for _, ref := range out.Items {
			if ref.Name == name && ref.Kind == kind && slices.Equal(ref.Scope, scope) {
				return ref
			}
		}
		t.Fatalf("missing qualified %s in %s", name, folder)
		return query.TableRef{}
	}
	descend := func(ref query.TableRef) { scope = append(scope, query.ScopeSegment{Kind: ref.Kind, Name: ref.Name}) }
	descend(browse("databases", "database", database))
	if schema != "" {
		descend(browse("schemas", "schema", schema))
	}
	table := browse("tables", "table", "invoices")
	view := browse("views", "view", "open_invoices")
	desc := callRead(t, c, "describe_tables", map[string]any{"connection_id": id, "refs": []query.TableRef{table, view}}, false)
	if !strings.Contains(desc, "invoices_idx") || !strings.Contains(desc, "open_invoices") {
		t.Error("missing details")
	}
	descend(table)
	browse("columns", "column", "edit_id")
}

func TestBrowseNavigatorInventory(t *testing.T) {
	f := newDelegationFixture(t, newTestDeps(t))
	p := f.delegate(t, access.CredentialAPIKey)
	database := query.ScopeSegment{Kind: "database", Name: "Example DB"}
	schema := query.ScopeSegment{Kind: "schema", Name: "Sales"}
	db := []query.ScopeSegment{database}
	both := []query.ScopeSegment{database, schema}
	paths := map[string][]query.ScopeSegment{
		"postgres": both, "cockroachdb": both, "yugabyte": both, "neon": both, "supabase": both, "sqlserver": both,
		"mysql": db, "mariadb": db, "tidb": db, "sqlite": db, "oracle": {schema},
	}
	seen := 0
	for _, set := range engine.Engines() {
		if !set.Capabilities[engine.CapabilitySchemaNavigator] {
			continue
		}
		seen++
		driver := string(set.Engine.ID)
		t.Run(driver, func(t *testing.T) {
			path, ok := paths[driver]
			if !ok || set.Tree == nil {
				t.Fatal("missing navigator or expected path")
			}
			in := query.BrowseInput{ConnectionID: f.refs["x"].ConnectionID}
			f.table.exec("UPDATE connections SET driver=? WHERE id=?", driver, in.ConnectionID)
			for _, step := range append(slices.Clone(path), query.ScopeSegment{Kind: "table", Name: "Orders"}) {
				page, err := f.svc.Query.BrowseSchema(t.Context(), p, in)
				mustFor(t)(err)
				if !slices.Contains(page.Folders, step.Kind+"s") || len(page.Items) != 0 || page.Partial {
					t.Fatalf("unexpected grammar: %+v", page)
				}
				in.Scope = append(in.Scope, step)
			}
		})
	}
	if seen != len(paths) {
		t.Fatalf("registered navigators: %d", seen)
	}
	f.untouched(t)
}

func TestMCPBrowseLimits(t *testing.T) {
	deps := newTestDeps(t)
	deps.Config.MCP.SchemaLiveLoadsPerMinute = 1
	deps.Config.MCP.SchemaRequestsPerMinute = 5
	f := newActionFixture(t, deps, targetCredentials{"sqlite", filepath.Join(t.TempDir(), "target.db")}, "sqlite")
	f.useDriver(t, "sqlite")
	for i := range 21 {
		_, err := f.admin.ExecContext(t.Context(), fmt.Sprintf("CREATE TABLE \"Case / = %02d\" (id int)", i))
		mustFor(t)(err)
	}
	c := mcpReadClient(t, f)
	args := map[string]any{"connection_id": f.refs["x"].ConnectionID}
	callRead(t, c, "browse_schema", args, false)
	args["scope"] = []query.ScopeSegment{{Kind: "database", Name: "main"}}
	args["folder"] = "tables"
	var first, last query.BrowsePage
	body := callRead(t, c, "browse_schema", args, false)
	mustFor(t)(json.Unmarshal([]byte(body), &first))
	if !first.Partial || first.Reason != "item_limit" || len(first.Items) != 20 || first.NextOffset != 20 {
		t.Fatalf("first page: %+v", first)
	}
	args["offset"] = first.NextOffset
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "browse_schema", args, false)), &last))
	if last.Partial || last.NextOffset != 0 || len(last.Items) != 2 {
		t.Fatalf("last page: %+v", last)
	}
	names := map[string]bool{}
	for _, item := range append(first.Items, last.Items...) {
		names[item.Name] = true
	}
	for i := range 21 {
		if !names[fmt.Sprintf("Case / = %02d", i)] {
			t.Fatal("missing exact name")
		}
	}
	delete(args, "offset")
	args["folder"] = "views"
	if !strings.Contains(callRead(t, c, "browse_schema", args, true), "schema_live_rate") {
		t.Fatal("expected live limit")
	}
	args["folder"] = "tables"
	if callRead(t, c, "browse_schema", args, false) != body {
		t.Fatal("changed cached page")
	}
	if !strings.Contains(callRead(t, c, "browse_schema", args, true), "schema_request_rate") {
		t.Fatal("expected request limit")
	}
}

func TestMCPBrowseSQLite(t *testing.T) {
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"sqlite", filepath.Join(t.TempDir(), "target.db")}, "sqlite")
	f.useDriver(t, "sqlite")
	for _, sql := range []string{"CREATE TABLE invoices(id int PRIMARY KEY,edit_id int)", "CREATE INDEX invoices_idx ON invoices(edit_id)", "CREATE VIEW open_invoices AS SELECT id FROM invoices"} {
		_, err := f.admin.ExecContext(t.Context(), sql)
		mustFor(t)(err)
	}
	c := mcpReadClient(t, f)
	id := f.refs["x"].ConnectionID
	testBrowse(t, c, id, "main", "")
	if !strings.Contains(callRead(t, c, "browse_schema", map[string]any{"connection_id": f.refs["z"].ConnectionID}, true), "not_available") {
		t.Error("ungranted root")
	}
	f.table.exec("UPDATE role_bindings SET expires_at=? WHERE resource_type='connection' AND resource_id=?", time.Now().Add(-time.Minute), id)
	if !strings.Contains(callRead(t, c, "browse_schema", map[string]any{"connection_id": id, "folder": "databases"}, true), "not_available") {
		t.Error("served cached folder after access removal")
	}
}
