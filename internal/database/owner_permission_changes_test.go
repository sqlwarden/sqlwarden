package database

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"
)

var ownerLevel = []string{access.PermOrgDelete, access.PermOrgTransferOwnership}

// grant, revoke, createRole, updateRole and promoteBob are the changes that
// give owner-level permissions to someone or take them away.
func (f *takeFixture) grant(roleID int64, subjectType string, subjectID int64, actor AccessActor, privileged ...string) error {
	_, err := f.db.GrantRoleChecked(context.Background(), RoleGrant{
		OrgID: f.orgID, RoleID: roleID, SubjectType: subjectType, SubjectID: subjectID,
		ResourceType: "org", ResourceID: f.orgID, GrantedBy: actor.AccountID, Privileged: privileged,
	})
	return err
}

func (f *takeFixture) revoke(bindingID int64, actor AccessActor) error {
	return f.db.UnbindRoleKeepingOrgOwner(context.Background(), bindingID, f.orgID, actor)
}

func (f *takeFixture) createRole(name string, permissions []string, actor AccessActor) error {
	return f.db.ChangeRolePermissions(context.Background(), f.orgID, actor, nil, permissions, func(ctx context.Context, tx bun.Tx) error {
		if err := f.db.LockOrgReference(ctx, tx, f.orgID); err != nil {
			return err
		}
		_, err := f.enforcer.CreateRoleWithExecutor(ctx, tx, f.orgID, nil, name, "", "org", permissions)
		return err
	})
}

func (f *takeFixture) updateRole(roleID int64, name string, before, after []string, actor AccessActor) error {
	return f.db.ChangeRolePermissions(context.Background(), f.orgID, actor, before, after, func(ctx context.Context, tx bun.Tx) error {
		return f.enforcer.UpdateRoleWithExecutor(ctx, tx, roleID, f.orgID, name, "", before, after)
	})
}

func (f *takeFixture) promoteBob(actor AccessActor) error {
	_, err := f.db.ReplaceOrgMemberBuiltinRole(context.Background(), f.orgID, f.bob, f.ownerRole, []int64{f.ownerRole}, actor)
	return err
}

func (f *takeFixture) binding(t *testing.T, roleID int64, subjectType string, subjectID int64) int64 {
	t.Helper()
	var id int64
	if err := f.db.NewRaw("SELECT id FROM role_bindings WHERE org_id = ? AND role_id = ? AND subject_type = ? AND subject_id = ?", f.orgID, roleID, subjectType, subjectID).Scan(context.Background(), &id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *takeFixture) customRole(t *testing.T, name string, permissions ...string) int64 {
	t.Helper()
	id, err := f.enforcer.CreateRole(context.Background(), f.orgID, nil, name, "", "org", permissions)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// rules is everything a refused change must leave alone.
func (f *takeFixture) rules(t *testing.T) string {
	t.Helper()
	var bindings []string
	if err := f.db.NewRaw("SELECT role_id || ':' || subject_type || ':' || subject_id FROM role_bindings WHERE org_id = ? ORDER BY id", f.orgID).Scan(context.Background(), &bindings); err != nil {
		t.Fatal(err)
	}
	var roles []string
	if err := f.db.NewRaw("SELECT r.name || ':' || rp.permission FROM roles r JOIN role_permissions rp ON rp.role_id = r.id WHERE r.org_id = ? ORDER BY r.id, rp.permission", f.orgID).Scan(context.Background(), &roles); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(bindings, roles)
}

// ownerLevelChanges returns each change with the permissions it needs, after
// setup has run.
func ownerLevelChanges() map[string]struct {
	needs []string
	setup func(t *testing.T, f *takeFixture) func(actor AccessActor) error
} {
	read := []string{access.PermOrgRead}
	readDelete := []string{access.PermOrgRead, access.PermOrgDelete}
	return map[string]struct {
		needs []string
		setup func(t *testing.T, f *takeFixture) func(actor AccessActor) error
	}{
		"grant": {ownerLevel, func(_ *testing.T, f *takeFixture) func(AccessActor) error {
			return func(actor AccessActor) error {
				return f.grant(f.ownerRole, access.SubjectTypeAccount, f.bob, actor, ownerLevel...)
			}
		}},
		"revoke": {ownerLevel, func(t *testing.T, f *takeFixture) func(AccessActor) error {
			f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.bob)
			id := f.binding(t, f.ownerRole, access.SubjectTypeAccount, f.bob)
			return func(actor AccessActor) error { return f.revoke(id, actor) }
		}},
		"revoke an expired role assignment": {ownerLevel, func(t *testing.T, f *takeFixture) func(AccessActor) error {
			f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.bob)
			f.expire(t, access.SubjectTypeAccount, f.bob)
			id := f.binding(t, f.ownerRole, access.SubjectTypeAccount, f.bob)
			return func(actor AccessActor) error { return f.revoke(id, actor) }
		}},
		"create a role": {ownerLevel[:1], func(_ *testing.T, f *takeFixture) func(AccessActor) error {
			return func(actor AccessActor) error { return f.createRole("New", readDelete, actor) }
		}},
		"add to a role": {ownerLevel[:1], func(t *testing.T, f *takeFixture) func(AccessActor) error {
			id := f.customRole(t, "Changed", read...)
			return func(actor AccessActor) error { return f.updateRole(id, "Changed", read, readDelete, actor) }
		}},
		"remove from a role": {ownerLevel[:1], func(t *testing.T, f *takeFixture) func(AccessActor) error {
			id := f.customRole(t, "Changed", readDelete...)
			return func(actor AccessActor) error { return f.updateRole(id, "Changed", readDelete, read, actor) }
		}},
		"make a member an owner": {ownerLevel, func(_ *testing.T, f *takeFixture) func(AccessActor) error {
			return f.promoteBob
		}},
	}
}

