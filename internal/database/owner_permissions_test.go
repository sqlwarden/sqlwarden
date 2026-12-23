package database

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
)

// ownerActor is an account that was authorized for every owner-level
// permission. Whether it holds them is still up to its role bindings.
func ownerActor(accountID int64) AccessActor {
	return AccessActor{AccountID: accountID, Privileged: []string{access.PermOrgDelete, access.PermOrgTransferOwnership}}
}

// takeFixture is an organization owned by alice, where bob is an ordinary
// member of a team and carol is an administrator.
type takeFixture struct {
	db                      *DB
	enforcer                *access.Enforcer
	orgID, teamID           int64
	alice, bob, carol       int64
	ownerRole, transferRole int64
}

func newTakeFixture(t *testing.T, driver string) *takeFixture {
	t.Helper()
	ctx := context.Background()
	db := newTestDB(t, driver)
	carol, err := db.InsertAccount(ctx, "take-carol@example.com", "Carol", nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &takeFixture{db: db, enforcer: newEnforcer(t, db), alice: testUsers["alice"].id, bob: testUsers["bob"].id, carol: carol.ID}
	f.orgID = seedOwnedOrg(t, db, "take-"+driver, f.alice)
	for _, id := range []int64{f.bob, f.carol} {
		if err := db.AddOrgMember(ctx, f.orgID, id); err != nil {
			t.Fatal(err)
		}
	}
	team, err := db.InsertTeam(ctx, f.orgID, "leads", "Leads")
	if err != nil {
		t.Fatal(err)
	}
	f.teamID = team.ID
	if err := db.AddTeamMember(ctx, f.teamID, f.bob); err != nil {
		t.Fatal(err)
	}
	f.ownerRole = findOrgRoleID(t, db, f.orgID, access.BuiltinOrgOwnerRole)
	if f.transferRole, err = f.enforcer.CreateRole(ctx, f.orgID, nil, "Transfer", "", "org", []string{access.PermOrgTransferOwnership}); err != nil {
		t.Fatal(err)
	}
	f.bind(t, findOrgRoleID(t, db, f.orgID, access.BuiltinOrgAdminRole), access.SubjectTypeAccount, f.carol)
	return f
}

func (f *takeFixture) bind(t *testing.T, roleID int64, subjectType string, subjectID int64) {
	t.Helper()
	if err := f.enforcer.BindRole(context.Background(), f.orgID, roleID, subjectType, subjectID, "org", f.orgID, f.alice); err != nil {
		t.Fatal(err)
	}
}

func (f *takeFixture) expire(t *testing.T, subjectType string, subjectID int64) {
	t.Helper()
	if _, err := f.db.NewUpdate().TableExpr("role_bindings").Set("expires_at = ?", time.Now().Add(-time.Minute)).
		Where("org_id = ? AND subject_type = ? AND subject_id = ?", f.orgID, subjectType, subjectID).
		Exec(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// removeBob, leaveTeam and deleteTeam are the ways to take what bob holds.
func (f *takeFixture) removeBob(actor AccessActor) error {
	return f.db.RemoveOrgMemberAccess(context.Background(), f.orgID, f.bob, actor, "test")
}

func (f *takeFixture) leaveTeam(actor AccessActor) error {
	_, err := f.db.RemoveTeamMember(context.Background(), f.orgID, f.teamID, f.bob, actor)
	return err
}

func (f *takeFixture) deleteTeam(actor AccessActor) error {
	return f.db.DeleteTeam(context.Background(), f.teamID, f.orgID, actor)
}

func (f *takeFixture) assertRefused(t *testing.T, err error, want ...string) {
	t.Helper()
	var refusal *PrivilegedRemovalError
	if !errors.As(err, &refusal) {
		t.Fatalf("err = %v, want PrivilegedRemovalError", err)
	}
	slices.Sort(refusal.Missing)
	if !slices.Equal(refusal.Missing, want) {
		t.Fatalf("missing = %v, want %v", refusal.Missing, want)
	}
	if countTableRows(t, f.db, "org_members", "org_id = ? AND account_id = ?", f.orgID, f.bob) != 1 ||
		countTableRows(t, f.db, "team_members", "team_id = ? AND account_id = ?", f.teamID, f.bob) != 1 {
		t.Fatal("a refused removal changed memberships")
	}
}

func TestTakingOwnerLevelPermissionsRequiresThem(t *testing.T) {
	both := []string{access.PermOrgDelete, access.PermOrgTransferOwnership}
	direct := func(t *testing.T, f *takeFixture) { f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.bob) }
	viaTeam := func(t *testing.T, f *takeFixture) { f.bind(t, f.ownerRole, access.SubjectTypeTeam, f.teamID) }
	cases := map[string]struct {
		grant  func(t *testing.T, f *takeFixture)
		take   func(f *takeFixture, actor AccessActor) error
		denied []string
	}{
		"member without a role":        {func(*testing.T, *takeFixture) {}, (*takeFixture).removeBob, nil},
		"owner":                        {direct, (*takeFixture).removeBob, both},
		"owner through a team":         {viaTeam, (*takeFixture).removeBob, both},
		"team member":                  {viaTeam, (*takeFixture).leaveTeam, both},
		"team":                         {viaTeam, (*takeFixture).deleteTeam, both},
		"owner leaves another team":    {direct, (*takeFixture).leaveTeam, nil},
		"team of an owner":             {direct, (*takeFixture).deleteTeam, nil},
		"custom role":                  {func(t *testing.T, f *takeFixture) { f.bind(t, f.transferRole, access.SubjectTypeAccount, f.bob) }, (*takeFixture).removeBob, both[1:]},
		"expired owner":                {func(t *testing.T, f *takeFixture) { direct(t, f); f.expire(t, access.SubjectTypeAccount, f.bob) }, (*takeFixture).removeBob, nil},
		"expired owner through a team": {func(t *testing.T, f *takeFixture) { viaTeam(t, f); f.expire(t, access.SubjectTypeTeam, f.teamID) }, (*takeFixture).removeBob, nil},
		"expired team":                 {func(t *testing.T, f *takeFixture) { viaTeam(t, f); f.expire(t, access.SubjectTypeTeam, f.teamID) }, (*takeFixture).deleteTeam, nil},
	}
	for _, driver := range testDrivers() {
		for name, tc := range cases {
			t.Run(driver+"/"+name, func(t *testing.T) {
				f := newTakeFixture(t, driver)
				tc.grant(t, f)
				if tc.denied != nil {
					// The list the caller was authorized for is not enough, and
					// neither are role bindings alone.
					f.assertRefused(t, tc.take(f, ownerActor(f.carol)), tc.denied...)
					f.assertRefused(t, tc.take(f, AccessActor{AccountID: f.alice}), tc.denied...)
					if err := tc.take(f, ownerActor(f.alice)); err != nil {
						t.Fatalf("by an owner: %v", err)
					}
				} else if err := tc.take(f, AccessActor{AccountID: f.carol}); err != nil {
					t.Fatalf("by an administrator: %v", err)
				}
			})
		}
	}
}

func TestTakingOwnerLevelPermissionsFromYourself(t *testing.T) {
	takes := map[string]func(*takeFixture, AccessActor) error{
		"leave the organization": (*takeFixture).removeBob,
		"leave the team":         (*takeFixture).leaveTeam,
	}
	for _, driver := range testDrivers() {
		for name, take := range takes {
			t.Run(driver+"/"+name, func(t *testing.T) {
				f := newTakeFixture(t, driver)
				f.bind(t, f.ownerRole, access.SubjectTypeTeam, f.teamID)
				if err := take(f, AccessActor{AccountID: f.bob}); err != nil {
					t.Fatal(err)
				}
			})
		}
		t.Run(driver+"/delete the team that makes you an owner", func(t *testing.T) {
			f := newTakeFixture(t, driver)
			f.bind(t, f.ownerRole, access.SubjectTypeTeam, f.teamID)
			if err := f.deleteTeam(ownerActor(f.bob)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestReplaceOrgMemberBuiltinRoleKeepsOwnerLevelPermissions(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			f := newTakeFixture(t, driver)
			f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.bob)
			f.bind(t, f.transferRole, access.SubjectTypeAccount, f.carol)
			member := findOrgRoleID(t, f.db, f.orgID, access.BuiltinOrgMemberRole)
			replace := func(roleID int64, actor AccessActor) error {
				_, err := f.db.ReplaceOrgMemberBuiltinRole(context.Background(), f.orgID, f.bob, roleID, []int64{f.ownerRole, member}, actor)
				return err
			}
			f.assertRefused(t, replace(member, ownerActor(f.carol)), access.PermOrgDelete)
			if got := countOrgOwners(t, f.db, f.orgID); got != 2 {
				t.Fatalf("owners = %d, want 2", got)
			}
			if err := replace(f.ownerRole, ownerActor(f.carol)); err != nil {
				t.Fatalf("an owner who stays one: %v", err)
			}
			if err := replace(member, ownerActor(f.alice)); err != nil {
				t.Fatalf("by an owner: %v", err)
			}
		})
	}
}

// Each change below is open when the removal starts, so a check made before
// the removal has its lock would not see it.
func TestTakingOwnerLevelPermissionsSeesRoleChangeInProgress(t *testing.T) {
	ctx := context.Background()
	both := []string{access.PermOrgDelete, access.PermOrgTransferOwnership}
	takes := map[string]func(*takeFixture, AccessActor) error{
		"member": (*takeFixture).removeBob, "team member": (*takeFixture).leaveTeam, "team": (*takeFixture).deleteTeam,
	}
	for name, take := range takes {
		t.Run("grant/"+name, func(t *testing.T) {
			f := newTakeFixture(t, "postgres")
			f.db.SetMaxOpenConns(4)
			tx := holdGrant(t, f.db, RoleGrant{
				OrgID: f.orgID, RoleID: f.ownerRole, SubjectType: access.SubjectTypeTeam, SubjectID: f.teamID,
				ResourceType: "org", ResourceID: f.orgID, GrantedBy: f.alice, Privileged: both,
			})
			done := make(chan error, 1)
			go func() { done <- take(f, AccessActor{AccountID: f.carol}) }()
			waitForLockWait(t, f.db)
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			f.assertRefused(t, <-done, both...)
		})
		t.Run("actor demoted/"+name, func(t *testing.T) {
			f := newTakeFixture(t, "postgres")
			f.db.SetMaxOpenConns(4)
			f.bind(t, f.ownerRole, access.SubjectTypeTeam, f.teamID)
			f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.carol)
			tx, err := f.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.db.lockOrgOwners(ctx, tx, f.orgID); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.NewDelete().TableExpr("role_bindings").Where("role_id = ? AND subject_type = 'account' AND subject_id = ?", f.ownerRole, f.carol).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- take(f, ownerActor(f.carol)) }()
			waitForLockWait(t, f.db)
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			f.assertRefused(t, <-done, both...)
		})
		t.Run("role update/"+name, func(t *testing.T) {
			f := newTakeFixture(t, "postgres")
			f.db.SetMaxOpenConns(4)
			roleID, err := f.enforcer.CreateRole(ctx, f.orgID, nil, "Plain", "", "org", []string{access.PermOrgRead})
			if err != nil {
				t.Fatal(err)
			}
			f.bind(t, roleID, access.SubjectTypeTeam, f.teamID)
			tx, err := f.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.NewUpdate().TableExpr("roles").Set("updated_at = ?", time.Now()).Where("id = ?", roleID).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.NewRaw("INSERT INTO role_permissions (role_id, permission) VALUES (?, ?)", roleID, access.PermOrgDelete).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- take(f, AccessActor{AccountID: f.carol}) }()
			waitForLockWait(t, f.db)
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			f.assertRefused(t, <-done, access.PermOrgDelete)
		})
	}
}

// Whichever of the two commits first, a removal by an administrator never
// succeeds after bob became an owner. SQLite can refuse one of them as busy.
func TestConcurrentOwnerGrantAndRemoval(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			f := newTakeFixture(t, driver)
			if driver == "postgres" {
				f.db.SetMaxOpenConns(4)
			}
			start := make(chan struct{})
			granted, removed := make(chan bool, 1), make(chan error, 1)
			go func() {
				<-start
				created, err := f.db.GrantRoleChecked(context.Background(), RoleGrant{
					OrgID: f.orgID, RoleID: f.ownerRole, SubjectType: access.SubjectTypeAccount, SubjectID: f.bob,
					ResourceType: "org", ResourceID: f.orgID, GrantedBy: f.alice,
					Privileged: []string{access.PermOrgDelete, access.PermOrgTransferOwnership},
				})
				granted <- created && err == nil
			}()
			go func() {
				<-start
				removed <- f.removeBob(AccessActor{AccountID: f.carol})
			}()
			close(start)
			if wasGranted, err := <-granted, <-removed; wasGranted && err == nil {
				t.Fatal("an administrator removed an account that had become an owner")
			}
		})
	}
}
