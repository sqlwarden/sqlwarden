package database

import (
	"context"
	"slices"
	"testing"
)

func TestIsEffectiveWorkspaceMemberIncludesTeams(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			org, err := db.InsertOrg(ctx, "membership-"+driver, "Membership")
			if err != nil {
				t.Fatal(err)
			}
			memberID := testUsers["bob"].id
			if err := db.AddOrgMember(ctx, org.ID, memberID); err != nil {
				t.Fatal(err)
			}
			ws, err := db.InsertWorkspace(ctx, &org.ID, "org", org.ID, "Workspace", "")
			if err != nil {
				t.Fatal(err)
			}
			team, err := db.InsertTeam(ctx, org.ID, "developers", "Developers")
			if err != nil {
				t.Fatal(err)
			}
			if err := db.AddTeamMember(ctx, team.ID, memberID); err != nil {
				t.Fatal(err)
			}
			if _, err := db.AddWorkspaceTeam(ctx, ws.ID, team.ID, nil); err != nil {
				t.Fatal(err)
			}
			member, err := db.IsEffectiveWorkspaceMember(ctx, org.ID, ws.ID, memberID)
			if err != nil {
				t.Fatal(err)
			}
			if !member {
				t.Fatal("expected team-derived workspace membership")
			}
		})
	}
}

func TestGetTeamAccessScopeCoversAttachmentsAndBindings(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			org, err := db.InsertOrg(ctx, "team-scope-"+driver, "Team Scope")
			if err != nil {
				t.Fatal(err)
			}
			workspace := func(name string) Workspace {
				ws, err := db.InsertWorkspace(ctx, &org.ID, "org", org.ID, name, "")
				if err != nil {
					t.Fatal(err)
				}
				return ws
			}
			attached, wsBound, envBound, connBound, untouched := workspace("Attached"), workspace("Workspace"), workspace("Environment"), workspace("Connection"), workspace("Untouched")
			team, err := db.InsertTeam(ctx, org.ID, "analysts", "Analysts")
			if err != nil {
				t.Fatal(err)
			}
			other, err := db.InsertTeam(ctx, org.ID, "others", "Others")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.AddWorkspaceTeam(ctx, attached.ID, team.ID, nil); err != nil {
				t.Fatal(err)
			}
			env, err := db.InsertEnvironment(ctx, envBound.ID, "staging", "")
			if err != nil {
				t.Fatal(err)
			}
			conn, err := db.InsertConnection(ctx, connBound.ID, nil, "replica", "postgres", "open")
			if err != nil {
				t.Fatal(err)
			}
			role := insertTestRole(t, db, org.ID, nil, "reader", "connection", false, "conn:execute")
			insertTestRoleBinding(t, db, org.ID, role.ID, "team", team.ID, "workspace", wsBound.ID)
			insertTestRoleBinding(t, db, org.ID, role.ID, "team", team.ID, "environment", env.ID)
			insertTestRoleBinding(t, db, org.ID, role.ID, "team", team.ID, "connection", conn.ID)
			insertTestRoleBinding(t, db, org.ID, role.ID, "team", other.ID, "workspace", untouched.ID)

			scope, err := db.GetTeamAccessScope(ctx, org.ID, team.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := []int64{attached.ID, wsBound.ID, envBound.ID, connBound.ID}
			slices.Sort(want)
			if scope.OrgWide || !slices.Equal(scope.WorkspaceIDs, want) {
				t.Fatalf("scope = %+v, want workspaces %v and not org-wide", scope, want)
			}

			insertTestRoleBinding(t, db, org.ID, role.ID, "team", team.ID, "org", org.ID)
			scope, err = db.GetTeamAccessScope(ctx, org.ID, team.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !scope.OrgWide {
				t.Fatalf("scope = %+v, want org-wide after an organization binding", scope)
			}
		})
	}
}
