package web

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
)

const (
	ownerOnlyPermissionMessage = "Only the built-in Owner role can include \"Delete organization\" or \"Transfer ownership\". To give someone these permissions, make them an owner."
	ownerLevelRoleMessage      = "This custom role can delete the organization or transfer its ownership, so it can no longer be assigned. Assign the built-in Owner role instead, or remove these permissions from the role first."
	ownerLevelTeamMessage      = "This team has a custom role that can delete the organization or transfer its ownership, so nobody can be added to it. Revoke that role assignment, or remove these permissions from the role first."
)

// bindRoleAsBefore assigns a role the way versions before the owner-only rule
// did, so that a test can start with an assignment that is refused today.
func bindRoleAsBefore(t *testing.T, app *application, orgID, roleID int64, subjectType string, subjectID, grantedBy int64) {
	t.Helper()
	if err := testEnforcer(app).BindRole(context.Background(), orgID, roleID, subjectType, subjectID, "org", orgID, grantedBy); err != nil {
		t.Fatal(err)
	}
}

func (f *ownerRemovalFixture) bindAsBefore(t *testing.T, roleID int64, subjectType string, subjectID int64) {
	t.Helper()
	bindRoleAsBefore(t, f.app, f.org.ID, roleID, subjectType, subjectID, f.owner.ID)
}

func (f *ownerRemovalFixture) can(t *testing.T, accountID int64, permission string) bool {
	t.Helper()
	return testEnforcer(f.app).Can(context.Background(), accountID, f.org.ID, "org", "org", f.org.ID, permission)
}

func fieldError(res testResponse, field string) any {
	body, _ := res.BodyFields["error"].(map[string]any)
	fields, _ := body["field_errors"].(map[string]any)
	return fields[field]
}

func assertFieldError(t *testing.T, res testResponse, field, message string) {
	t.Helper()
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
	assert.Equal(t, fieldError(res, field), any(message))
}

func TestCustomRoleCannotGainOwnerLevelPermission(t *testing.T) {
	t.Parallel()
	f := newOwnerRemovalFixture(t)
	ordinary := "/roles/" + strconv.FormatInt(createRoleForTest(t, f.app, f.org.ID, nil, "org", access.PermOrgRead), 10)
	deleter := "/roles/" + strconv.FormatInt(createRoleForTest(t, f.app, f.org.ID, nil, "org", access.PermOrgDelete), 10)
	stored := func() [2]int {
		return [2]int{
			f.count(t, "SELECT COUNT(*) FROM roles WHERE org_id = ?", f.org.ID),
			f.count(t, "SELECT COUNT(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id WHERE r.org_id = ?", f.org.ID),
		}
	}
	before := stored()
	for caller, token := range map[string]string{"owner": f.ownerToken, "administrator": f.adminToken} {
		for _, permission := range []string{access.PermOrgDelete, access.PermOrgTransferOwnership} {
			t.Run(caller+"/"+permission, func(t *testing.T) {
				body := map[string]any{"name": "HR helper", "permissions": []string{access.PermOrgRead, permission}}
				assertFieldError(t, f.send(t, http.MethodPost, "/roles", body, token), "permissions", ownerOnlyPermissionMessage)
				assertFieldError(t, f.send(t, http.MethodPatch, ordinary, body, token), "permissions", ownerOnlyPermissionMessage)
			})
		}
		t.Run(caller+"/second owner-level permission", func(t *testing.T) {
			body := map[string]any{"name": "Deleter", "permissions": []string{access.PermOrgDelete, access.PermOrgTransferOwnership}}
			assertFieldError(t, f.send(t, http.MethodPatch, deleter, body, token), "permissions", ownerOnlyPermissionMessage)
		})
	}
	assert.Equal(t, stored(), before)
}

func TestOldOwnerLevelRoleCannotBeAssigned(t *testing.T) {
	t.Parallel()
	f := newOwnerRemovalFixture(t)
	roleID := createRoleForTest(t, f.app, f.org.ID, nil, "org", access.PermOrgTransferOwnership)
	f.bindAsBefore(t, roleID, access.SubjectTypeAccount, f.target.ID)
	bindings := func() int {
		return f.count(t, "SELECT COUNT(*) FROM role_bindings WHERE org_id = ?", f.org.ID)
	}
	before := bindings()

	for subjectType, subjectID := range map[string]int64{
		access.SubjectTypeAccount: f.admin.ID, access.SubjectTypeTeam: f.team.ID, access.SubjectTypeOrgMembers: f.org.ID,
	} {
		t.Run(subjectType, func(t *testing.T) {
			res := grantOrgPolicyRole(t, f.app, f.ownerToken, f.org.Slug, roleID, subjectType, subjectID)
			assertFieldError(t, res, "role_id", ownerLevelRoleMessage)
			assert.Equal(t, grantOrgPolicyRole(t, f.app, f.adminToken, f.org.Slug, roleID, subjectType, subjectID).StatusCode, http.StatusForbidden)
		})
	}
	t.Run("the same assignment again", func(t *testing.T) {
		assert.Equal(t, grantOrgPolicyRole(t, f.app, f.ownerToken, f.org.Slug, roleID, access.SubjectTypeAccount, f.target.ID).StatusCode, http.StatusNoContent)
	})
	assert.Equal(t, bindings(), before)
	assert.Equal(t, f.can(t, f.target.ID, access.PermOrgTransferOwnership), true)
	assert.Equal(t, f.can(t, f.admin.ID, access.PermOrgTransferOwnership), false)

	t.Run("an expired assignment", func(t *testing.T) {
		if _, err := testDB(f.app).NewRaw("UPDATE role_bindings SET expires_at = ? WHERE role_id = ?", time.Now().Add(-time.Hour), roleID).Exec(context.Background()); err != nil {
			t.Fatal(err)
		}
		res := grantOrgPolicyRole(t, f.app, f.ownerToken, f.org.Slug, roleID, access.SubjectTypeAccount, f.target.ID)
		assertFieldError(t, res, "role_id", ownerLevelRoleMessage)
	})
}

