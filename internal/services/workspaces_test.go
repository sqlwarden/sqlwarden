package services

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/files"
	"github.com/sqlwarden/internal/settings"
)

type workspaceRevoker struct {
	execution.Revoker
	mu    sync.Mutex
	err   error
	calls [][2]string
}

func (r *workspaceRevoker) RevokeWorkspaceAccount(_ context.Context, workspaceID, accountID string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, [2]string{workspaceID, accountID})
	return 1, r.err
}

func hierarchyRows(t *testing.T, deps Deps, childType string, childID int64, parentType string, parentID int64) int {
	t.Helper()
	n, err := deps.DB.NewSelect().TableExpr("resource_hierarchy").
		Where("child_type = ? AND child_id = ? AND parent_type = ? AND parent_id = ?", childType, childID, parentType, parentID).
		Count(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func workspaceRoleCount(t *testing.T, deps Deps, orgID int64, workspaceID *int64) int {
	t.Helper()
	q := deps.DB.NewSelect().TableExpr("roles").Where("org_id = ?", orgID)
	if workspaceID == nil {
		q = q.Where("workspace_id IS NOT NULL")
	} else {
		q = q.Where("workspace_id = ?", *workspaceID)
	}
	n, err := q.Count(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCatalogCreateWorkspaceWritesHierarchyAndSeedsRoles(t *testing.T) {
	deps := newTestDeps(t)
	svc, infra, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, owner := seedOwnedOrg(t, svc, deps, "create-workspace")

	ws, err := svc.Catalog.CreateWorkspace(ctx, accountPrincipal(owner.ID), func() catalog.CreateWorkspaceInput {
		in := catalog.CreateWorkspaceInput{Name: "Engineering"}
		in.OrgID = org.ID
		return in
	}())
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, ws.EnvironmentCount, 1)
	assert.Equal(t, hierarchyRows(t, deps, "workspace", ws.ID, "org", org.ID), 1)
	if workspaceRoleCount(t, deps, org.ID, &ws.ID) == 0 {
		t.Fatal("workspace builtin roles were not seeded")
	}
	if !infra.Policy.Can(ctx, owner.ID, org.ID, "org", "workspace", ws.ID, "ws:delete") {
		t.Fatal("creator was not bound as workspace administrator")
	}

	env, err := svc.Catalog.CreateEnvironment(ctx, accountPrincipal(owner.ID), catalog.CreateEnvironmentInput{OrgID: org.ID, WorkspaceID: ws.ID, EnvironmentInput: catalog.EnvironmentInput{Name: "Staging"}})
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, hierarchyRows(t, deps, "environment", env.ID, "workspace", ws.ID), 1)

	if _, err := svc.Catalog.DeleteWorkspace(ctx, accountPrincipal(owner.ID), catalog.DeleteWorkspaceInput{OrgID: org.ID, WorkspaceID: ws.ID}); err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, hierarchyRows(t, deps, "workspace", ws.ID, "org", org.ID), 0)
}

func TestWorkspaceStoreCreateOwnedWorkspaceRollsBackOnSeedFailure(t *testing.T) {
	deps := newTestDeps(t)
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, _ := seedOwnedOrg(t, svc, deps, "workspace-rollback")

	store := workspaceStore{DB: deps.DB, enforcer: deps.Enforcer}
	if _, err := store.CreateOwnedWorkspace(ctx, org.ID, 99999999, "Rollback Workspace", ""); err == nil {
		t.Fatal("expected workspace seed failure")
	}

	workspaces, err := deps.DB.ListWorkspacesPage(ctx, database.ListWorkspacesParams{OwnerType: "org", OwnerID: org.ID, Name: "Rollback Workspace", Page: 1, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, workspaces.Total, 0)
	assert.Equal(t, workspaceRoleCount(t, deps, org.ID, nil), 0)
}

func TestCatalogListWorkspacesExcludesUnreadableWorkspaces(t *testing.T) {
	deps := newTestDeps(t)
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, owner := seedOwnedOrg(t, svc, deps, "list-workspaces")
	member, err := deps.DB.InsertAccount(ctx, "list-member@example.com", "Member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.AddOrgMember(ctx, org.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	visible, err := svc.Catalog.CreateWorkspace(ctx, accountPrincipal(owner.ID), func() catalog.CreateWorkspaceInput {
		in := catalog.CreateWorkspaceInput{Name: "Visible"}
		in.OrgID = org.ID
		return in
	}())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Catalog.CreateWorkspace(ctx, accountPrincipal(owner.ID), func() catalog.CreateWorkspaceInput {
		in := catalog.CreateWorkspaceInput{Name: "Hidden"}
		in.OrgID = org.ID
		return in
	}()); err != nil {
		t.Fatal(err)
	}
	if err := svc.Catalog.AddWorkspaceMember(ctx, accountPrincipal(owner.ID), catalog.AddWorkspaceMemberInput{OrgID: org.ID, WorkspaceID: visible.ID, AccountID: member.ID}); err != nil {
		t.Fatal(err)
	}

	page, err := svc.Catalog.ListWorkspaces(ctx, accountPrincipal(member.ID), catalog.ListWorkspacesInput{OrgID: org.ID, Query: catalog.ListQuery{Page: 1, PageSize: 25}})
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, page.Total, 1)
	assert.Equal(t, page.Items[0].ID, visible.ID)

	ownerPage, err := svc.Catalog.ListWorkspaces(ctx, accountPrincipal(owner.ID), catalog.ListWorkspacesInput{OrgID: org.ID, Query: catalog.ListQuery{Page: 1, PageSize: 25}})
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, ownerPage.Total, 2)
}

