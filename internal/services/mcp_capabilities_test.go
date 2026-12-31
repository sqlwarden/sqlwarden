package services

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/mcp"
)

var postgresModes = []string{"analyze_query", "single_read", "plain_explain", "auto_commit_dml", "auto_commit_ddl", "may_require_confirmation", "atomic_batch_eligible", "read_only_session", "write_transaction", "transactional_ddl"}
var mysqlModes = []string{"analyze_query", "single_read", "plain_explain", "auto_commit_dml", "auto_commit_ddl", "may_require_confirmation", "read_only_session", "write_transaction"}

func checkModes(t *testing.T, c *sdk.ClientSession, id int64, enabled ...string) {
	t.Helper()
	var result struct {
		Items []struct {
			ID                                   int64
			Name, Workspace, Environment, Driver string
			Operations                           []string
			Capabilities                         map[string]bool
		}
	}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "list_connections", map[string]any{}, false)), &result))
	for _, item := range result.Items {
		if item.ID != id {
			continue
		}
		if item.Name == "" || item.Workspace == "" || item.Environment != "Production" || item.Driver == "" || len(item.Operations) == 0 {
			t.Fatal("missing connection labels or operations")
		}
		want := map[string]bool{}
		for _, mode := range postgresModes {
			want[mode] = slices.Contains(enabled, mode)
		}
		if !maps.Equal(item.Capabilities, want) {
			t.Errorf("%s %v: capabilities = %v, want %v", item.Driver, item.Operations, item.Capabilities, want)
		}
		return
	}
	t.Fatalf("missing connection %d", id)
}

func TestMCPCapabilities(t *testing.T) {
	f := newDelegationFixture(t, newTestDeps(t))
	h, raw := mcpFixture(t, f, time.Now)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	c := connectMCP(t, server, raw, mcpVersions[0])
	id := f.refs["x"].ConnectionID
	checkModes(t, c, f.refs["v"].ConnectionID, "single_read", "plain_explain", "read_only_session")
	single := []string{"single_read", "auto_commit_dml", "auto_commit_ddl", "may_require_confirmation"}
	plans := append(slices.Clone(single), "plain_explain")
	reads := append(slices.Clone(plans), "read_only_session")
	manual := append(slices.Clone(plans), "write_transaction")
	manualRead := append(slices.Clone(reads), "write_transaction")
	batches := append(slices.Clone(manualRead), "atomic_batch_eligible")
	oracle := append(slices.Clone(single), "read_only_session", "write_transaction")
	for _, tc := range []struct {
		driver string
		modes  []string
	}{
		{"postgres", postgresModes}, {"mysql", mysqlModes}, {"neon", nil}, {"supabase", nil}, {"missing", nil},
		{"sqlite", batches}, {"cockroachdb", manualRead}, {"yugabyte", manualRead},
		{"mariadb", manualRead}, {"tidb", manual}, {"oracle", oracle}, {"sqlserver", manual},
	} {
		f.table.exec("UPDATE connections SET driver=? WHERE id=?", tc.driver, id)
		checkModes(t, c, id, tc.modes...)
	}
	if len(f.denied.reasons) != 0 {
		t.Fatal("listing recorded a denial")
	}
	f.untouched(t)
}

type denySchemaChanges struct{ access.PolicyEvaluator }

func (denySchemaChanges) RestrictsRoleBindings() {}
func (d denySchemaChanges) Can(ctx context.Context, accountID, orgID int64, owner, kind string, id int64, permission string) bool {
	return permission != access.PermConnDDL && permission != access.PermConnExecute && d.PolicyEvaluator.Can(ctx, accountID, orgID, owner, kind, id, permission)
}

func TestMCPCapabilitiesRestricted(t *testing.T) {
	deps := newTestDeps(t)
	deps.Policy = denySchemaChanges{deps.Enforcer}
	f := newDelegationFixture(t, deps)
	f.bind(t, "x", access.PermConnDQL)
	f.bind(t, "x", access.PermConnDML)
	g := f.grant(access.CredentialOAuthToken)
	id := f.refs["x"].ConnectionID
	for _, ops := range [][]string{{access.PermConnDQL}, {access.PermConnExecute}} {
		tok := identity.VerifiedToken{AccountID: f.alice, Kind: access.CredentialOAuthToken, ID: "token", GrantID: g.ID, ClientID: g.ClientID, Resource: g.Resource, ExpiresAt: g.ExpiresAt, Operations: ops}
		cfg := mcp.Config{Authentication: identity.MCPAuthentication{Accounts: deps.DB, Resource: g.Resource, Grants: identity.PersonalAccessTokens{DB: deps.DB, Now: time.Now}, Now: time.Now, Verifiers: []identity.TokenVerifier{fixedVerifier{tok}}},
			Attributes: func(*http.Request) access.RequestAttributes { return access.RequestAttributes{Time: time.Now()} }, Permissions: f.svc.Catalog.DelegatedPermissions}
		server := httptest.NewServer(mcp.NewHandler(cfg, mcp.Tools(f.svc.Catalog, f.svc.Query)...))
		t.Cleanup(server.Close)
		c := connectMCP(t, server, "test", mcpVersions[0])
		if ops[0] == access.PermConnDQL {
			checkModes(t, c, id, "single_read", "plain_explain", "read_only_session")
			checkHiddenApply(t, c, id)
		} else {
			checkModes(t, c, id, "single_read", "plain_explain", "read_only_session", "auto_commit_dml", "may_require_confirmation", "atomic_batch_eligible", "write_transaction", "analyze_query")
			if len(f.denied.reasons) != 0 {
				t.Fatal("listing recorded a denial")
			}
			checkApply(t, c, changeArgs(id, false, "CREATE TABLE edits (id int)"), "not_started", "not_available", 0)
		}
	}
	f.untouched(t)
}
