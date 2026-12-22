package services

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/database"
)

type discoveryParityFixture struct {
	svc        *Services
	deps       Deps
	orgID      int64
	memberID   int64
	workspaces []int64
	envs       map[int64][]int64
	conns      map[int64][]database.Connection
}

func bindTestRole(t *testing.T, deps Deps, orgID int64, name string, permissions []string, subjectID int64, resourceType string, resourceID int64, expiresAt *time.Time) {
	t.Helper()
	ctx := context.Background()
	role := database.Role{OrgID: orgID, Name: name, Description: name, ScopeType: resourceType, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if _, err := deps.DB.NewInsert().Model(&role).Returning("id").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, permission := range permissions {
		row := map[string]any{"role_id": role.ID, "permission": permission}
		if _, err := deps.DB.NewInsert().TableExpr("role_permissions").Model(&row).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	binding := database.RoleBinding{OrgID: orgID, RoleID: role.ID, SubjectType: access.SubjectTypeAccount, SubjectID: subjectID, ResourceType: resourceType, ResourceID: resourceID, ExpiresAt: expiresAt, CreatedAt: time.Now()}
	if _, err := deps.DB.NewInsert().Model(&binding).Returning("id").Exec(ctx); err != nil {
		t.Fatal(err)
	}
}

// newDiscoveryParityFixture gives an org member a live conn:read binding on
// one connection and an expired one on a connection in another environment,
// next to a second workspace the member has no binding in.
func newDiscoveryParityFixture(t *testing.T) discoveryParityFixture {
	t.Helper()
	ctx := context.Background()
	deps := newTestDeps(t)
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	org, owner := seedOwnedOrg(t, svc, deps, "discovery-parity")
	member, err := deps.DB.InsertAccount(ctx, "discovery-parity-member@example.com", "Member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.AddOrgMember(ctx, org.ID, member.ID); err != nil {
		t.Fatal(err)
	}

	f := discoveryParityFixture{svc: svc, deps: deps, orgID: org.ID, memberID: member.ID, envs: map[int64][]int64{}, conns: map[int64][]database.Connection{}}
	for _, name := range []string{"Bound", "Unbound"} {
		in := catalog.CreateWorkspaceInput{Name: name}
		in.OrgID = org.ID
		ws, err := svc.Catalog.CreateWorkspace(ctx, accountPrincipal(owner.ID), in)
		if err != nil {
			t.Fatal(err)
		}
		f.workspaces = append(f.workspaces, ws.ID)
		for _, envName := range []string{"live", "lapsed"} {
			env, err := deps.DB.InsertEnvironment(ctx, ws.ID, envName, "")
			if err != nil {
				t.Fatal(err)
			}
			conn, err := deps.DB.InsertConnection(ctx, ws.ID, &env.ID, name+"-"+envName, "postgres", "restricted")
			if err != nil {
				t.Fatal(err)
			}
			f.conns[ws.ID] = append(f.conns[ws.ID], conn)
		}
		var envIDs []int64
		if err := deps.DB.NewSelect().TableExpr("environments").Column("id").Where("workspace_id = ?", ws.ID).Scan(ctx, &envIDs); err != nil {
			t.Fatal(err)
		}
		f.envs[ws.ID] = envIDs
	}

	bound := f.conns[f.workspaces[0]]
	expired := time.Now().Add(-time.Minute)
	bindTestRole(t, deps, org.ID, "live reader", []string{access.PermConnRead}, member.ID, "connection", bound[0].ID, nil)
	bindTestRole(t, deps, org.ID, "lapsed reader", []string{access.PermConnRead}, member.ID, "connection", bound[1].ID, &expired)
	return f
}

// assertListsMatchOpenPaths checks every workspace, environment, and
// connection in the fixture: it is listed exactly when its open path admits
// the principal, which for a connection is any listable permission. It returns the listed connection ids.
func (f discoveryParityFixture) assertListsMatchOpenPaths(t *testing.T, p access.Principal) []int64 {
	t.Helper()
	ctx := context.Background()
	cat := f.svc.Catalog
	requirer := access.NewRequirer(directoryAdapter{store: f.deps.DB}, f.deps.Policy)

	wsPage, err := cat.ListWorkspaces(ctx, p, catalog.ListWorkspacesInput{OrgID: f.orgID, Query: catalog.ListQuery{PageSize: 100}})
	if err != nil {
		t.Fatal(err)
	}
	var listedWorkspaces []int64
	for _, ws := range wsPage.Items {
		listedWorkspaces = append(listedWorkspaces, ws.ID)
	}

	var listedConns []int64
	for _, wsID := range f.workspaces {
		_, openErr := cat.GetWorkspace(ctx, p, catalog.GetWorkspaceInput{OrgID: f.orgID, WorkspaceID: wsID})
		if listed := slices.Contains(listedWorkspaces, wsID); listed != (openErr == nil) {
			t.Errorf("workspace %d: listed=%v, open error=%v", wsID, listed, openErr)
		}

		var listedEnvs []int64
		if envPage, err := cat.ListEnvironments(ctx, p, catalog.ListEnvironmentsInput{OrgID: f.orgID, WorkspaceID: wsID, Query: catalog.ListQuery{PageSize: 100}}); err == nil {
			for _, env := range envPage.Items {
				listedEnvs = append(listedEnvs, env.ID)
			}
		}
		for _, envID := range f.envs[wsID] {
			_, openErr := cat.GetEnvironment(ctx, p, catalog.GetEnvironmentInput{OrgID: f.orgID, WorkspaceID: wsID, EnvironmentID: envID})
			if listed := slices.Contains(listedEnvs, envID); listed != (openErr == nil) {
				t.Errorf("environment %d: listed=%v, open error=%v", envID, listed, openErr)
			}
		}

		var wsConns []int64
		if connPage, err := cat.ListConnections(ctx, p, catalog.ListConnectionsInput{OrgID: f.orgID, WorkspaceID: wsID, PageSize: 100}); err == nil {
			for _, conn := range connPage.Items {
				wsConns = append(wsConns, conn.ID)
			}
		}
		for _, conn := range f.conns[wsID] {
			envID := conn.EnvironmentID
			_, _, openErr := requirer.Connection(ctx, p, catalog.ConnRef{OrgID: f.orgID, WorkspaceID: wsID, EnvironmentID: &envID, ConnectionID: conn.ID}, access.ListableConnectionPermissions...)
			if listed := slices.Contains(wsConns, conn.ID); listed != (openErr == nil) {
				t.Errorf("connection %d: listed=%v, open error=%v", conn.ID, listed, openErr)
			}
		}
		listedConns = append(listedConns, wsConns...)
	}
	return listedConns
}

func TestCatalogListsMatchOpenPathsWithExpiredBindingAndCeiling(t *testing.T) {
	f := newDiscoveryParityFixture(t)
	live := f.conns[f.workspaces[0]][0].ID
	member := accountPrincipal(f.memberID)

	cases := []struct {
		name    string
		ceiling *access.ScopeSet
		want    []int64
	}{
		{name: "no ceiling", want: []int64{live}},
		{name: "ceiling admits conn:read", ceiling: &access.ScopeSet{Permissions: []string{access.PermConnRead}}, want: []int64{live}},
		{name: "ceiling without conn:read", ceiling: &access.ScopeSet{Permissions: []string{access.PermConnExecute}}},
		{name: "empty ceiling", ceiling: &access.ScopeSet{Permissions: []string{}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := member
			p.Ceiling = tc.ceiling
			got := f.assertListsMatchOpenPaths(t, p)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("listed connections = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCatalogListsConnectionsByReadOrRuntimePermission(t *testing.T) {
	f := newDiscoveryParityFixture(t)
	unbound := f.conns[f.workspaces[1]]
	bindTestRole(t, f.deps, f.orgID, "query only", []string{access.PermConnDQL}, f.memberID, "connection", unbound[0].ID, nil)
	bindTestRole(t, f.deps, f.orgID, "detail only", []string{access.PermConnUpdate, access.PermConnDelete, access.PermConnRevealSecret}, f.memberID, "connection", unbound[1].ID, nil)
	live := f.conns[f.workspaces[0]][0].ID

	member := accountPrincipal(f.memberID)
	got := f.assertListsMatchOpenPaths(t, member)
	if want := []int64{live, unbound[0].ID}; !slices.Equal(sortedIDs(got), sortedIDs(want)) {
		t.Fatalf("listed connections = %v, want %v", got, want)
	}

	scoped := member
	scoped.Ceiling = &access.ScopeSet{Permissions: []string{access.PermConnRead}}
	got = f.assertListsMatchOpenPaths(t, scoped)
	if want := []int64{live}; !slices.Equal(got, want) {
		t.Fatalf("listed connections under a conn:read ceiling = %v, want %v", got, want)
	}
}

func sortedIDs(ids []int64) []int64 {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	return sorted
}
