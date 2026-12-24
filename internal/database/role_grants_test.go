package database

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/uptrace/bun"
)

func orgGrant(orgID, roleID int64, subjectType string, subjectID, grantedBy int64, privileged ...string) RoleGrant {
	return RoleGrant{
		OrgID:        orgID,
		RoleID:       roleID,
		SubjectType:  subjectType,
		SubjectID:    subjectID,
		ResourceType: "org",
		ResourceID:   orgID,
		GrantedBy:    grantedBy,
		Privileged:   privileged,
	}
}

func countSubjectBindings(t *testing.T, db *DB, orgID int64, subjectType string, subjectID int64) int {
	t.Helper()
	return countTableRows(t, db, "role_bindings", "org_id = ? AND subject_type = ? AND subject_id = ?", orgID, subjectType, subjectID)
}

// waitForLockWait returns once another backend is waiting on a row or
// advisory lock, so the test can commit the transaction it is waiting for.
func waitForLockWait(t *testing.T, db *DB) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int
		if err := db.NewRaw("SELECT count(*) FROM pg_locks WHERE NOT granted").Scan(context.Background(), &waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for a blocked lock")
}

func TestGrantRoleCheckedBindsOnce(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			alice, bob := testUsers["alice"].id, testUsers["bob"].id
			orgID := seedOwnedOrg(t, db, "grant-once-"+driver, alice)
			if err := db.AddOrgMember(ctx, orgID, bob); err != nil {
				t.Fatal(err)
			}
			admin := findOrgRoleID(t, db, orgID, access.BuiltinOrgAdminRole)

			for i, want := range []bool{true, false} {
				created, err := db.GrantRoleChecked(ctx, orgGrant(orgID, admin, access.SubjectTypeAccount, bob, alice))
				if err != nil || created != want {
					t.Fatalf("grant %d = %v, %v; want %v", i, created, err, want)
				}
			}
			if got := countSubjectBindings(t, db, orgID, access.SubjectTypeAccount, bob); got != 1 {
				t.Fatalf("bindings = %d, want 1", got)
			}
		})
	}
}

func TestGrantRoleCheckedRefusesMissingSubject(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			alice, bob := testUsers["alice"].id, testUsers["bob"].id
			orgID := seedOwnedOrg(t, db, "grant-subject-"+driver, alice)
			admin := findOrgRoleID(t, db, orgID, access.BuiltinOrgAdminRole)
			if err := db.AddOrgMember(ctx, orgID, bob); err != nil {
				t.Fatal(err)
			}
			if err := db.RemoveOrgMemberAccess(ctx, orgID, bob, AccessActor{AccountID: alice}, "test"); err != nil {
				t.Fatal(err)
			}
			team, err := db.InsertTeam(ctx, orgID, "gone", "Gone")
			if err != nil {
				t.Fatal(err)
			}
			if err := db.DeleteTeam(ctx, team.ID, orgID, AccessActor{AccountID: alice}); err != nil {
				t.Fatal(err)
			}
			other := seedOwnedOrg(t, db, "grant-subject-other-"+driver, alice)
			otherTeam, err := db.InsertTeam(ctx, other, "other", "Other")
			if err != nil {
				t.Fatal(err)
			}

			cases := map[string]RoleGrant{
				"removed member":      orgGrant(orgID, admin, access.SubjectTypeAccount, bob, alice),
				"deleted team":        orgGrant(orgID, admin, access.SubjectTypeTeam, team.ID, alice),
				"foreign team":        orgGrant(orgID, admin, access.SubjectTypeTeam, otherTeam.ID, alice),
				"foreign org members": orgGrant(orgID, admin, access.SubjectTypeOrgMembers, other, alice),
				"workspace members":   orgGrant(orgID, admin, access.SubjectTypeWorkspaceMembers, orgID, alice),
			}
			for name, g := range cases {
				created, err := db.GrantRoleChecked(ctx, g)
				if created || !errors.Is(err, ErrGrantTargetNotFound) {
					t.Fatalf("%s: grant = %v, %v; want ErrGrantTargetNotFound", name, created, err)
				}
				if got := countSubjectBindings(t, db, orgID, g.SubjectType, g.SubjectID); got != 0 {
					t.Fatalf("%s: bindings = %d, want 0", name, got)
				}
			}
		})
	}
}

