package services

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/rbac"
)

func seedRBACOrg(t *testing.T) (*Services, Deps, database.Organization, database.Account, database.Account) {
	t.Helper()
	deps := newTestDeps(t)
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	org, owner := seedOwnedOrg(t, svc, deps, "rbac-org")
	member, err := deps.DB.InsertAccount(context.Background(), "rbac-member@example.com", "Member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.AddOrgMember(context.Background(), org.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	return svc, deps, org, owner, member
}

func orgBindings(t *testing.T, deps Deps, orgID, roleID, subjectID int64) []database.RoleBinding {
	t.Helper()
	var bindings []database.RoleBinding
	err := deps.DB.NewSelect().Model(&bindings).
		Where("org_id = ? AND role_id = ? AND subject_type = ? AND subject_id = ? AND resource_type = 'org'", orgID, roleID, access.SubjectTypeAccount, subjectID).
		Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return bindings
}

func TestRBACGrantPolicyIsIdempotent(t *testing.T) {
	svc, deps, org, owner, member := seedRBACOrg(t)
	ctx := context.Background()
	role, err := svc.RBAC.CreateRole(ctx, accountPrincipal(owner.ID), rbac.CreateRoleInput{OrgID: org.ID, Name: "Readers", Permissions: []string{access.PermPolicyRead}})
	if err != nil {
		t.Fatal(err)
	}
	in := rbac.GrantPolicyInput{RoleID: role.ID, SubjectType: access.SubjectTypeAccount, SubjectID: member.ID}
	for range 2 {
		in.OrgID = org.ID
		if err := svc.RBAC.GrantPolicy(ctx, accountPrincipal(owner.ID), in); err != nil {
			t.Fatal(err)
		}
	}
	assert.Equal(t, len(orgBindings(t, deps, org.ID, role.ID, member.ID)), 1)
}

func TestRBACExpiredBindingGrantsNothing(t *testing.T) {
	svc, deps, org, owner, member := seedRBACOrg(t)
	ctx := context.Background()
	role, err := svc.RBAC.CreateRole(ctx, accountPrincipal(owner.ID), rbac.CreateRoleInput{OrgID: org.ID, Name: "Policy readers", Permissions: []string{access.PermPolicyRead}})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RBAC.GrantPolicy(ctx, accountPrincipal(owner.ID), rbac.GrantPolicyInput{OrgID: org.ID, RoleID: role.ID, SubjectType: access.SubjectTypeAccount, SubjectID: member.ID}); err != nil {
		t.Fatal(err)
	}
	_, err = svc.RBAC.ListRoles(ctx, accountPrincipal(member.ID), rbac.ListRolesInput{OrgID: org.ID})
	assert.Nil(t, err)

	bindings := orgBindings(t, deps, org.ID, role.ID, member.ID)
	assert.Equal(t, len(bindings), 1)
	if _, err := deps.DB.NewUpdate().Model((*database.RoleBinding)(nil)).
		Set("expires_at = ?", time.Now().Add(-time.Minute)).
		Where("id = ?", bindings[0].ID).
		Exec(ctx); err != nil {
		t.Fatal(err)
	}
	deps.Enforcer.InvalidateOrgPolicy(org.ID)

	_, err = svc.RBAC.ListRoles(ctx, accountPrincipal(member.ID), rbac.ListRolesInput{OrgID: org.ID})
	assert.ErrorIs(t, err, access.ErrForbidden)
}

func TestRBACDeleteRoleInUseIsRefused(t *testing.T) {
	svc, _, org, owner, member := seedRBACOrg(t)
	ctx := context.Background()
	role, err := svc.RBAC.CreateRole(ctx, accountPrincipal(owner.ID), rbac.CreateRoleInput{OrgID: org.ID, Name: "Bound", Permissions: []string{access.PermOrgRead}})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RBAC.GrantPolicy(ctx, accountPrincipal(owner.ID), rbac.GrantPolicyInput{OrgID: org.ID, RoleID: role.ID, SubjectType: access.SubjectTypeAccount, SubjectID: member.ID}); err != nil {
		t.Fatal(err)
	}
	err = svc.RBAC.DeleteRole(ctx, accountPrincipal(owner.ID), rbac.DeleteRoleInput{OrgID: org.ID, RoleID: role.ID})
	var inUse access.RoleInUseError
	if !errors.As(err, &inUse) || inUse.BindingCount != 1 {
		t.Fatalf("DeleteRole error = %v, want role in use with one binding", err)
	}
	_, err = svc.RBAC.GetRole(ctx, accountPrincipal(owner.ID), rbac.GetRoleInput{OrgID: org.ID, RoleID: role.ID})
	assert.Nil(t, err)
}

func TestRBACRevokeLastOwnerIsRefused(t *testing.T) {
	svc, deps, org, owner, _ := seedRBACOrg(t)
	ctx := context.Background()
	ownerRoleID := builtinOrgRoleIDs(t, deps, org.ID)[access.BuiltinOrgOwnerRole]
	bindings := orgBindings(t, deps, org.ID, ownerRoleID, owner.ID)
	assert.Equal(t, len(bindings), 1)

	_, _, err := svc.RBAC.RevokePolicy(ctx, accountPrincipal(owner.ID), rbac.RevokePolicyInput{OrgID: org.ID, BindingID: bindings[0].ID})
	assert.ErrorIs(t, err, rbac.ErrLastOwner)
	assert.Equal(t, len(orgBindings(t, deps, org.ID, ownerRoleID, owner.ID)), 1)
}

func TestRBACWorkspacePolicyBindsOnlyInsideWorkspace(t *testing.T) {
	svc, deps, org, owner, member := seedRBACOrg(t)
	ctx := context.Background()
	p := accountPrincipal(owner.ID)
	ws, err := svc.Catalog.CreateWorkspace(ctx, p, func() catalog.CreateWorkspaceInput {
		in := catalog.CreateWorkspaceInput{Name: "Engineering"}
		in.OrgID = org.ID
		return in
	}())
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.Catalog.CreateWorkspace(ctx, p, func() catalog.CreateWorkspaceInput {
		in := catalog.CreateWorkspaceInput{Name: "Finance"}
		in.OrgID = org.ID
		return in
	}())
	if err != nil {
		t.Fatal(err)
	}
	ownEnv, err := deps.DB.InsertEnvironment(ctx, ws.ID, "prod", "")
	if err != nil {
		t.Fatal(err)
	}
	otherEnv, err := deps.DB.InsertEnvironment(ctx, other.ID, "prod", "")
	if err != nil {
		t.Fatal(err)
	}
	role, err := svc.RBAC.CreateWorkspaceRole(ctx, p, rbac.CreateWorkspaceRoleInput{OrgID: org.ID, WorkspaceID: ws.ID, Name: "Env readers", ScopeType: "environment", Permissions: []string{access.PermEnvRead}})
	if err != nil {
		t.Fatal(err)
	}

	_, err = svc.RBAC.GrantWorkspacePolicy(ctx, p, rbac.GrantWorkspacePolicyInput{OrgID: org.ID, WorkspaceID: ws.ID, RoleID: role.ID, SubjectType: access.SubjectTypeAccount, SubjectID: member.ID, ResourceType: "environment", ResourceID: otherEnv.ID})
	assert.ErrorIs(t, err, access.ErrNotFound)

	in := rbac.GrantWorkspacePolicyInput{RoleID: role.ID, SubjectType: access.SubjectTypeAccount, SubjectID: member.ID, ResourceType: "environment", ResourceID: ownEnv.ID}
	in.OrgID, in.WorkspaceID = org.ID, ws.ID
	for range 2 {
		if _, err := svc.RBAC.GrantWorkspacePolicy(ctx, p, in); err != nil {
			t.Fatal(err)
		}
	}
	var bindings []database.RoleBinding
	if err := deps.DB.NewSelect().Model(&bindings).Where("role_id = ?", role.ID).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, len(bindings), 1)
	assert.Equal(t, bindings[0].ResourceID, ownEnv.ID)

	_, err = svc.RBAC.GetWorkspacePolicy(ctx, p, rbac.GetWorkspacePolicyInput{OrgID: org.ID, WorkspaceID: other.ID, BindingID: bindings[0].ID})
	assert.ErrorIs(t, err, access.ErrNotFound)

	effective, err := svc.RBAC.EffectivePermissions(ctx, accountPrincipal(member.ID), rbac.EffectivePermissionsInput{OrgID: org.ID, Ref: rbac.ResourceRef{Type: "environment", ID: strconv.FormatInt(ownEnv.ID, 10)}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(effective.Permissions, access.PermEnvRead) {
		t.Fatalf("effective permissions = %v, want %s", effective.Permissions, access.PermEnvRead)
	}
}

func TestRBACBuiltinRoleIsImmutable(t *testing.T) {
	svc, deps, org, owner, _ := seedRBACOrg(t)
	ctx := context.Background()
	adminRoleID := builtinOrgRoleIDs(t, deps, org.ID)[access.BuiltinOrgAdminRole]
	_, _, err := svc.RBAC.UpdateRole(ctx, accountPrincipal(owner.ID), rbac.UpdateRoleInput{OrgID: org.ID, RoleID: adminRoleID, Name: "Renamed"})
	assert.ErrorIs(t, err, rbac.ErrBuiltinRole)
	assert.ErrorIs(t, svc.RBAC.DeleteRole(ctx, accountPrincipal(owner.ID), rbac.DeleteRoleInput{OrgID: org.ID, RoleID: adminRoleID}), rbac.ErrBuiltinRole)
}

// The memory cache still says that the owner holds the role that another
// process has just revoked. The write decides on what is stored, and drops the
// cached access.
func TestRBACOwnerLevelChangeIgnoresStaleCache(t *testing.T) {
	ctx := context.Background()
	deps := newTestDeps(t)
	enforcer, err := access.New(deps.DB.DB, access.WithMemoryCache())
	if err != nil {
		t.Fatal(err)
	}
	deps.Enforcer, deps.Policy = enforcer, enforcer
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	org, owner := seedOwnedOrg(t, svc, deps, "stale-org")
	p := accountPrincipal(owner.ID)
	remover, err := svc.RBAC.CreateRole(ctx, p, rbac.CreateRoleInput{OrgID: org.ID, Name: "Remover", Permissions: []string{access.PermOrgDelete}})
	assert.Nil(t, err)
	manager, err := svc.RBAC.CreateRole(ctx, p, rbac.CreateRoleInput{OrgID: org.ID, Name: "Manager", Permissions: []string{access.PermPolicyModify, access.PermPolicyRead}})
	assert.Nil(t, err)
	grant := func(roleID int64) error {
		return svc.RBAC.GrantPolicy(ctx, p, rbac.GrantPolicyInput{OrgID: org.ID, RoleID: roleID, SubjectType: access.SubjectTypeAccount, SubjectID: owner.ID})
	}
	assert.Nil(t, grant(manager.ID))
	create := func() error {
		_, err := svc.RBAC.CreateRole(ctx, p, rbac.CreateRoleInput{OrgID: org.ID, Name: "Another", Permissions: []string{access.PermOrgDelete}})
		return err
	}
	update := func() error {
		_, _, err := svc.RBAC.UpdateRole(ctx, p, rbac.UpdateRoleInput{OrgID: org.ID, RoleID: remover.ID, Name: "Remover"})
		return err
	}
	revoke := func() error {
		_, _, err := svc.RBAC.RevokePolicy(ctx, p, rbac.RevokePolicyInput{OrgID: org.ID, BindingID: orgBindings(t, deps, org.ID, remover.ID, owner.ID)[0].ID})
		return err
	}

	ownerRole := builtinOrgRoleIDs(t, deps, org.ID)[access.BuiltinOrgOwnerRole]
	owned := orgBindings(t, deps, org.ID, ownerRole, owner.ID)[0]
	for name, change := range map[string]func() error{"grant": func() error { return grant(remover.ID) }, "create": create, "update": update, "revoke": revoke} {
		t.Run(name, func(t *testing.T) {
			if name == "revoke" {
				// Expired, so that it gives the caller nothing.
				expired := database.RoleBinding{OrgID: org.ID, RoleID: remover.ID, SubjectType: access.SubjectTypeAccount, SubjectID: owner.ID, ResourceType: "org", ResourceID: org.ID, CreatedAt: time.Now()}
				past := time.Now().Add(-time.Hour)
				expired.ExpiresAt = &past
				_, err := deps.DB.NewInsert().Model(&expired).Exec(ctx)
				assert.Nil(t, err)
			}
			_, err := svc.RBAC.ListRoles(ctx, p, rbac.ListRolesInput{OrgID: org.ID})
			assert.Nil(t, err)
			_, err = deps.DB.NewDelete().Model(&owned).WherePK().Exec(ctx)
			assert.Nil(t, err)

			assert.ErrorIs(t, change(), rbac.ErrPrivilegedPolicy)
			if enforcer.Can(ctx, owner.ID, org.ID, "org", "org", org.ID, access.PermOrgDelete) {
				t.Fatal("the cache still grants the revoked role")
			}

			_, err = deps.DB.NewInsert().Model(&owned).Exec(ctx)
			assert.Nil(t, err)
			enforcer.InvalidateOrgPolicy(org.ID)
			if name == "revoke" {
				assert.Nil(t, change())
			}
		})
	}
}