func TestTeamWithOldOwnerLevelRoleTakesNoNewMembers(t *testing.T) {
	t.Parallel()
	f := newOwnerRemovalFixture(t)
	roleID := createRoleForTest(t, f.app, f.org.ID, nil, "org", access.PermOrgDelete)
	f.bindAsBefore(t, roleID, access.SubjectTypeTeam, f.team.ID)
	add := func(accountID int64, token string) testResponse {
		return f.send(t, http.MethodPost, "/teams/leads/members", map[string]any{"account_id": accountID}, token)
	}
	for _, token := range []string{f.ownerToken, f.adminToken} {
		assertFieldError(t, add(f.admin.ID, token), "account_id", ownerLevelTeamMessage)
	}
	assert.Equal(t, f.can(t, f.admin.ID, access.PermOrgDelete), false)
	assert.Equal(t, f.count(t, "SELECT COUNT(*) FROM team_members WHERE team_id = ?", f.team.ID), 1)

	// Someone who is already in the team keeps the permission.
	assert.Equal(t, add(f.target.ID, f.ownerToken).StatusCode, http.StatusNoContent)
	assert.Equal(t, f.can(t, f.target.ID, access.PermOrgDelete), true)

	binding := f.count(t, "SELECT id FROM role_bindings WHERE role_id = ?", roleID)
	assert.Equal(t, f.send(t, http.MethodDelete, "/policies/"+strconv.Itoa(binding), nil, f.ownerToken).StatusCode, http.StatusNoContent)
	assert.Equal(t, add(f.admin.ID, f.ownerToken).StatusCode, http.StatusNoContent)
}

func TestBuiltinOwnerRoleStillWorksForTeams(t *testing.T) {
	t.Parallel()
	f := newOwnerRemovalFixture(t)
	f.grant(t, f.role(t, access.BuiltinOrgOwnerRole), access.SubjectTypeTeam, f.team.ID)
	res := f.send(t, http.MethodPost, "/teams/leads/members", map[string]any{"account_id": f.admin.ID}, f.ownerToken)
	assert.Equal(t, res.StatusCode, http.StatusNoContent)
	assert.Equal(t, f.can(t, f.admin.ID, access.PermOrgDelete), true)
}

func TestOldOwnerLevelRoleCanBeEditedAndCleanedUp(t *testing.T) {
	t.Parallel()
	f := newOwnerRemovalFixture(t)
	roleID := createRoleForTest(t, f.app, f.org.ID, nil, "org", access.PermOrgDelete)
	f.bindAsBefore(t, roleID, access.SubjectTypeAccount, f.target.ID)
	path := "/roles/" + strconv.FormatInt(roleID, 10)
	assignable := func() any {
		t.Helper()
		role := f.send(t, http.MethodGet, path, nil, f.ownerToken)
		list := f.send(t, http.MethodGet, "/roles?name="+role.BodyFields["name"].(string), nil, f.ownerToken)
		listed := list.BodyFields["items"].([]any)[0].(map[string]any)["is_assignable"]
		assert.Equal(t, listed, role.BodyFields["is_assignable"])
		return listed
	}
	assert.Equal(t, assignable(), any(false))

	// An Administrator may edit the rest of the role, as before.
	res := f.send(t, http.MethodPatch, path, map[string]any{"name": "Closer", "description": "Changed", "permissions": []string{access.PermOrgDelete, access.PermOrgRead}}, f.adminToken)
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, f.can(t, f.target.ID, access.PermOrgDelete), true)

	remove := map[string]any{"name": "Closer", "permissions": []string{access.PermOrgRead}}
	refused := f.send(t, http.MethodPatch, path, remove, f.adminToken)
	assert.Equal(t, refused.StatusCode, http.StatusForbidden)
	assert.Equal(t, refused.errorField("message"), "This role can delete the organization or transfer its ownership. To remove a permission that allows this, you need the same permission.")
	assert.Equal(t, f.send(t, http.MethodPatch, path, remove, f.ownerToken).StatusCode, http.StatusOK)
	assert.Equal(t, assignable(), any(true))
	f.grant(t, roleID, access.SubjectTypeAccount, f.admin.ID)

	unused := createRoleForTest(t, f.app, f.org.ID, nil, "org", access.PermOrgDelete)
	assert.Equal(t, f.send(t, http.MethodDelete, "/roles/"+strconv.FormatInt(unused, 10), nil, f.ownerToken).StatusCode, http.StatusNoContent)
}

func TestPermissionCatalogMarksOwnerOnlyPermissions(t *testing.T) {
	t.Parallel()
	f := newOwnerRemovalFixture(t)
	res := f.send(t, http.MethodGet, "/permissions", nil, f.targetToken)
	scopes := res.BodyFields["scope_details"].(map[string]any)
	marked := 0
	for scope, details := range scopes {
		for _, item := range details.([]any) {
			definition := item.(map[string]any)
			if definition["owner_only"] != true {
				continue
			}
			marked++
			if key := definition["key"]; scope != "org" || key != access.PermOrgDelete && key != access.PermOrgTransferOwnership {
				t.Errorf("%v in %s is marked owner_only", key, scope)
			}
		}
	}
	assert.Equal(t, marked, 2)
}