func TestGrantRoleCheckedRefusesResourceOutsideWorkspace(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			e := newEnforcer(t, db)
			alice := testUsers["alice"].id
			orgID := seedOwnedOrg(t, db, "grant-resource-"+driver, alice)
			ws, err := db.InsertWorkspace(ctx, &orgID, "org", orgID, "Workspace", "")
			if err != nil {
				t.Fatal(err)
			}
			sibling, err := db.InsertWorkspace(ctx, &orgID, "org", orgID, "Sibling", "")
			if err != nil {
				t.Fatal(err)
			}
			env, err := db.InsertEnvironment(ctx, ws.ID, "Env", "")
			if err != nil {
				t.Fatal(err)
			}
			siblingEnv, err := db.InsertEnvironment(ctx, sibling.ID, "Env", "")
			if err != nil {
				t.Fatal(err)
			}
			conn, err := db.InsertConnection(ctx, ws.ID, &env.ID, "Conn", "postgres", "open")
			if err != nil {
				t.Fatal(err)
			}
			envRole, err := e.CreateRole(ctx, orgID, &ws.ID, "Env role", "", "environment", nil)
			if err != nil {
				t.Fatal(err)
			}
			connRole, err := e.CreateRole(ctx, orgID, &ws.ID, "Conn role", "", "connection", nil)
			if err != nil {
				t.Fatal(err)
			}
			grant := func(roleID int64, resourceType string, resourceID int64) RoleGrant {
				return RoleGrant{
					OrgID: orgID, WorkspaceID: ws.ID, RoleID: roleID,
					SubjectType: access.SubjectTypeWorkspaceMembers, SubjectID: ws.ID,
					ResourceType: resourceType, ResourceID: resourceID, GrantedBy: alice,
				}
			}

			if created, err := db.GrantRoleChecked(ctx, grant(envRole, "environment", env.ID)); err != nil || !created {
				t.Fatalf("own environment grant = %v, %v", created, err)
			}
			if err := db.DeleteConnection(ctx, conn.ID); err != nil {
				t.Fatal(err)
			}
			cases := map[string]RoleGrant{
				"sibling environment": grant(envRole, "environment", siblingEnv.ID),
				"deleted connection":  grant(connRole, "connection", conn.ID),
				"role scope mismatch": grant(connRole, "environment", env.ID),
			}
			for name, g := range cases {
				created, err := db.GrantRoleChecked(ctx, g)
				if created || !errors.Is(err, ErrGrantTargetNotFound) {
					t.Fatalf("%s: grant = %v, %v; want ErrGrantTargetNotFound", name, created, err)
				}
			}
			if got := countSubjectBindings(t, db, orgID, access.SubjectTypeWorkspaceMembers, ws.ID); got != 1 {
				t.Fatalf("bindings = %d, want 1", got)
			}
		})
	}
}

func TestGrantRoleCheckedRefusesDeletedWorkspace(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			e := newEnforcer(t, db)
			alice := testUsers["alice"].id
			orgID := seedOwnedOrg(t, db, "grant-deleted-"+driver, alice)
			ws, err := db.InsertWorkspace(ctx, &orgID, "org", orgID, "Workspace", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := db.DeleteWorkspace(ctx, ws.ID); err != nil {
				t.Fatal(err)
			}
			roleID, err := e.CreateRole(ctx, orgID, nil, "Workspace role", "", "workspace", nil)
			if err != nil {
				t.Fatal(err)
			}
			g := RoleGrant{
				OrgID: orgID, WorkspaceID: ws.ID, RoleID: roleID,
				SubjectType: access.SubjectTypeWorkspaceMembers, SubjectID: ws.ID,
				ResourceType: "workspace", ResourceID: ws.ID, GrantedBy: alice,
			}
			if created, err := db.GrantRoleChecked(ctx, g); created || !errors.Is(err, ErrGrantTargetNotFound) {
				t.Fatalf("deleted workspace: grant = %v, %v; want ErrGrantTargetNotFound", created, err)
			}
		})
	}
}