func assertChangeRefused(t *testing.T, err error, want []string) {
	t.Helper()
	var refusal *PrivilegedChangeError
	if !errors.As(err, &refusal) {
		t.Fatalf("err = %v, want PrivilegedChangeError", err)
	}
	slices.Sort(refusal.Missing)
	if !slices.Equal(refusal.Missing, want) {
		t.Fatalf("missing = %v, want %v", refusal.Missing, want)
	}
}

func TestChangingOwnerLevelPermissionsRequiresThem(t *testing.T) {
	for _, driver := range testDrivers() {
		for name, tc := range ownerLevelChanges() {
			t.Run(driver+"/"+name, func(t *testing.T) {
				f := newTakeFixture(t, driver)
				change := tc.setup(t, f)
				before := f.rules(t)
				// The list the caller was authorized for is not enough.
				assertChangeRefused(t, change(ownerActor(f.carol)), tc.needs)
				if after := f.rules(t); after != before {
					t.Fatalf("a refused change wrote:\n%s\n%s", before, after)
				}
				if err := change(ownerActor(f.alice)); err != nil {
					t.Fatalf("by an owner: %v", err)
				}
				if after := f.rules(t); after == before {
					t.Fatal("the change wrote nothing")
				}
			})
		}
	}
}

// Every change below takes the permission that allows it from the caller, so
// the caller has to be checked before the write.
func TestGivingUpYourOwnOwnerLevelPermissions(t *testing.T) {
	cases := map[string]func(t *testing.T, f *takeFixture) error{
		"revoke your role assignment": func(t *testing.T, f *takeFixture) error {
			f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.bob)
			return f.revoke(f.binding(t, f.ownerRole, access.SubjectTypeAccount, f.bob), ownerActor(f.bob))
		},
		"revoke the role assignment of your team": func(t *testing.T, f *takeFixture) error {
			f.bind(t, f.ownerRole, access.SubjectTypeTeam, f.teamID)
			return f.revoke(f.binding(t, f.ownerRole, access.SubjectTypeTeam, f.teamID), ownerActor(f.bob))
		},
		"remove the permission from your role": func(t *testing.T, f *takeFixture) error {
			f.bind(t, f.transferRole, access.SubjectTypeAccount, f.bob)
			return f.updateRole(f.transferRole, "Transfer", ownerLevel[1:], nil, ownerActor(f.bob))
		},
		"replace your role that expires": func(t *testing.T, f *takeFixture) error {
			f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.bob)
			if _, err := f.db.NewUpdate().TableExpr("role_bindings").Set("expires_at = ?", time.Now().Add(time.Hour)).
				Where("id = ?", f.binding(t, f.ownerRole, access.SubjectTypeAccount, f.bob)).Exec(context.Background()); err != nil {
				return err
			}
			return f.promoteBob(ownerActor(f.bob))
		},
	}
	for _, driver := range testDrivers() {
		for name, change := range cases {
			t.Run(driver+"/"+name, func(t *testing.T) {
				if err := change(t, newTakeFixture(t, driver)); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestReplacingAnExpiringOwnerRoleIsAGrant(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			f := newTakeFixture(t, driver)
			f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.bob)
			if _, err := f.db.NewUpdate().TableExpr("role_bindings").Set("expires_at = ?", time.Now().Add(time.Hour)).
				Where("id = ?", f.binding(t, f.ownerRole, access.SubjectTypeAccount, f.bob)).Exec(context.Background()); err != nil {
				t.Fatal(err)
			}
			assertChangeRefused(t, f.promoteBob(ownerActor(f.carol)), ownerLevel)
		})
	}
}

