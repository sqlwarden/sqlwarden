package database

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
)

func seedOwnedOrg(t *testing.T, db *DB, slug string, owners ...int64) int64 {
	t.Helper()
	ctx := context.Background()
	org, err := db.InsertOrg(ctx, slug, slug)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnforcer(t, db)
	for _, id := range owners {
		if err := db.AddOrgMember(ctx, org.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.SeedOrg(ctx, org.ID, owners[0]); err != nil {
		t.Fatal(err)
	}
	ownerRole := findOrgRoleID(t, db, org.ID, access.BuiltinOrgOwnerRole)
	for _, id := range owners[1:] {
		if err := e.BindRole(ctx, org.ID, ownerRole, "account", id, "org", org.ID, owners[0]); err != nil {
			t.Fatal(err)
		}
	}
	return org.ID
}

func countOrgOwners(t *testing.T, db *DB, orgID int64) int {
	t.Helper()
	ownerRole := findOrgRoleID(t, db, orgID, access.BuiltinOrgOwnerRole)
	return countTableRows(t, db, "role_bindings", "org_id = ? AND role_id = ? AND subject_type = ? AND resource_type = ?", orgID, ownerRole, "account", "org")
}

func TestRequireOrgOwner(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			alice := testUsers["alice"].id
			orgID := seedOwnedOrg(t, db, "require-owner-"+driver, alice)

			if err := db.requireOrgOwner(ctx, db, orgID); err != nil {
				t.Fatalf("expected owned org to pass, got %v", err)
			}

			if _, err := db.NewUpdate().TableExpr("role_bindings").
				Set("expires_at = ?", time.Now().Add(-time.Minute)).
				Where("org_id = ? AND subject_type = 'account' AND subject_id = ?", orgID, alice).
				Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := db.requireOrgOwner(ctx, db, orgID); !errors.Is(err, ErrLastOrgOwner) {
				t.Fatalf("expected an expired owner binding not to count, got %v", err)
			}

			bare, err := db.InsertOrg(ctx, "require-owner-bare-"+driver, "Bare")
			if err != nil {
				t.Fatal(err)
			}
			if err := db.requireOrgOwner(ctx, db, bare.ID); err != nil {
				t.Fatalf("expected an org without an owner role to be skipped, got %v", err)
			}
		})
	}
}

func TestRemoveOrgMemberAccessKeepsLastOwner(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			alice := testUsers["alice"].id
			orgID := seedOwnedOrg(t, db, "last-owner-"+driver, alice)

			err := db.RemoveOrgMemberAccess(ctx, orgID, alice, AccessActor{AccountID: alice}, "test")
			if !errors.Is(err, ErrLastOrgOwner) {
				t.Fatalf("expected ErrLastOrgOwner, got %v", err)
			}
			member, err := db.IsOrgMember(ctx, orgID, alice)
			if err != nil {
				t.Fatal(err)
			}
			if !member || countOrgOwners(t, db, orgID) != 1 {
				t.Fatal("expected the refused removal to roll back")
			}
		})
	}
}

func TestConcurrentOwnerRemovalsKeepOneOwner(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			alice, bob := testUsers["alice"].id, testUsers["bob"].id
			orgID := seedOwnedOrg(t, db, "concurrent-owners-"+driver, alice, bob)

			errs := make([]error, 2)
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i, id := range []int64{alice, bob} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					errs[i] = db.RemoveOrgMemberAccess(ctx, orgID, id, AccessActor{AccountID: id}, "test")
				}()
			}
			close(start)
			wg.Wait()

			if errs[0] == nil && errs[1] == nil {
				t.Fatal("expected one concurrent owner removal to be refused")
			}
			if driver == "postgres" && !errors.Is(errs[0], ErrLastOrgOwner) && !errors.Is(errs[1], ErrLastOrgOwner) {
				t.Fatalf("expected ErrLastOrgOwner, got %v and %v", errs[0], errs[1])
			}
			if got := countOrgOwners(t, db, orgID); got != 1 {
				t.Fatalf("expected one owner to remain, got %d", got)
			}
		})
	}
}

func TestConcurrentInstanceAdminRemovalsKeepOneAdmin(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			alice, bob := testUsers["alice"].id, testUsers["bob"].id
			for _, id := range []int64{alice, bob} {
				if err := db.InsertInstanceAdmin(ctx, id); err != nil {
					t.Fatal(err)
				}
			}

			errs := make([]error, 2)
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i, id := range []int64{alice, bob} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					_, errs[i] = db.RemoveInstanceAdmin(ctx, id)
				}()
			}
			close(start)
			wg.Wait()

			if errs[0] == nil && errs[1] == nil {
				t.Fatal("expected one concurrent instance administrator removal to be refused")
			}
			if driver == "postgres" && !errors.Is(errs[0], ErrLastInstanceAdmin) && !errors.Is(errs[1], ErrLastInstanceAdmin) {
				t.Fatalf("expected ErrLastInstanceAdmin, got %v and %v", errs[0], errs[1])
			}
			if got := countTableRows(t, db, "instance_admins", "1 = 1"); got != 1 {
				t.Fatalf("expected one instance administrator to remain, got %d", got)
			}
		})
	}
}