func TestGrantRoleCheckedReportsRoleChanged(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			e := newEnforcer(t, db)
			alice, bob := testUsers["alice"].id, testUsers["bob"].id
			orgID := seedOwnedOrg(t, db, "grant-role-changed-"+driver, alice)
			if err := db.AddOrgMember(ctx, orgID, bob); err != nil {
				t.Fatal(err)
			}
			custom, err := e.CreateRole(ctx, orgID, nil, "Custom", "", "org", []string{access.PermOrgRead})
			if err != nil {
				t.Fatal(err)
			}
			if err := e.UpdateRole(ctx, custom, orgID, "Custom", "", []string{access.PermOrgRead}, []string{access.PermOrgRead, access.PermOrgDelete}); err != nil {
				t.Fatal(err)
			}
			owner := findOrgRoleID(t, db, orgID, access.BuiltinOrgOwnerRole)

			for name, g := range map[string]RoleGrant{
				"custom gained delete":   orgGrant(orgID, custom, access.SubjectTypeAccount, bob, alice),
				"owner checked as plain": orgGrant(orgID, owner, access.SubjectTypeAccount, bob, alice),
			} {
				created, err := db.GrantRoleChecked(ctx, g)
				if created || !errors.Is(err, access.ErrRoleChanged) {
					t.Fatalf("%s: grant = %v, %v; want ErrRoleChanged", name, created, err)
				}
			}
			if got := countSubjectBindings(t, db, orgID, access.SubjectTypeAccount, bob); got != 0 {
				t.Fatalf("bindings = %d, want 0", got)
			}

			g := orgGrant(orgID, owner, access.SubjectTypeAccount, bob, alice, access.PermOrgTransferOwnership, access.PermOrgDelete)
			if created, err := db.GrantRoleChecked(ctx, g); err != nil || !created {
				t.Fatalf("owner grant with its privileged set = %v, %v", created, err)
			}
		})
	}
}

func TestGrantRoleCheckedRacingMemberRemovalLeavesNoBinding(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			alice, bob := testUsers["alice"].id, testUsers["bob"].id
			orgID := seedOwnedOrg(t, db, "grant-race-"+driver, alice)
			if err := db.AddOrgMember(ctx, orgID, bob); err != nil {
				t.Fatal(err)
			}
			admin := findOrgRoleID(t, db, orgID, access.BuiltinOrgAdminRole)

			var wg sync.WaitGroup
			start := make(chan struct{})
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_, _ = db.GrantRoleChecked(ctx, orgGrant(orgID, admin, access.SubjectTypeAccount, bob, alice))
			}()
			go func() {
				defer wg.Done()
				<-start
				_ = db.RemoveOrgMemberAccess(ctx, orgID, bob, AccessActor{AccountID: alice}, "test")
			}()
			close(start)
			wg.Wait()

			member, err := db.IsOrgMember(ctx, orgID, bob)
			if err != nil {
				t.Fatal(err)
			}
			if !member && countSubjectBindings(t, db, orgID, access.SubjectTypeAccount, bob) != 0 {
				t.Fatal("expected no binding for an account removed from the org")
			}
		})
	}
}

// TestGrantRoleCheckedAfterUncommittedRemoval holds a member removal open
// until the grant is waiting on it, so the grant's checks run before the
// removal commits and its insert after.
func TestGrantRoleCheckedAfterUncommittedRemoval(t *testing.T) {
	db := newTestDB(t, "postgres")
	db.SetMaxOpenConns(4)
	ctx := context.Background()
	alice, bob := testUsers["alice"].id, testUsers["bob"].id
	orgID := seedOwnedOrg(t, db, "grant-removal-open", alice)
	if err := db.AddOrgMember(ctx, orgID, bob); err != nil {
		t.Fatal(err)
	}
	admin := findOrgRoleID(t, db, orgID, access.BuiltinOrgAdminRole)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.lockOrgOwners(ctx, tx, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.NewDelete().Model((*OrgMember)(nil)).Where("org_id = ? AND account_id = ?", orgID, bob).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.NewDelete().Model((*RoleBinding)(nil)).Where("org_id = ? AND subject_type = 'account' AND subject_id = ?", orgID, bob).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := db.GrantRoleChecked(ctx, orgGrant(orgID, admin, access.SubjectTypeAccount, bob, alice))
		done <- err
	}()
	waitForLockWait(t, db)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrGrantTargetNotFound) {
		t.Fatalf("grant error = %v, want ErrGrantTargetNotFound", err)
	}
	if got := countSubjectBindings(t, db, orgID, access.SubjectTypeAccount, bob); got != 0 {
		t.Fatalf("bindings = %d, want 0", got)
	}
}