func TestCatalogWorkspaceMembershipRequiresOrgMemberAndRevokesOnRemoval(t *testing.T) {
	deps := newTestDeps(t)
	revoker := &workspaceRevoker{Revoker: deps.Runtime}
	deps.Revoker = revoker
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, owner := seedOwnedOrg(t, svc, deps, "workspace-members")
	ws, err := svc.Catalog.CreateWorkspace(ctx, accountPrincipal(owner.ID), func() catalog.CreateWorkspaceInput {
		in := catalog.CreateWorkspaceInput{Name: "Engineering"}
		in.OrgID = org.ID
		return in
	}())
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := deps.DB.InsertAccount(ctx, "ws-outsider@example.com", "Outsider", nil)
	if err != nil {
		t.Fatal(err)
	}
	err = svc.Catalog.AddWorkspaceMember(ctx, accountPrincipal(owner.ID), catalog.AddWorkspaceMemberInput{OrgID: org.ID, WorkspaceID: ws.ID, AccountID: outsider.ID})
	assert.ErrorIs(t, err, catalog.ErrNotFound)

	member, err := deps.DB.InsertAccount(ctx, "ws-member@example.com", "Member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.AddOrgMember(ctx, org.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	assert.Nil(t, svc.Catalog.AddWorkspaceMember(ctx, accountPrincipal(owner.ID), catalog.AddWorkspaceMemberInput{OrgID: org.ID, WorkspaceID: ws.ID, AccountID: member.ID}))
	status, err := svc.Catalog.RemoveWorkspaceMember(ctx, accountPrincipal(owner.ID), catalog.RemoveWorkspaceMemberInput{OrgID: org.ID, WorkspaceID: ws.ID, AccountID: member.ID})
	assert.Nil(t, err)
	assert.Equal(t, status.Pending, false)

	want := [2]string{strconv.FormatInt(ws.ID, 10), strconv.FormatInt(member.ID, 10)}
	if len(revoker.calls) != 1 || revoker.calls[0] != want {
		t.Fatalf("revoke calls = %v, want [%v]", revoker.calls, want)
	}
	assert.Equal(t, sessionRevokeJobs(t, deps), 0)
}

func TestFilesDeniesOutsidersAndForeignWorkspaces(t *testing.T) {
	deps := newTestDeps(t)
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, owner := seedOwnedOrg(t, svc, deps, "files-principal")
	other, _ := seedOwnedOrg(t, svc, deps, "files-principal-other")
	foreign, err := deps.DB.InsertWorkspace(ctx, &other.ID, "org", other.ID, "Foreign", "")
	if err != nil {
		t.Fatal(err)
	}
	ws, err := svc.Catalog.CreateWorkspace(ctx, accountPrincipal(owner.ID), func() catalog.CreateWorkspaceInput {
		in := catalog.CreateWorkspaceInput{Name: "Engineering"}
		in.OrgID = org.ID
		return in
	}())
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := deps.DB.InsertAccount(ctx, "files-outsider@example.com", "Outsider", nil)
	if err != nil {
		t.Fatal(err)
	}

	scope := files.Scope{OrgID: org.ID, WorkspaceID: ws.ID, Visibility: files.VisibilityShared}
	_, err = svc.Files.List(ctx, accountPrincipal(outsider.ID), files.ListInput{Scope: scope})
	assert.ErrorIs(t, err, access.ErrNotFound)

	scope.WorkspaceID = foreign.ID
	_, err = svc.Files.List(ctx, accountPrincipal(owner.ID), files.ListInput{Scope: scope})
	assert.ErrorIs(t, err, access.ErrNotFound)
}

func TestFileRevisionsFollowWorkspaceEffectiveSettings(t *testing.T) {
	deps := newTestDeps(t)
	ctx := context.Background()
	if err := settings.InitializeInstanceBaseURL(ctx, deps.DB, "https://sqlwarden.example.com"); err != nil {
		t.Fatal(err)
	}
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	org, owner := seedOwnedOrg(t, svc, deps, "files-revisions")
	ws, err := svc.Catalog.CreateWorkspace(ctx, accountPrincipal(owner.ID), func() catalog.CreateWorkspaceInput {
		in := catalog.CreateWorkspaceInput{Name: "Revisions"}
		in.OrgID = org.ID
		return in
	}())
	if err != nil {
		t.Fatal(err)
	}
	accessWS := access.Workspace{ID: ws.ID, OrgID: ws.OrgID, OwnerType: ws.OwnerType, OwnerID: ws.OwnerID, Name: ws.Name}

	revisions := fileRevisions{settings: svc.Settings}
	got, err := revisions.WorkspaceRevisions(ctx, accessWS)
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, got.Policy, files.RevisionPolicyVersioned)
	assert.Equal(t, got.KeepLatest, database.DefaultFileRevisionsKeepLatest)

	disabled := false
	if _, err := svc.Settings.UpdateOrg(ctx, accountPrincipal(owner.ID), settings.UpdateOrgInput{
		OrgID:                org.ID,
		FileRevisionsEnabled: settings.Patch[bool]{Set: true, Value: &disabled},
	}); err != nil {
		t.Fatal(err)
	}
	got, err = revisions.WorkspaceRevisions(ctx, accessWS)
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, got.Policy, files.RevisionPolicyDisabled)
}

func TestCatalogWorkspaceMemberRemovalQueuesRetryWhenRevocationFails(t *testing.T) {
	deps := newTestDeps(t)
	deps.Revoker = &workspaceRevoker{Revoker: deps.Runtime, err: errors.New("runtime unavailable")}
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, owner := seedOwnedOrg(t, svc, deps, "workspace-revoke-retry")
	ws, err := svc.Catalog.CreateWorkspace(ctx, accountPrincipal(owner.ID), func() catalog.CreateWorkspaceInput {
		in := catalog.CreateWorkspaceInput{Name: "Engineering"}
		in.OrgID = org.ID
		return in
	}())
	if err != nil {
		t.Fatal(err)
	}

	status, err := svc.Catalog.RemoveWorkspaceMember(ctx, accountPrincipal(owner.ID), catalog.RemoveWorkspaceMemberInput{OrgID: org.ID, WorkspaceID: ws.ID, AccountID: owner.ID})
	assert.Nil(t, err)
	assert.Equal(t, status.Pending, true)
	assert.Equal(t, sessionRevokeJobs(t, deps), 1)
}