func TestAddOrgWorkspaceMemberRequiresOrgMember(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			alice, bob := testUsers["alice"].id, testUsers["bob"].id
			orgID := seedOwnedOrg(t, db, "ws-member-"+driver, alice)
			ws, err := db.InsertWorkspace(ctx, &orgID, "org", orgID, "Workspace", "")
			if err != nil {
				t.Fatal(err)
			}

			if _, err := db.AddOrgWorkspaceMember(ctx, orgID, ws.ID, bob, &alice); !errors.Is(err, ErrNotOrgMember) {
				t.Fatalf("expected ErrNotOrgMember, got %v", err)
			}
			if got := countTableRows(t, db, "workspace_members", "workspace_id = ? AND account_id = ?", ws.ID, bob); got != 0 {
				t.Fatalf("expected no workspace membership, got %d", got)
			}

			if err := db.AddOrgMember(ctx, orgID, bob); err != nil {
				t.Fatal(err)
			}
			if _, err := db.AddOrgWorkspaceMember(ctx, orgID, ws.ID, bob, &alice); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAddOrgWorkspaceMemberRacingOrgRemovalLeavesNoOrphan(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			alice, bob := testUsers["alice"].id, testUsers["bob"].id
			orgID := seedOwnedOrg(t, db, "ws-member-race-"+driver, alice)
			ws, err := db.InsertWorkspace(ctx, &orgID, "org", orgID, "Workspace", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := db.AddOrgMember(ctx, orgID, bob); err != nil {
				t.Fatal(err)
			}

			var wg sync.WaitGroup
			start := make(chan struct{})
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_, _ = db.AddOrgWorkspaceMember(ctx, orgID, ws.ID, bob, &alice)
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
			wsRows := countTableRows(t, db, "workspace_members", "workspace_id = ? AND account_id = ?", ws.ID, bob)
			if !member && wsRows != 0 {
				t.Fatal("expected no workspace membership for an account removed from the org")
			}
		})
	}
}

func TestReplaceOrgMemberBuiltinRole(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newTestDB(t, driver)
			ctx := context.Background()
			alice, bob := testUsers["alice"].id, testUsers["bob"].id
			orgID := seedOwnedOrg(t, db, "replace-role-"+driver, alice, bob)
			owner := findOrgRoleID(t, db, orgID, access.BuiltinOrgOwnerRole)
			admin := findOrgRoleID(t, db, orgID, access.BuiltinOrgAdminRole)
			holds := func(accountID, roleID int64) bool {
				t.Helper()
				held, err := db.AccountHasRoleBinding(ctx, orgID, roleID, accountID, "org", orgID)
				if err != nil {
					t.Fatal(err)
				}
				return held
			}

			if member, err := db.ReplaceOrgMemberBuiltinRole(ctx, orgID, bob, admin, []int64{owner}, ownerActor(alice)); err != nil {
				t.Fatalf("demote one of two owners: %v", err)
			} else if read, _, err := db.GetOrgMember(ctx, orgID, bob); err != nil || member != read || member.Role != access.BuiltinOrgAdminRole {
				t.Fatalf("returned member = %+v, read = %+v, %v", member, read, err)
			}
			if holds(bob, owner) || !holds(bob, admin) || !holds(alice, owner) {
				t.Fatal("the replacement did not move only bob from owner to admin")
			}

			if _, err := db.ReplaceOrgMemberBuiltinRole(ctx, orgID, alice, admin, []int64{owner}, ownerActor(alice)); !errors.Is(err, ErrLastOrgOwner) {
				t.Fatalf("demote the last owner: err = %v, want ErrLastOrgOwner", err)
			}
			if !holds(alice, owner) || holds(alice, admin) {
				t.Fatal("a refused replacement changed the last owner's bindings")
			}

			account, err := db.InsertAccount(ctx, "replace-role-outsider@example.com", "Outsider", nil)
			if err != nil {
				t.Fatal(err)
			}
			outsider := account.ID
			if _, err := db.ReplaceOrgMemberBuiltinRole(ctx, orgID, outsider, admin, nil, ownerActor(alice)); !errors.Is(err, ErrNotOrgMember) {
				t.Fatalf("replace the role of a non-member: err = %v, want ErrNotOrgMember", err)
			}
			if holds(outsider, admin) {
				t.Fatal("a non-member kept a role binding")
			}
		})
	}
}