// holdGrant runs a grant's checks and insert in a transaction it leaves open,
// so a removal started next has to wait for it.
func holdGrant(t *testing.T, db *DB, g RoleGrant) bun.Tx {
	t.Helper()
	ctx := context.Background()
	lock, err := db.writeLock()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkGrantTargets(ctx, tx, lock, g); err != nil {
		t.Fatal(err)
	}
	if _, err := checkGrantRole(ctx, tx, lock, g); err != nil {
		t.Fatal(err)
	}
	binding := RoleBinding{OrgID: g.OrgID, RoleID: g.RoleID, SubjectType: g.SubjectType, SubjectID: g.SubjectID, ResourceType: g.ResourceType, ResourceID: g.ResourceID, CreatedAt: time.Now()}
	if _, err := tx.NewInsert().Model(&binding).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	return tx
}

func TestRemovalsWaitForOpenGrant(t *testing.T) {
	cases := map[string]struct {
		subjectType string
		remove      func(db *DB, orgID, alice, bob, teamID int64) error
	}{
		"org member removal": {access.SubjectTypeAccount, func(db *DB, orgID, alice, bob, _ int64) error {
			return db.RemoveOrgMemberAccess(context.Background(), orgID, bob, AccessActor{AccountID: alice}, "test")
		}},
		"team delete": {access.SubjectTypeTeam, func(db *DB, orgID, alice, _, teamID int64) error {
			return db.DeleteTeam(context.Background(), teamID, orgID, AccessActor{AccountID: alice})
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			db := newTestDB(t, "postgres")
			db.SetMaxOpenConns(4)
			ctx := context.Background()
			alice, bob := testUsers["alice"].id, testUsers["bob"].id
			orgID := seedOwnedOrg(t, db, "grant-open", alice)
			if err := db.AddOrgMember(ctx, orgID, bob); err != nil {
				t.Fatal(err)
			}
			team, err := db.InsertTeam(ctx, orgID, "team", "Team")
			if err != nil {
				t.Fatal(err)
			}
			subjectID := bob
			if tc.subjectType == access.SubjectTypeTeam {
				subjectID = team.ID
			}
			admin := findOrgRoleID(t, db, orgID, access.BuiltinOrgAdminRole)

			tx := holdGrant(t, db, orgGrant(orgID, admin, tc.subjectType, subjectID, alice))
			done := make(chan error, 1)
			go func() { done <- tc.remove(db, orgID, alice, bob, team.ID) }()
			waitForLockWait(t, db)
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatalf("removal: %v", err)
			}
			if got := countSubjectBindings(t, db, orgID, tc.subjectType, subjectID); got != 0 {
				t.Fatalf("bindings = %d, want 0", got)
			}
		})
	}
}

func TestWorkspaceAndRoleDeletesWaitForOpenGrant(t *testing.T) {
	db := newTestDB(t, "postgres")
	db.SetMaxOpenConns(4)
	ctx := context.Background()
	e := newEnforcer(t, db)
	alice := testUsers["alice"].id
	orgID := seedOwnedOrg(t, db, "grant-open-ws", alice)
	ws, err := db.InsertWorkspace(ctx, &orgID, "org", orgID, "Workspace", "")
	if err != nil {
		t.Fatal(err)
	}
	wsRole, err := e.CreateRole(ctx, orgID, &ws.ID, "Workspace role", "", "workspace", nil)
	if err != nil {
		t.Fatal(err)
	}
	g := RoleGrant{
		OrgID: orgID, WorkspaceID: ws.ID, RoleID: wsRole,
		SubjectType: access.SubjectTypeWorkspaceMembers, SubjectID: ws.ID,
		ResourceType: "workspace", ResourceID: ws.ID, GrantedBy: alice,
	}

	tx := holdGrant(t, db, g)
	roleDone := make(chan error, 1)
	go func() { roleDone <- e.DeleteRole(ctx, wsRole, orgID) }()
	waitForLockWait(t, db)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var inUse access.RoleInUseError
	if err := <-roleDone; !errors.As(err, &inUse) {
		t.Fatalf("role delete error = %v, want RoleInUseError", err)
	}

	tx = holdGrant(t, db, RoleGrant{
		OrgID: orgID, WorkspaceID: ws.ID, RoleID: wsRole,
		SubjectType: access.SubjectTypeOrgMembers, SubjectID: orgID,
		ResourceType: "workspace", ResourceID: ws.ID, GrantedBy: alice,
	})
	wsDone := make(chan error, 1)
	go func() { wsDone <- db.DeleteWorkspace(ctx, ws.ID) }()
	waitForLockWait(t, db)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-wsDone; err != nil {
		t.Fatalf("workspace delete: %v", err)
	}
	if got := countTableRows(t, db, "role_bindings", "role_id = ?", wsRole); got != 0 {
		t.Fatalf("bindings = %d, want 0", got)
	}
}
