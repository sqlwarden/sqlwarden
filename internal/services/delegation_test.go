package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/exports"
	"github.com/sqlwarden/internal/files"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/jobs"
	"github.com/sqlwarden/internal/keyrotation"
	"github.com/sqlwarden/internal/orgs"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/rbac"
	"github.com/sqlwarden/internal/settings"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

const delegatedAudience = "https://mcp.example.com"

var delegatedKinds = []access.CredentialKind{access.CredentialAPIKey, access.CredentialOAuthToken}

type grantTable struct {
	t   *testing.T
	db  *database.DB
	err error
}

func (g *grantTable) GetGrant(ctx context.Context, id string) (access.Grant, bool, error) {
	if g.err != nil {
		return access.Grant{}, false, g.err
	}
	return g.db.GetGrant(ctx, id)
}

func (g *grantTable) get(id string) access.Grant {
	grant, found, err := g.db.GetGrant(g.t.Context(), id)
	if err != nil || !found {
		g.t.Fatal("missing grant", err)
	}
	return grant
}

func (g *grantTable) exec(query string, args ...any) {
	g.t.Helper()
	_, err := g.db.ExecContext(g.t.Context(), query, args...)
	mustFor(g.t)(err)
}

func (g *grantTable) put(grant access.Grant) {
	g.exec("DELETE FROM access_grants WHERE id = ?", grant.ID)
	g.exec(`INSERT INTO access_grants (id, account_id, org_id, resource, client_id, created_at, expires_at, revoked_at, max_rows, max_bytes, max_duration_ns)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, grant.ID, grant.AccountID, grant.OrgID, grant.Resource, grant.ClientID, time.Now(), grant.ExpiresAt, grant.RevokedAt, grant.MaxRows, grant.MaxBytes, int64(grant.MaxDuration))
	for _, id := range grant.ConnectionIDs {
		g.exec("INSERT INTO grant_selections (grant_id, kind, resource_id) VALUES (?, 'connection', ?) ON CONFLICT DO NOTHING", grant.ID, id)
	}
	for _, permission := range grant.Operations {
		g.exec("INSERT INTO grant_permissions (grant_id, permission) VALUES (?, ?)", grant.ID, permission)
	}
}

type fixedVerifier struct{ token identity.VerifiedToken }

func (v fixedVerifier) Verify(context.Context, string) (identity.VerifiedToken, bool, error) {
	return v.token, true, nil
}

// browserRuntime holds one browser database session. A call of a method it does
// not define panics, so a test that passes proves the runtime was not used.
type browserRuntime struct {
	execution.Runtime
	calls, queries int
	opens          []execution.OpenRequest
}

var errNoTarget = errors.New("no target database")

func (r *browserRuntime) Open(_ context.Context, req execution.OpenRequest) (execution.SessionInfo, error) {
	r.opens = append(r.opens, req)
	return execution.SessionInfo{}, errNoTarget
}

// RevocationCount is a process-wide counter that Connect reads before it
// authorizes. It uses no database session.
func (*browserRuntime) RevocationCount() uint64 { return 0 }

func (r *browserRuntime) Get(_ context.Context, sc execution.Scope, id execution.SessionID) (execution.SessionInfo, error) {
	r.calls++
	return execution.SessionInfo{ID: id, Scope: sc}, nil
}

func (r *browserRuntime) Query(context.Context, execution.Scope, execution.QueryRequest) (execution.QueryResult, error) {
	r.calls++
	r.queries++
	return execution.QueryResult{Result: &result.ResultSet{}}, nil
}

// unusedCredentials panics when a secret is described, resolved or revealed.
type unusedCredentials struct{ credentials.Provider }

type deniedEvents struct{ reasons []string }

func (d *deniedEvents) Write(_ context.Context, e audit.Event) error {
	if e.Action == audit.ActionAccessDenied {
		d.reasons = append(d.reasons, e.DecisionReason)
	}
	return nil
}

// delegationFixture is Alice, an instance administrator and a member of
// organization A only. She can run anything on x, read the metadata of y, and
// read v in a second workspace through a team. Each credential kind has a grant
// for x and v. Bob owns organization B with z.
type delegationFixture struct {
	svc            *Services
	requirer       *access.Requirer
	deps           Deps
	runtime        *browserRuntime
	denied         *deniedEvents
	table          *grantTable
	orgA, orgB     int64
	ownerA, ownerB int64
	alice, team    int64
	refs           map[string]access.ConnRef
}

func newDelegationFixture(t *testing.T, deps Deps) *delegationFixture {
	t.Helper()
	must := mustFor(t)
	f := &delegationFixture{runtime: &browserRuntime{}, denied: &deniedEvents{}, table: &grantTable{t: t, db: deps.DB}, refs: map[string]access.ConnRef{}}
	must(settings.InitializeInstanceBaseURL(t.Context(), deps.DB, "https://sqlwarden.example.com"))
	deps.Runtime, deps.Revoker, deps.Credentials, deps.Audit = f.runtime, nil, unusedCredentials{}, f.denied
	deps, err := deps.withDefaults()
	must(err)
	f.deps = deps
	g := newGraph(deps)
	g.requirer = access.NewRequirer(directoryAdapter{store: deps.DB}, deps.Policy,
		access.WithDenialRecorder(audit.NewDenialRecorder(deps.Audit, deps.Logger)), access.WithGrants(f.table))
	f.requirer = g.requirer
	f.svc = &Services{Catalog: g.newCatalog(), Query: g.newQuery(), Files: g.newFiles(), Orgs: g.newOrgs(), RBAC: g.newRBAC(), Identity: g.newIdentity(),
		KeyRotation: g.newKeyRotation(), Jobs: jobs.New(jobs.Deps{Store: g.jobStore, Requirer: g.requirer, Logger: deps.Logger})}
	f.svc.Exports = g.newExports(f.svc.Files)

	orgA, ownerA := seedOwnedOrg(t, f.svc, deps, "org-a")
	orgB, ownerB := seedOwnedOrg(t, f.svc, deps, "org-b")
	f.orgA, f.orgB = orgA.ID, orgB.ID
	f.ownerA, f.ownerB = ownerA.ID, ownerB.ID
	f.table.exec("INSERT INTO organization_runtime_settings (org_id,mcp_enabled) VALUES (?,TRUE),(?,TRUE)", f.orgA, f.orgB)
	f.alice = seedBenchMember(t, deps, f.orgA, "alice").Subject.ID
	must(deps.DB.InsertInstanceAdmin(t.Context(), f.alice))
	billing := f.workspace(t, f.orgA, ownerA.ID, "Billing")
	f.workspace(t, f.orgA, ownerA.ID, "Support")
	f.workspace(t, f.orgB, ownerB.ID, "Other")
	f.connection(t, "x", "Billing")
	f.connection(t, "y", "Billing")
	f.connection(t, "v", "Support")
	f.connection(t, "z", "Other")

	_, err = deps.DB.AddOrgWorkspaceMember(t.Context(), f.orgA, billing, f.alice, &ownerA.ID)
	must(err)
	f.bind(t, "x", access.PermConnExecute)
	f.bind(t, "y", access.PermConnRead)
	team, err := deps.DB.InsertTeam(t.Context(), f.orgA, "readers", "Readers")
	must(err)
	f.team = team.ID
	must(deps.DB.AddTeamMember(t.Context(), team.ID, f.alice))
	bindBenchRole(t, deps, f.orgA, database.RoleBinding{
		RoleID:      createBenchRole(t, deps, f.orgA, "team reader", "connection", access.PermConnDQL),
		SubjectType: access.SubjectTypeTeam, SubjectID: team.ID, ResourceType: "connection", ResourceID: f.refs["v"].ConnectionID,
	})
	for _, kind := range delegatedKinds {
		f.table.put(f.grant(kind))
	}
	return f
}

func (f *delegationFixture) workspace(t *testing.T, orgID, ownerID int64, name string) int64 {
	t.Helper()
	ws, err := f.svc.Catalog.CreateWorkspace(t.Context(), accountPrincipal(ownerID), catalog.CreateWorkspaceInput{OrgID: orgID, Name: name})
	mustFor(t)(err)
	f.refs[name] = access.ConnRef{OrgID: orgID, WorkspaceID: ws.ID}
	return ws.ID
}

// connection adds a connection to the Production environment of a workspace.
func (f *delegationFixture) connection(t *testing.T, name, workspace string) int64 {
	t.Helper()
	ref := f.refs[workspace]
	if ref.EnvironmentID == nil {
		env, err := f.deps.DB.InsertEnvironment(t.Context(), ref.WorkspaceID, "Production", "")
		mustFor(t)(err)
		ref.EnvironmentID = &env.ID
		f.refs[workspace] = ref
	}
	conn, err := f.deps.DB.InsertConnection(t.Context(), ref.WorkspaceID, ref.EnvironmentID, name, "postgres", "restricted")
	mustFor(t)(err)
	ref.ConnectionID = conn.ID
	f.refs[name] = ref
	return conn.ID
}

func (f *delegationFixture) bind(t *testing.T, name string, permission string) {
	t.Helper()
	id := f.refs[name].ConnectionID
	bindBenchRole(t, f.deps, f.orgA, database.RoleBinding{
		RoleID:      createBenchRole(t, f.deps, f.orgA, fmt.Sprintf("%s %d", permission, id), "connection", permission),
		SubjectType: access.SubjectTypeAccount, SubjectID: f.alice, ResourceType: "connection", ResourceID: id,
	})
}

func (f *delegationFixture) grant(kind access.CredentialKind) access.Grant {
	x, v := f.refs["x"].ConnectionID, f.refs["v"].ConnectionID
	g := access.Grant{
		ID: string(kind), AccountID: f.alice, Resource: delegatedAudience, OrgID: f.orgA, ConnectionIDs: []int64{x, v, x},
		Operations: []string{access.PermConnRead, access.PermConnExecute},
		ExpiresAt:  time.Now().Add(2 * time.Hour).UTC(), MaxRows: 10, MaxDuration: time.Minute,
	}
	if kind == access.CredentialOAuthToken {
		g.ClientID = "reporting"
	}
	return g
}

// delegate authenticates Alice's credential of one kind the way MCP will.
func (f *delegationFixture) delegate(t *testing.T, kind access.CredentialKind, operations ...string) access.Principal {
	t.Helper()
	g := f.grant(kind)
	token := identity.VerifiedToken{AccountID: f.alice, Kind: kind, ID: "credential", GrantID: g.ID, ClientID: g.ClientID, Resource: g.Resource, ExpiresAt: g.ExpiresAt.Add(-time.Hour), Operations: operations}
	got, err := identity.Chain{}.ForMCP(identity.MCPAuthentication{
		Resource: delegatedAudience, Accounts: f.deps.DB, Grants: identity.PersonalAccessTokens{DB: f.deps.DB, Now: time.Now}, Now: time.Now, Verifiers: []identity.TokenVerifier{fixedVerifier{token}},
	}).Authenticate(t.Context(), identity.Presented{Authorization: "Bearer test"})
	mustFor(t)(err)
	return got.Principal
}

func (f *delegationFixture) list(t *testing.T, p access.Principal) (string, error) {
	labels, err := f.svc.Catalog.ListDelegatedConnections(t.Context(), p)
	names := make([]string, len(labels))
	for i, l := range labels {
		names[i] = l.WorkspaceName + "/" + l.EnvironmentName + "/" + l.Name
	}
	return strings.Join(names, " "), err
}

func (f *delegationFixture) inspect(t *testing.T, p access.Principal, name string) error {
	_, err := f.svc.Query.SchemaTree(t.Context(), p, f.refs[name])
	return err
}

func (f *delegationFixture) read(t *testing.T, p access.Principal, name, sql string) error {
	_, err := f.svc.Query.AuthorizeDelegatedRead(t.Context(), p, query.AuthorizeDelegatedReadInput{Ref: f.refs[name], SQL: sql})
	return err
}

// refused checks that call fails with want and records exactly the given denial.
func (f *delegationFixture) refused(t *testing.T, what string, want error, reason string, call func() error) {
	t.Helper()
	f.denied.reasons = nil
	if err := call(); !errors.Is(err, want) {
		t.Errorf("%s: error = %v, want %v", what, err, want)
	}
	var reasons []string
	if reason != "" {
		reasons = []string{reason}
	}
	if !slices.Equal(f.denied.reasons, reasons) {
		t.Errorf("%s: denials = %q, want %q", what, f.denied.reasons, reasons)
	}
}

func (f *delegationFixture) untouched(t *testing.T) {
	t.Helper()
	queued, err := f.deps.DB.NewSelect().Table("jobs").Count(t.Context())
	mustFor(t)(err)
	if f.runtime.calls != 0 || len(f.runtime.opens) != 0 || queued != 0 {
		t.Errorf("runtime calls = %d, opens = %d, queued jobs = %d, want none", f.runtime.calls, len(f.runtime.opens), queued)
	}
}

func TestDelegatedAccess(t *testing.T) {
	stores := map[string]func(*testing.T) func(*testing.T) Deps{
		"sqlite":   func(*testing.T) func(*testing.T) Deps { return func(t *testing.T) Deps { return newTestDeps(t) } },
		"postgres": postgresDeps,
	}
	groups := map[string]func(*testing.T, *delegationFixture){
		"allowed":        testDelegatedAllowed,
		"token":          testPersonalAccessToken,
		"grant cleanup":  testGrantCleanup,
		"permissions":    testDelegatedPermissions,
		"metadata":       testDelegatedMetadata,
		"grant state":    testDelegatedGrantState,
		"token scope":    testDelegatedTokenScope,
		"current access": testDelegatedCurrentAccess,
		"decorator":      testDelegatedUnderDecorator,
		"statements":     testDelegatedStatements,
		"sessions":       testDelegatedIgnoresBrowserSession,
		"batching":       testDelegatedListBatches,
		"closed":         testDelegatedClosedServices,
		"browser":        testBrowserUnchanged,
	}
	for _, store := range slices.Sorted(maps.Keys(stores)) {
		t.Run(store, func(t *testing.T) {
			newDeps := stores[store](t)
			for _, name := range slices.Sorted(maps.Keys(groups)) {
				t.Run(name, func(t *testing.T) {
					deps := newDeps(t)
					if name == "decorator" {
						deps.Policy = denyingPolicy{PolicyEvaluator: deps.Enforcer, denied: map[int64]bool{}}
					}
					groups[name](t, newDelegationFixture(t, deps))
				})
			}
		})
	}
}

// postgresDeps starts one PostgreSQL server and returns deps over a new
// application database for each call.
func postgresDeps(t *testing.T) func(*testing.T) Deps {
	dsn := delegationDSN(t)
	admin := newTestDepsOver(t, "postgres", dsn).DB
	created := 0
	return func(t *testing.T) Deps {
		created++
		name := fmt.Sprintf("delegation_%d", created)
		_, err := admin.ExecContext(t.Context(), "CREATE DATABASE "+name)
		mustFor(t)(err)
		return newTestDepsOver(t, "postgres", strings.Replace(dsn, "/test?", "/"+name+"?", 1))
	}
}

func delegationDSN(t *testing.T) string {
	container, err := tcpostgres.Run(t.Context(), "postgres:16-alpine", tcpostgres.WithUsername("test"), tcpostgres.WithPassword("test"), tcpostgres.WithDatabase("test"), tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, container)
	mustFor(t)(err)
	dsn, err := container.ConnectionString(t.Context(), "sslmode=disable")
	mustFor(t)(err)
	return dsn
}

func testDelegatedPermissions(t *testing.T, f *delegationFixture) {
	execute := []string{access.PermConnExecute}
	read := []string{access.PermConnDQL}
	change := []string{access.PermConnDQL, access.PermConnDML}
	for _, kind := range delegatedKinds {
		for _, tc := range []struct {
			name, connection string
			grant, token     []string
			want             [4]bool
		}{
			{"execute/dql", "x", read, nil, [4]bool{true}},
			{"execute/dql+dml", "x", change, nil, [4]bool{true, true}},
			{"dql/execute", "v", execute, nil, [4]bool{true}},
			{"execute/execute", "x", execute, nil, [4]bool{true, true, true, true}},
			{"execute/execute/dql", "x", execute, read, [4]bool{true}},
			{"execute/execute/dql+dml", "x", execute, change, [4]bool{true, true}},
			{"dql/execute/dql+dml", "v", execute, change, [4]bool{true}},
			{"execute/dql/execute", "x", read, execute, [4]bool{true}},
			{"execute/dql/dml", "x", read, []string{access.PermConnDML}, [4]bool{}},
		} {
			t.Run(string(kind)+"/"+tc.name, func(t *testing.T) {
				g := f.grant(kind)
				g.Operations = tc.grant
				f.table.put(g)
				p := f.delegate(t, kind, tc.token...)
				ref := f.refs[tc.connection]
				for i, permission := range []string{access.PermConnDQL, access.PermConnDML, access.PermConnDDL, access.PermConnExecute} {
					scoped, err := f.requirer.Delegate(t.Context(), p, permission)
					if err == nil {
						_, _, err = f.requirer.Connection(t.Context(), scoped, ref, permission)
					}
					if (err == nil) != tc.want[i] || (err != nil && !errors.Is(err, access.ErrForbidden)) {
						t.Errorf("%s: got %v, want allowed=%t", permission, err, tc.want[i])
					}
				}
			})
		}
	}
	f.untouched(t)
}

func testDelegatedMetadata(t *testing.T, f *delegationFixture) {
	for _, kind := range delegatedKinds {
		for _, permission := range access.ListableConnectionPermissions {
			g := f.grant(kind)
			g.Operations = []string{permission}
			g.ConnectionIDs = append(g.ConnectionIDs, f.refs["y"].ConnectionID)
			f.table.put(g)
			p := f.delegate(t, kind)
			if got, err := f.list(t, p); err != nil || got != "Billing/Production/x Billing/Production/y Support/Production/v" {
				t.Errorf("%s/%s list = %q, %v", kind, permission, got, err)
			}
			mustFor(t)(f.inspect(t, p, "v"))
			f.refused(t, "metadata-only account", access.ErrForbidden, access.DenyReasonMissingPermission, func() error { return f.inspect(t, p, "y") })
			if permission == access.PermConnDML {
				f.refused(t, "DML only", access.ErrForbidden, access.DenyReasonGrantOperation, func() error { return f.read(t, p, "x", "SELECT 1") })
			}
		}
		g := f.grant(kind)
		g.Operations = []string{access.PermConnDQL}
		f.table.put(g)
		p := f.delegate(t, kind, access.PermConnDML)
		f.refused(t, "disjoint list", access.ErrForbidden, access.DenyReasonGrantOperation, func() error { _, err := f.list(t, p); return err })
		f.refused(t, "disjoint schema", access.ErrForbidden, access.DenyReasonGrantOperation, func() error { return f.inspect(t, p, "x") })
		for _, pair := range [][2]string{{access.PermConnExecute, access.PermConnDQL}, {access.PermConnDQL, access.PermConnExecute}} {
			g.Operations = []string{pair[0]}
			f.table.put(g)
			p = f.delegate(t, kind, pair[1])
			if got, err := f.list(t, p); err != nil || got == "" {
				t.Errorf("%s/%v list = %q, %v", kind, pair, got, err)
			}
			labels, err := f.svc.Catalog.ListDelegatedConnections(t.Context(), p)
			mustFor(t)(err)
			for _, label := range labels {
				if len(label.Operations) != 1 || label.Operations[0] != access.PermConnDQL {
					t.Error("operation exceeded grant or token")
				}
			}
			mustFor(t)(f.inspect(t, p, "v"))
			mustFor(t)(f.read(t, p, "x", "SELECT 1"))
		}
	}
	f.untouched(t)
}

func testDelegatedAllowed(t *testing.T, f *delegationFixture) {
	for _, kind := range delegatedKinds {
		p := f.delegate(t, kind)
		if got, err := f.list(t, p); err != nil || got != "Billing/Production/x Support/Production/v" {
			t.Errorf("%s list = %q, %v", kind, got, err)
		}
		for _, name := range []string{"x", "v"} {
			if err := f.inspect(t, p, name); err != nil {
				t.Errorf("%s inspect %s: %v", kind, name, err)
			}
			got, err := f.svc.Query.AuthorizeDelegatedRead(t.Context(), p, query.AuthorizeDelegatedReadInput{Ref: f.refs[name], SQL: "SELECT 1"})
			if err != nil {
				t.Fatalf("%s read %s: %v", kind, name, err)
			}
			if got.Ref != f.refs[name] || got.AccountID != f.alice || got.CredentialID != "credential" || got.GrantID != string(kind) ||
				got.Limits.MaxRows != 10 || got.Limits.MaxBytes <= 0 || got.MaxDuration != 15*time.Second || !got.Deadline.Equal(f.table.get(string(kind)).ExpiresAt) {
				t.Errorf("%s authorized read = %+v", kind, got)
			}
		}
	}
	if len(f.denied.reasons) != 0 {
		t.Errorf("allowed calls recorded denials %q", f.denied.reasons)
	}
	f.untouched(t)
}

func testDelegatedGrantState(t *testing.T, f *delegationFixture) {
	revoked := time.Now()
	for _, kind := range delegatedKinds {
		p := f.delegate(t, kind)
		each := func(want error, reason string) {
			t.Helper()
			f.refused(t, string(kind)+" list", want, reason, func() error { _, err := f.list(t, p); return err })
			f.refused(t, string(kind)+" inspect", want, reason, func() error { return f.inspect(t, p, "x") })
			f.refused(t, string(kind)+" read", want, reason, func() error { return f.read(t, p, "x", "SELECT 1") })
		}
		for reason, change := range map[string]func(*access.Grant){
			access.DenyReasonGrantExpired: func(g *access.Grant) { g.ExpiresAt = time.Now() },
			access.DenyReasonGrantRevoked: func(g *access.Grant) { g.RevokedAt = &revoked },
			access.DenyReasonGrantInvalid: func(g *access.Grant) { g.ConnectionIDs = []int64{} },
		} {
			g := f.grant(kind)
			change(&g)
			f.table.put(g)
			each(access.ErrForbidden, reason)
		}
		f.table.exec("DELETE FROM access_grants WHERE id = ?", string(kind))
		each(access.ErrForbidden, access.DenyReasonGrantInvalid)

		g := f.grant(kind)
		g.Operations = []string{access.PermConnRead}
		f.table.put(g)
		if _, err := f.list(t, p); err != nil {
			t.Errorf("%s list without conn:dql: %v", kind, err)
		}
		f.refused(t, "read not granted", access.ErrForbidden, access.DenyReasonGrantOperation, func() error { return f.read(t, p, "x", "SELECT 1") })

		g = f.grant(kind)
		g.OrgID = f.orgB
		f.table.put(g)
		f.refused(t, "list in foreign org", access.ErrNotFound, access.DenyReasonNotOrgMember, func() error { _, err := f.list(t, p); return err })
		f.refused(t, "read outside grant org", access.ErrNotFound, access.DenyReasonOrgBinding, func() error { return f.read(t, p, "x", "SELECT 1") })

		f.table.put(f.grant(kind))
		f.table.err = errors.New("grants unavailable")
		each(f.table.err, "")
		f.table.err = nil
	}
	f.untouched(t)
}

func testDelegatedTokenScope(t *testing.T, f *delegationFixture) {
	p := f.delegate(t, access.CredentialOAuthToken, access.PermConnRead)
	if got, err := f.list(t, p); err != nil || got == "" {
		t.Errorf("list = %q, %v", got, err)
	}
	mustFor(t)(f.inspect(t, p, "x"))
	f.refused(t, "read", access.ErrForbidden, access.DenyReasonGrantOperation, func() error { return f.read(t, p, "x", "SELECT 1") })

	g := f.grant(access.CredentialOAuthToken)
	g.Operations = []string{access.PermConnRead}
	f.table.put(g)
	refreshed := f.delegate(t, access.CredentialOAuthToken, access.PermConnRead, access.PermConnDQL)
	f.refused(t, "refreshed token", access.ErrForbidden, access.DenyReasonGrantOperation, func() error { return f.read(t, refreshed, "x", "SELECT 1") })
	f.untouched(t)
}

func testDelegatedCurrentAccess(t *testing.T, f *delegationFixture) {
	must := mustFor(t)
	principals := []access.Principal{f.delegate(t, delegatedKinds[0]), f.delegate(t, delegatedKinds[1])}
	check := func(step, wantList, name string, want error, reason string) {
		t.Helper()
		for _, p := range principals {
			if got, err := f.list(t, p); err != nil || got != wantList {
				t.Errorf("%s: list = %q, %v, want %q", step, got, err, wantList)
			}
			f.refused(t, step+" inspect", want, reason, func() error { return f.inspect(t, p, name) })
			f.refused(t, step+" read", want, reason, func() error { return f.read(t, p, name, "SELECT 1") })
		}
	}
	const x, v = "Billing/Production/x", "Support/Production/v"
	check("unselected", x+" "+v, "y", access.ErrForbidden, access.DenyReasonGrantResource)
	check("other organization", x+" "+v, "z", access.ErrNotFound, access.DenyReasonOrgBinding)
	f.connection(t, "w", "Billing")
	f.bind(t, "w", access.PermConnExecute)
	check("added later", x+" "+v, "w", access.ErrForbidden, access.DenyReasonGrantResource)

	_, err := f.deps.DB.NewUpdate().Table("role_bindings").Set("expires_at = ?", time.Now().Add(-time.Minute)).
		Where("resource_type = 'connection' AND resource_id = ?", f.refs["x"].ConnectionID).Exec(t.Context())
	must(err)
	check("expired role binding", v, "x", access.ErrForbidden, access.DenyReasonMissingPermission)

	old := f.refs["x"]
	must(f.deps.DB.DeleteConnection(t.Context(), old.ConnectionID))
	check("deleted", v, "x", access.ErrNotFound, "")
	f.connection(t, "x", "Billing")
	f.bind(t, "x", access.PermConnExecute)
	check("same name", v, "x", access.ErrForbidden, access.DenyReasonGrantResource)

	_, err = f.deps.DB.NewDelete().Table("team_members").Where("team_id = ?", f.team).Exec(t.Context())
	must(err)
	check("left team", "", "v", access.ErrForbidden, access.DenyReasonMissingPermission)

	must(f.deps.DB.RemoveOrgMember(t.Context(), f.orgA, f.alice))
	for _, p := range principals {
		f.refused(t, "left organization list", access.ErrNotFound, access.DenyReasonNotOrgMember, func() error { _, err := f.list(t, p); return err })
		f.refused(t, "left organization read", access.ErrNotFound, access.DenyReasonNotOrgMember, func() error { return f.read(t, p, "v", "SELECT 1") })
	}
	f.untouched(t)
}

// testDelegatedUnderDecorator runs with a policy decorator that denies x.
func testDelegatedUnderDecorator(t *testing.T, f *delegationFixture) {
	f.deps.Policy.(denyingPolicy).denied[f.refs["x"].ConnectionID] = true
	for _, kind := range delegatedKinds {
		p := f.delegate(t, kind)
		if got, err := f.list(t, p); err != nil || got != "Support/Production/v" {
			t.Errorf("%s list = %q, %v", kind, got, err)
		}
		f.refused(t, "inspect", access.ErrForbidden, access.DenyReasonMissingPermission, func() error { return f.inspect(t, p, "x") })
		f.refused(t, "read", access.ErrForbidden, access.DenyReasonMissingPermission, func() error { return f.read(t, p, "x", "SELECT 1") })
	}
	f.untouched(t)
}

func testDelegatedStatements(t *testing.T, f *delegationFixture) {
	for _, kind := range delegatedKinds {
		p := f.delegate(t, kind)
		for _, sql := range []string{"DELETE FROM t WHERE id = 1", "CREATE TABLE t (id int)", "SELECT 1; DELETE FROM t", "not sql"} {
			f.refused(t, sql, access.ErrForbidden, access.DenyReasonCeiling, func() error { return f.read(t, p, "x", sql) })
		}
	}
	f.untouched(t)
}

func testDelegatedIgnoresBrowserSession(t *testing.T, f *delegationFixture) {
	object := metadata.ObjectRef{Kind: "table", Name: "orders"}
	for _, kind := range delegatedKinds {
		p, ref := f.delegate(t, kind), f.refs["x"]
		_, definition := f.svc.Query.ObjectDefinition(t.Context(), p, query.ObjectDefinitionInput{Ref: ref, ID: "browser", Object: object})
		_, refresh := f.svc.Query.RefreshSchema(t.Context(), p, query.RefreshSchemaInput{Ref: ref, ID: "browser"})
		_, objects := f.svc.Query.SchemaObjects(t.Context(), p, query.SchemaObjectsInput{Ref: ref, ID: "browser", Refs: []metadata.ObjectRef{object}})
		_, relationships := f.svc.Query.SchemaRelationships(t.Context(), p, query.SchemaRelationshipsInput{Ref: ref, ID: "browser"})
		if !errors.Is(refresh, query.ErrSchemaSessionRequired) {
			t.Errorf("%s refresh = %v, want ErrSchemaSessionRequired", kind, refresh)
		}
		for name, err := range map[string]error{"objects": objects, "definition": definition, "relationships": relationships} {
			if !errors.Is(err, errNoTarget) {
				t.Errorf("%s %s = %v, want errNoTarget", kind, name, err)
			}
		}
		if len(f.runtime.opens) != 3 {
			t.Fatalf("%s: %d opens, want one per lookup", kind, len(f.runtime.opens))
		}
		for _, open := range f.runtime.opens {
			if open.Scope.GrantID != string(kind) || !open.Ephemeral || !open.ReadOnly || open.AgentLimits.PerGrant != 2 {
				t.Errorf("%s session = %+v, want a read-only agent session", kind, open)
			}
		}
		f.runtime.opens = nil
	}
	f.untouched(t)
}

func testDelegatedListBatches(t *testing.T, f *delegationFixture) {
	stats := &queryStats{}
	f.deps.DB.AddQueryHook(stats)
	p := f.delegate(t, access.CredentialAPIKey)
	count := func() int64 {
		before := stats.queries
		_, err := f.list(t, p)
		mustFor(t)(err)
		return stats.queries - before
	}
	few := count()
	g := f.grant(access.CredentialAPIKey)
	for i := range 20 {
		name := fmt.Sprintf("extra-%d", i)
		g.ConnectionIDs = append(g.ConnectionIDs, f.connection(t, name, []string{"Billing", "Support"}[i%2]))
	}
	f.table.put(g)
	if many := count(); many != few {
		t.Errorf("list ran %d queries for 2 connections and %d for 22", few, many)
	}
}

func testBrowserUnchanged(t *testing.T, f *delegationFixture) {
	alice := accountPrincipal(f.alice)
	page, err := f.svc.Catalog.ListConnections(t.Context(), alice, catalog.ListConnectionsInput{OrgID: f.orgA, WorkspaceID: f.refs["x"].WorkspaceID, PageSize: 25})
	if err != nil || page.Total != 2 || len(page.Items) != 2 {
		t.Errorf("browser list = %+v, %v, want x and y", page, err)
	}
	_, err = f.svc.Query.Execute(t.Context(), alice, query.ExecuteInput{Ref: f.refs["x"], SessionID: "browser", SQL: "SELECT 1"})
	mustFor(t)(err)
	job, err := f.svc.Exports.Request(t.Context(), alice, exports.RequestInput{Ref: f.refs["x"], SQL: "SELECT 1"})
	if err != nil || job.ID == "" || f.runtime.queries != 1 {
		t.Errorf("browser export = %q, %v; queries = %d", job.ID, err, f.runtime.queries)
	}
	f.refused(t, "browser grant discovery", access.ErrForbidden, "", func() error { _, err := f.list(t, alice); return err })
	f.refused(t, "browser delegated read", access.ErrForbidden, "", func() error { return f.read(t, alice, "x", "SELECT 1") })
}

func testDelegatedClosedServices(t *testing.T, f *delegationFixture) {
	for _, kind := range delegatedKinds {
		p := f.delegate(t, kind)
		p.InstanceAdmin = true
		for name, call := range f.closedOrgCalls(t, p) {
			f.refused(t, string(kind)+" "+name, access.ErrForbidden, access.DenyReasonNotDelegated, call)
		}
		for name, call := range f.closedAccountCalls(t, p) {
			f.refused(t, string(kind)+" "+name, access.ErrForbidden, "", call)
		}
	}
	f.untouched(t)
}

func (f *delegationFixture) closedOrgCalls(t *testing.T, p access.Principal) map[string]func() error {
	ctx, ref, org, ws, sid := t.Context(), f.refs["x"], f.orgA, f.refs["x"].WorkspaceID, execution.SessionID("browser")
	q, c, export := f.svc.Query, f.svc.Catalog, exports.RequestInput{Ref: ref, SQL: "SELECT 1"}
	return map[string]func() error{
		"execute": func() error {
			_, err := q.Execute(ctx, p, query.ExecuteInput{Ref: ref, SessionID: sid, SQL: "SELECT 1"})
			return err
		},
		"start cursor": func() error {
			_, err := q.StartCursor(ctx, p, query.StartCursorInput{Ref: ref, CursorInput: query.CursorInput{SessionID: sid, SQL: "SELECT 1"}})
			return err
		},
		"fetch cursor": func() error {
			_, err := q.FetchCursor(ctx, p, query.FetchCursorInput{Ref: ref, FetchInput: query.FetchInput{CursorID: "c"}})
			return err
		},
		"connect":    func() error { _, err := q.Connect(ctx, p, ref); return err },
		"disconnect": func() error { return q.Disconnect(ctx, p, query.DisconnectInput{Ref: ref, ID: sid}) },
		"cancel":     func() error { return q.CancelStatement(ctx, p, query.CancelStatementInput{Ref: ref, ID: sid}) },
		"commit":     func() error { _, err := q.Commit(ctx, p, query.CommitInput{Ref: ref, ID: sid}); return err },
		"rollback":   func() error { _, err := q.Rollback(ctx, p, query.RollbackInput{Ref: ref, ID: sid}); return err },
		"ddl":        func() error { _, err := q.ObjectDDL(ctx, p, query.ObjectDDLInput{Ref: ref, ID: sid}); return err },
		"sessions": func() error {
			_, err := q.ListWorkspaceSessions(ctx, p, query.ListWorkspaceSessionsInput{OrgID: org, WorkspaceID: ws})
			return err
		},
		"history": func() error { return q.ClearHistory(ctx, p, ref) },
		"export":  func() error { _, err := f.svc.Exports.Request(ctx, p, export); return err },
		"download": func() error {
			_, err := f.svc.Exports.Download(ctx, p, exports.DownloadInput{Ref: ref, ID: sid, RequestInput: export, W: io.Discard})
			return err
		},
		"browser list": func() error {
			_, err := c.ListConnections(ctx, p, catalog.ListConnectionsInput{OrgID: org, WorkspaceID: ws})
			return err
		},
		"workspaces": func() error { _, err := c.ListWorkspaces(ctx, p, catalog.ListWorkspacesInput{OrgID: org}); return err },
		"details":    func() error { _, err := c.Get(ctx, p, ref); return err },
		"reveal": func() error {
			_, err := c.RevealSecret(ctx, p, catalog.RevealSecretInput{Ref: ref, Name: credentials.SecretPassword})
			return err
		},
		"create connection": func() error {
			_, err := c.Create(ctx, p, catalog.CreateInput{OrgID: org, WorkspaceID: ws, Name: "new", Driver: "postgres"})
			return err
		},
		"delete connection": func() error { _, err := c.Delete(ctx, p, ref); return err },
		"files": func() error {
			_, err := f.svc.Files.List(ctx, p, files.ListInput{Scope: files.Scope{OrgID: org, WorkspaceID: ws, Visibility: database.FileVisibilityPrivate}})
			return err
		},
		"jobs": func() error {
			_, err := f.svc.Jobs.List(ctx, p, jobs.ListInput{OrgID: org, WorkspaceID: ws})
			return err
		},
		"grant role": func() error { return f.svc.RBAC.GrantPolicy(ctx, p, rbac.GrantPolicyInput{OrgID: org}) },
	}
}

func (f *delegationFixture) closedAccountCalls(t *testing.T, p access.Principal) map[string]func() error {
	ctx, accounts := t.Context(), f.svc.Identity
	return map[string]func() error{
		"account":           func() error { _, err := accounts.GetAccount(ctx, p); return err },
		"password":          func() error { return accounts.UpdatePassword(ctx, p, identity.UpdatePasswordInput{}) },
		"sign-in sessions":  func() error { return accounts.RevokeOwnSessions(ctx, p) },
		"instance accounts": func() error { _, err := accounts.ListInstanceAccounts(ctx, p, identity.ListQuery{}); return err },
		"create org":        func() error { _, err := f.svc.Orgs.Create(ctx, p, orgs.CreateOrgInput{Name: "new"}); return err },
		"rotate keys":       func() error { _, err := f.svc.KeyRotation.Rotate(ctx, p, keyrotation.Options{}); return err },
	}
}

// Build wires no grant store, so production refuses every delegated principal.
func TestDelegatedPrincipalHasNoAccountAuthorityWithoutGrants(t *testing.T) {
	deps := newTestDeps(t)
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	org, owner := seedOwnedOrg(t, svc, deps, "delegation")
	ws, err := svc.Catalog.CreateWorkspace(t.Context(), accountPrincipal(owner.ID), catalog.CreateWorkspaceInput{OrgID: org.ID, Name: "Reports"})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := deps.DB.InsertConnection(t.Context(), ws.ID, nil, "x", "postgres", "open")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []access.CredentialKind{access.CredentialAPIKey, access.CredentialOAuthToken} {
		p := accountPrincipal(owner.ID)
		p.InstanceAdmin = true
		p.Credential = access.CredentialInfo{Kind: kind, ID: "c", GrantID: "g", ClientID: "client", Resource: "mcp", ExpiresAt: time.Now().Add(time.Hour)}
		_, listErr := svc.Catalog.ListConnections(t.Context(), p, catalog.ListConnectionsInput{OrgID: org.ID, WorkspaceID: ws.ID})
		_, exportErr := svc.Exports.Request(t.Context(), p, exports.RequestInput{Ref: access.ConnRef{OrgID: org.ID, WorkspaceID: ws.ID, ConnectionID: conn.ID}, SQL: "SELECT 1"})
		_, accountErr := svc.Identity.GetAccount(t.Context(), p)
		for name, err := range map[string]error{"list": listErr, "export": exportErr, "account": accountErr, "instance": access.RequireInstanceAdmin(p)} {
			if !errors.Is(err, access.ErrForbidden) {
				t.Errorf("%s %s: error = %v, want ErrForbidden", kind, name, err)
			}
		}
	}
}
