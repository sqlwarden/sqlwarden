package web

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/database"
)

// ownerRemovalFixture is an organization with an owner, an administrator, a
// target member without a role, and the team "leads", which the target is in.
type ownerRemovalFixture struct {
	app                    *application
	org                    database.Organization
	owner, admin, target   database.Account
	ownerToken, adminToken string
	targetToken            string
	team                   database.Team
}

func newOwnerRemovalFixture(t *testing.T) *ownerRemovalFixture {
	t.Helper()
	ctx := context.Background()
	f := &ownerRemovalFixture{app: newTestApp(t)}
	f.owner, f.ownerToken, f.org = seedOrgOwner(t, f.app, uniqueEmail(t, "removal-owner"), "Removal Owner", "Owner Removal")
	f.admin, f.adminToken = seedAccountWithToken(t, f.app, uniqueEmail(t, "removal-admin"), "Removal Admin")
	f.target, f.targetToken = seedAccountWithToken(t, f.app, uniqueEmail(t, "removal-target"), "Removal Target")
	db := testDB(f.app)
	for _, id := range []int64{f.admin.ID, f.target.ID} {
		if err := db.AddOrgMember(ctx, f.org.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	if f.team, err = db.InsertTeam(ctx, f.org.ID, "leads", "Leads"); err != nil {
		t.Fatal(err)
	}
	if err := db.AddTeamMember(ctx, f.team.ID, f.target.ID); err != nil {
		t.Fatal(err)
	}
	f.grant(t, f.role(t, access.BuiltinOrgAdminRole), access.SubjectTypeAccount, f.admin.ID)
	return f
}

func (f *ownerRemovalFixture) role(t *testing.T, name string) int64 {
	t.Helper()
	var id int64
	if err := testDB(f.app).NewRaw("SELECT id FROM roles WHERE org_id = ? AND name = ? AND workspace_id IS NULL", f.org.ID, name).Scan(context.Background(), &id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *ownerRemovalFixture) grant(t *testing.T, roleID int64, subjectType string, subjectID int64) {
	t.Helper()
	assert.Equal(t, grantOrgPolicyRole(t, f.app, f.ownerToken, f.org.Slug, roleID, subjectType, subjectID).StatusCode, http.StatusNoContent)
}

func (f *ownerRemovalFixture) send(t *testing.T, method, path string, body map[string]any, token string) testResponse {
	t.Helper()
	return send(t, newAuthRequest(t, method, "/api/v1/orgs/"+f.org.Slug+path, body, token), f.app.routes())
}

func (f *ownerRemovalFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := testDB(f.app).NewRaw(query, args...).Scan(context.Background(), &n); err != nil {
		t.Fatal(err)
	}
	return n
}

// access counts every row that gives the target or the team its access.
func (f *ownerRemovalFixture) access(t *testing.T) int {
	t.Helper()
	return f.count(t, `SELECT
		(SELECT COUNT(*) FROM org_members WHERE org_id = ? AND account_id = ?) +
		(SELECT COUNT(*) FROM teams WHERE id = ?) +
		(SELECT COUNT(*) FROM team_members WHERE team_id = ?) +
		(SELECT COUNT(*) FROM role_bindings WHERE org_id = ?)`, f.org.ID, f.target.ID, f.team.ID, f.team.ID, f.org.ID)
}

func TestAdministratorCannotTakeOwnerLevelPermissions(t *testing.T) {
	t.Parallel()
	member := func(f *ownerRemovalFixture) string { return "/members/" + strconv.FormatInt(f.target.ID, 10) }
	team := func(*ownerRemovalFixture) string { return "/teams/leads" }
	const (
		memberMessage     = "This member can delete the organization or transfer its ownership. To remove them, you need the same permissions."
		teamMemberMessage = "This team lets its members delete the organization or transfer its ownership. To remove a member from it, you need the same permissions."
		teamMessage       = "This team lets its members delete the organization or transfer its ownership. To delete it, you need the same permissions."
	)
	cases := map[string]struct {
		custom  bool
		viaTeam bool
		path    func(*ownerRemovalFixture) string
		message string
	}{
		"remove an owner":                                {path: member, message: memberMessage},
		"remove an owner through a team":                 {viaTeam: true, path: member, message: memberMessage},
		"remove a member with a custom owner-level role": {custom: true, path: member, message: memberMessage},
		"remove a member from an owner team":             {viaTeam: true, path: func(f *ownerRemovalFixture) string { return team(f) + member(f) }, message: teamMemberMessage},
		"remove a member from a custom owner-level team": {custom: true, viaTeam: true, path: func(f *ownerRemovalFixture) string { return team(f) + member(f) }, message: teamMemberMessage},
		"delete an owner team":                           {viaTeam: true, path: team, message: teamMessage},
		"delete a team with a custom owner-level role":   {custom: true, viaTeam: true, path: team, message: teamMessage},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newOwnerRemovalFixture(t)
			var roleID int64
			if tc.custom {
				roleID = createRoleForTest(t, f.app, f.org.ID, nil, "org", access.PermOrgDelete)
			} else {
				roleID = f.role(t, access.BuiltinOrgOwnerRole)
			}
			assign := f.grant
			if tc.custom {
				assign = f.bindAsBefore
			}
			if tc.viaTeam {
				assign(t, roleID, access.SubjectTypeTeam, f.team.ID)
			} else {
				assign(t, roleID, access.SubjectTypeAccount, f.target.ID)
			}
			before := f.access(t)

			res := f.send(t, http.MethodDelete, tc.path(f), nil, f.adminToken)
			assert.Equal(t, res.StatusCode, http.StatusForbidden)
			assert.Equal(t, res.errorField("message"), tc.message)
			assert.Equal(t, f.access(t), before)
			assert.Equal(t, f.count(t, "SELECT COUNT(*) FROM audit_events WHERE action = ? AND subject_id = ?", audit.ActionAccessDenied, f.admin.ID), 1)

			assert.Equal(t, f.send(t, http.MethodDelete, tc.path(f), nil, f.ownerToken).StatusCode, http.StatusNoContent)
		})
	}
}

func TestAdministratorStillRemovesOrdinaryAccess(t *testing.T) {
	t.Parallel()
	f := newOwnerRemovalFixture(t)
	target := "/members/" + strconv.FormatInt(f.target.ID, 10)
	f.grant(t, f.role(t, access.BuiltinOrgAdminRole), access.SubjectTypeTeam, f.team.ID)
	for _, path := range []string{"/teams/leads" + target, "/teams/leads", target} {
		assert.Equal(t, f.send(t, http.MethodDelete, path, nil, f.adminToken).StatusCode, http.StatusNoContent)
	}
}

// A role with only org:transfer_ownership may change member roles, but not
// take org:delete from an owner.
func TestRoleChangeCannotTakeOwnerLevelPermissionTheCallerLacks(t *testing.T) {
	t.Parallel()
	f := newOwnerRemovalFixture(t)
	f.bindAsBefore(t, createRoleForTest(t, f.app, f.org.ID, nil, "org", access.PermOrgTransferOwnership), access.SubjectTypeAccount, f.admin.ID)
	f.grant(t, f.role(t, access.BuiltinOrgOwnerRole), access.SubjectTypeAccount, f.target.ID)
	path := "/members/" + strconv.FormatInt(f.target.ID, 10)
	body := map[string]any{"role": access.BuiltinOrgAdminRole}
	before := f.access(t)

	res := f.send(t, http.MethodPatch, path, body, f.adminToken)
	assert.Equal(t, res.StatusCode, http.StatusForbidden)
	assert.Equal(t, res.errorField("message"), "This member can delete the organization or transfer its ownership. To change their role, you need the same permissions.")
	assert.Equal(t, f.access(t), before)

	assert.Equal(t, f.send(t, http.MethodPatch, path, body, f.ownerToken).StatusCode, http.StatusOK)
	assert.Equal(t, f.send(t, http.MethodPatch, path, map[string]any{"role": access.BuiltinOrgMemberRole}, f.adminToken).StatusCode, http.StatusOK)
}
