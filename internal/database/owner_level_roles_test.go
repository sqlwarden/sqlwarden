package database

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
)

// f.transferRole is a custom role from before only the builtin owner role could
// hold org:transfer_ownership.
func (f *takeFixture) grantTransfer(subjectType string, subjectID int64) error {
	return f.grant(f.transferRole, subjectType, subjectID, ownerActor(f.alice), access.PermOrgTransferOwnership)
}

func TestOwnerLevelCustomRoleIsNotGrantedToAnyoneNew(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			f := newTakeFixture(t, driver)
			f.bind(t, f.transferRole, access.SubjectTypeAccount, f.bob)
			before := f.rules(t)
			for name, subject := range map[string]struct {
				kind string
				id   int64
			}{
				"account":     {access.SubjectTypeAccount, f.carol},
				"owner":       {access.SubjectTypeAccount, f.alice},
				"team":        {access.SubjectTypeTeam, f.teamID},
				"all members": {access.SubjectTypeOrgMembers, f.orgID},
			} {
				if err := f.grantTransfer(subject.kind, subject.id); !errors.Is(err, ErrOwnerLevelCustomRole) {
					t.Errorf("%s: err = %v, want ErrOwnerLevelCustomRole", name, err)
				}
			}
			if err := f.grantTransfer(access.SubjectTypeAccount, f.bob); err != nil {
				t.Errorf("the binding that exists: %v", err)
			}
			if after := f.rules(t); after != before {
				t.Fatalf("the grants wrote:\n%s\n%s", before, after)
			}
			f.expire(t, access.SubjectTypeAccount, f.bob)
			if err := f.grantTransfer(access.SubjectTypeAccount, f.bob); !errors.Is(err, ErrOwnerLevelCustomRole) {
				t.Errorf("an expired binding: err = %v, want ErrOwnerLevelCustomRole", err)
			}
		})
	}
}

// The binding is revoked while it is granted again. A check made before the
// grant has its lock would report that the subject still has the role.
func TestGrantingOwnerLevelCustomRoleAgainSeesRevoke(t *testing.T) {
	ctx := context.Background()
	f := newTakeFixture(t, "postgres")
	f.db.SetMaxOpenConns(4)
	f.bind(t, f.transferRole, access.SubjectTypeAccount, f.bob)
	tx := f.begin(t)
	if err := f.db.lockOrgOwners(ctx, tx, f.orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.NewDelete().TableExpr("role_bindings").Where("role_id = ?", f.transferRole).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	err := f.changeDuring(t, tx, func() error { return f.grantTransfer(access.SubjectTypeAccount, f.bob) })
	if !errors.Is(err, ErrOwnerLevelCustomRole) {
		t.Fatalf("err = %v, want ErrOwnerLevelCustomRole", err)
	}
}

func TestAddTeamMemberRefusesTeamWithOwnerLevelCustomRole(t *testing.T) {
	ctx := context.Background()
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			f := newTakeFixture(t, driver)
			f.bind(t, f.transferRole, access.SubjectTypeTeam, f.teamID)
			if err := f.db.AddTeamMember(ctx, f.teamID, f.carol); !errors.Is(err, ErrOwnerLevelCustomRole) {
				t.Fatalf("err = %v, want ErrOwnerLevelCustomRole", err)
			}
			if got := countTableRows(t, f.db, "team_members", "team_id = ?", f.teamID); got != 1 {
				t.Fatalf("team members = %d, want 1", got)
			}
			if err := f.db.AddTeamMember(ctx, f.teamID, f.bob); !IsUniqueViolation(err) {
				t.Fatalf("a member of the team: err = %v, want a unique violation", err)
			}

			f.expire(t, access.SubjectTypeTeam, f.teamID)
			f.bind(t, f.ownerRole, access.SubjectTypeTeam, f.teamID)
			f.bind(t, f.customRole(t, "Reader", access.PermOrgRead), access.SubjectTypeTeam, f.teamID)
			if err := f.db.AddTeamMember(ctx, f.teamID, f.carol); err != nil {
				t.Fatalf("a team with the builtin owner role: %v", err)
			}
		})
	}
}

func TestRolesReportWhetherTheyCanBeAssigned(t *testing.T) {
	ctx := context.Background()
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			f := newTakeFixture(t, driver)
			both := f.customRole(t, "Both", access.PermOrgDelete, access.PermOrgTransferOwnership)
			f.customRole(t, "Reader", access.PermOrgRead)
			roles, err := f.db.ListOrgRoles(ctx, f.orgID)
			if err != nil {
				t.Fatal(err)
			}
			var blocked []int64
			for _, role := range roles {
				one, _, err := f.db.GetRole(ctx, role.ID, f.orgID)
				if err != nil {
					t.Fatal(err)
				}
				if one.IsAssignable != role.IsAssignable {
					t.Errorf("%s: GetRole and ListOrgRoles disagree", role.Name)
				}
				if !role.IsAssignable {
					blocked = append(blocked, role.ID)
				}
			}
			slices.Sort(blocked)
			if want := []int64{f.transferRole, both}; !slices.Equal(blocked, want) {
				t.Fatalf("roles that cannot be assigned = %v, want %v", blocked, want)
			}

			listed, err := f.db.ListOwnerLevelCustomRoles(ctx)
			if err != nil {
				t.Fatal(err)
			}
			want := []OwnerLevelCustomRole{{f.transferRole, "Transfer", "take-" + driver}, {both, "Both", "take-" + driver}}
			if !slices.Equal(listed, want) {
				t.Fatalf("listed = %v, want %v", listed, want)
			}
		})
	}
}

// A grant of a custom role that has an expiry in the future is left as it is.
func TestGrantingOwnerLevelCustomRoleAgainKeepsItsExpiry(t *testing.T) {
	ctx := context.Background()
	f := newTakeFixture(t, "sqlite")
	f.bind(t, f.transferRole, access.SubjectTypeAccount, f.bob)
	id := f.binding(t, f.transferRole, access.SubjectTypeAccount, f.bob)
	if _, err := f.db.NewUpdate().TableExpr("role_bindings").Set("expires_at = ?", time.Now().Add(time.Hour)).Where("id = ?", id).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.grantTransfer(access.SubjectTypeAccount, f.bob); err != nil {
		t.Fatal(err)
	}
	binding, _, err := f.db.GetRoleBinding(ctx, id, f.orgID)
	if err != nil || binding.ExpiresAt == nil {
		t.Fatalf("binding = %+v, %v; want its expiry kept", binding, err)
	}
}