// Each change below is open when the caller's own change starts, and takes the
// permission from the caller. A check made before the change has its lock would
// not see it.
func TestChangingOwnerLevelPermissionsSeesTheCallerLoseThem(t *testing.T) {
	ctx := context.Background()
	for name, tc := range ownerLevelChanges() {
		t.Run("role assignment revoked/"+name, func(t *testing.T) {
			f := newTakeFixture(t, "postgres")
			f.db.SetMaxOpenConns(4)
			f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.carol)
			change := tc.setup(t, f)
			tx := f.begin(t)
			if err := f.db.lockOrgOwners(ctx, tx, f.orgID); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.NewDelete().TableExpr("role_bindings").Where("role_id = ? AND subject_type = 'account' AND subject_id = ?", f.ownerRole, f.carol).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			assertChangeRefused(t, f.changeDuring(t, tx, func() error { return change(ownerActor(f.carol)) }), tc.needs)
		})
		t.Run("role changed/"+name, func(t *testing.T) {
			f := newTakeFixture(t, "postgres")
			f.db.SetMaxOpenConns(4)
			roleID := f.customRole(t, "Carol", ownerLevel...)
			f.bind(t, roleID, access.SubjectTypeAccount, f.carol)
			change := tc.setup(t, f)
			// Without the owner set lock, so that the change waits for the role.
			tx := f.begin(t)
			if err := f.enforcer.UpdateRoleWithExecutor(ctx, tx, roleID, f.orgID, "Carol", "", ownerLevel, nil); err != nil {
				t.Fatal(err)
			}
			assertChangeRefused(t, f.changeDuring(t, tx, func() error { return change(ownerActor(f.carol)) }), tc.needs)
		})
	}
}

func (f *takeFixture) begin(t *testing.T) bun.Tx {
	t.Helper()
	tx, err := f.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

// changeDuring starts change, commits tx when change waits for it, and returns
// the result of change.
func (f *takeFixture) changeDuring(t *testing.T, tx bun.Tx, change func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- change() }()
	waitForLockWait(t, f.db)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return <-done
}

// Ana, Sam and Carol own the organization. Ana and Sam revoke each other's role
// at the same moment: one of them is refused.
func TestOwnersRevokingEachOther(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			f := newTakeFixture(t, driver)
			if driver == "postgres" {
				f.db.SetMaxOpenConns(4)
			}
			f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.carol)
			f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.bob)
			alice, bob := f.binding(t, f.ownerRole, access.SubjectTypeAccount, f.alice), f.binding(t, f.ownerRole, access.SubjectTypeAccount, f.bob)
			start := make(chan struct{})
			done := make(chan error, 2)
			go func() { <-start; done <- f.revoke(bob, ownerActor(f.alice)) }()
			go func() { <-start; done <- f.revoke(alice, ownerActor(f.bob)) }()
			close(start)
			first, second := <-done, <-done
			if first == nil {
				first, second = second, first
			}
			assertChangeRefused(t, first, ownerLevel)
			if second != nil {
				t.Fatalf("both were refused: %v", second)
			}
			if got := countOrgOwners(t, f.db, f.orgID); got != 2 {
				t.Fatalf("owners = %d, want 2", got)
			}
		})
	}
}

func assertNoDeadlock(t *testing.T, name string, err error) {
	t.Helper()
	var pg pgdriver.Error
	if errors.As(err, &pg) && pg.Field('C') == "40P01" {
		t.Errorf("%s: %v", name, err)
	}
}

// Every change that takes the owner set lock runs against all others and
// against the changes that do not take it, on the same rows and role names.
func TestOwnerLevelChangesDoNotDeadlock(t *testing.T) {
	ctx := context.Background()
	f := newTakeFixture(t, "postgres")
	f.db.SetMaxOpenConns(16)
	read, readDelete := []string{access.PermOrgRead}, []string{access.PermOrgRead, access.PermOrgDelete}
	custom, admin := f.customRole(t, "Custom", read...), findOrgRoleID(t, f.db, f.orgID, access.BuiltinOrgAdminRole)
	f.bind(t, custom, access.SubjectTypeAccount, f.alice)
	alice := ownerActor(f.alice)
	revoke := func(where string, args ...any) error {
		var id int64
		if err := f.db.NewRaw("SELECT id FROM role_bindings WHERE org_id = ? AND "+where+" ORDER BY id DESC LIMIT 1", append([]any{f.orgID}, args...)...).Scan(ctx, &id); err != nil {
			return err
		}
		return f.revoke(id, alice)
	}
	changes := map[string]func(round int) error{
		"grant owner":     func(int) error { return f.grant(f.ownerRole, access.SubjectTypeAccount, f.bob, alice, ownerLevel...) },
		"grant admin":     func(int) error { return f.grant(admin, access.SubjectTypeAccount, f.bob, alice) },
		"grant to a team": func(int) error { return f.grant(f.ownerRole, access.SubjectTypeTeam, f.teamID, alice, ownerLevel...) },
		"revoke":          func(int) error { return revoke("subject_type = 'account' AND subject_id = ?", f.bob) },
		"create owner-level role": func(round int) error {
			return f.createRole(fmt.Sprint("New ", round), readDelete, alice)
		},
		"create ordinary role": func(round int) error {
			return f.createRole(fmt.Sprint("New ", round), []string{access.PermPolicyRead}, alice)
		},
		"rename to a new role": func(round int) error { return f.updateRole(custom, fmt.Sprint("New ", round), read, read, alice) },
		"add to a role":        func(int) error { return f.updateRole(custom, "Custom", read, readDelete, alice) },
		"remove from a role":   func(int) error { return f.updateRole(custom, "Custom", readDelete, read, alice) },
		"change member role":   func(int) error { return f.promoteBob(alice) },
		"remove team member":   func(int) error { return f.leaveTeam(alice) },
		"remove member":        func(int) error { return f.removeBob(alice) },
		"add member":           func(int) error { return f.db.AddOrgMember(ctx, f.orgID, f.bob) },
		"add team member":      func(int) error { return f.db.AddTeamMember(ctx, f.teamID, f.bob) },
		"workspace": func(round int) error {
			ws, err := f.db.InsertWorkspace(ctx, &f.orgID, "org", f.orgID, fmt.Sprint("Workspace ", round), "")
			if err != nil {
				return err
			}
			role, err := f.enforcer.CreateRole(ctx, f.orgID, &ws.ID, "Workspace role", "", "workspace", nil)
			if err != nil {
				return err
			}
			if _, err := f.db.GrantRoleChecked(ctx, RoleGrant{OrgID: f.orgID, WorkspaceID: ws.ID, RoleID: role, SubjectType: access.SubjectTypeWorkspaceMembers, SubjectID: ws.ID, ResourceType: "workspace", ResourceID: ws.ID, GrantedBy: f.alice}); err != nil {
				return err
			}
			revoked := make(chan error, 1)
			go func() { revoked <- revoke("role_id = ?", role) }()
			return errors.Join(f.db.DeleteWorkspace(ctx, ws.ID), <-revoked)
		},
	}
	for round := range 15 {
		var wg sync.WaitGroup
		start := make(chan struct{})
		for name, change := range changes {
			wg.Go(func() {
				<-start
				assertNoDeadlock(t, name, change(round))
			})
		}
		close(start)
		wg.Wait()
	}
}

// The update reads the caller's roles before it writes one of them, while an
// ordinary update of the same role is already waiting.
func TestOwnerLevelRoleUpdateWithOrdinaryUpdateWaiting(t *testing.T) {
	ctx := context.Background()
	f := newTakeFixture(t, "postgres")
	f.db.SetMaxOpenConns(4)
	before := []string{access.PermOrgDelete}
	roleID := f.customRole(t, "Deleter", before...)
	f.bind(t, roleID, access.SubjectTypeAccount, f.carol)
	waiting := make(chan error, 1)
	err := f.db.ChangeRolePermissions(ctx, f.orgID, ownerActor(f.carol), before, nil, func(ctx context.Context, tx bun.Tx) error {
		go func() { waiting <- f.updateRole(roleID, "Renamed", before, before, AccessActor{AccountID: f.carol}) }()
		waitForLockWait(t, f.db)
		return f.enforcer.UpdateRoleWithExecutor(ctx, tx, roleID, f.orgID, "Deleter", "", before, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-waiting; !errors.Is(err, access.ErrRoleChanged) {
		t.Fatalf("waiting update = %v, want ErrRoleChanged", err)
	}
}

func TestDeleteOrgWaitsForOwnerLevelChangeBeforeItDeletes(t *testing.T) {
	ctx := context.Background()
	f := newTakeFixture(t, "postgres")
	f.db.SetMaxOpenConns(4)
	f.bind(t, f.ownerRole, access.SubjectTypeAccount, f.bob)
	tx := f.begin(t)
	if err := f.db.lockOrgOwners(ctx, tx, f.orgID); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- f.db.DeleteOrg(ctx, f.orgID) }()
	waitForLockWait(t, f.db)
	if _, err := tx.NewDelete().TableExpr("role_bindings").Where("org_id = ? AND subject_type = 'account' AND subject_id = ?", f.orgID, f.bob).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
}

// Changes without owner-level permissions finish while others are open.
func TestOrdinaryRoleChangesDoNotTakeTheOwnerLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f := newTakeFixture(t, "postgres")
	f.db.SetMaxOpenConns(4)
	admin := findOrgRoleID(t, f.db, f.orgID, access.BuiltinOrgAdminRole)
	read := []string{access.PermOrgRead}
	custom := f.customRole(t, "Custom", read...)

	open := holdGrant(t, f.db, orgGrant(f.orgID, admin, access.SubjectTypeTeam, f.teamID, f.alice))
	if _, err := f.db.GrantRoleChecked(ctx, orgGrant(f.orgID, admin, access.SubjectTypeAccount, f.bob, f.carol)); err != nil {
		t.Fatalf("grant while another grant is open: %v", err)
	}
	if err := open.Commit(); err != nil {
		t.Fatal(err)
	}

	tx := f.begin(t)
	if err := f.db.lockOrgOwners(ctx, tx, f.orgID); err != nil {
		t.Fatal(err)
	}
	if err := f.db.ChangeRolePermissions(ctx, f.orgID, AccessActor{AccountID: f.carol}, read, nil, func(ctx context.Context, tx bun.Tx) error {
		return f.enforcer.UpdateRoleWithExecutor(ctx, tx, custom, f.orgID, "Custom", "", read, nil)
	}); err != nil {
		t.Fatalf("role update while the owner set is locked: %v", err)
	}
}
