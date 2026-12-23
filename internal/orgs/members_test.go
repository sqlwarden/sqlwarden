package orgs_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/access/accesstest"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/orgs"
)

func TestRemoveMemberProtectsLastOwner(t *testing.T) {
	h := newHarness(t)
	_, err := h.svc.RemoveMember(context.Background(), account(ownerID), orgs.RemoveMemberInput{OrgID: testOrg, AccountID: ownerID})
	if !errors.Is(err, orgs.ErrLastOwner) {
		t.Fatalf("RemoveMember(last owner) = %v, want ErrLastOwner", err)
	}
	if len(h.store.removed) != 0 || len(h.revoker.calls) != 0 || len(h.events) != 0 {
		t.Fatal("blocked removal had side effects")
	}

	h.store.owners[coOwnerID] = true
	h.store.members[coOwnerID] = true
	if _, err := h.svc.RemoveMember(context.Background(), account(ownerID), orgs.RemoveMemberInput{OrgID: testOrg, AccountID: ownerID}); err != nil {
		t.Fatalf("RemoveMember(owner with co-owner) = %v", err)
	}
}

func TestRemoveMemberRevokesDatabaseSessionsAndAudits(t *testing.T) {
	h := newHarness(t)
	status, err := h.svc.RemoveMember(context.Background(), account(writerID), orgs.RemoveMemberInput{OrgID: testOrg, AccountID: readerID})
	if err != nil {
		t.Fatal(err)
	}
	if status.Pending || status.Revoked != 1 {
		t.Fatalf("status = %+v", status)
	}
	if !slices.Equal(h.store.removed, []int64{readerID}) || h.store.removedRevokedBy == nil || *h.store.removedRevokedBy != writerID {
		t.Fatalf("removed=%v revokedBy=%v", h.store.removed, h.store.removedRevokedBy)
	}
	if len(h.revoker.calls) != 1 || h.revoker.calls[0] != [2]string{"1", "8"} {
		t.Fatalf("revoke calls = %v", h.revoker.calls)
	}
	if len(h.cache.principals) != 1 || h.cache.principals[0] != [2]int64{testOrg, readerID} {
		t.Fatalf("principal invalidations = %v", h.cache.principals)
	}
	if got := h.actions(); len(got) != 1 || got[0] != orgs.ActionMemberRemoved || h.events[0].ResourceID != "8" {
		t.Fatalf("audit = %+v", h.events)
	}
}

func TestRemoveMemberReportsPendingRevocation(t *testing.T) {
	h := newHarness(t)
	h.revoker.pending = true
	status, err := h.svc.RemoveMember(context.Background(), account(writerID), orgs.RemoveMemberInput{OrgID: testOrg, AccountID: readerID})
	if err != nil {
		t.Fatalf("RemoveMember with queued revocation = %v", err)
	}
	if !status.Pending {
		t.Fatalf("status = %+v, want pending", status)
	}
	if len(h.store.removed) != 1 {
		t.Fatal("membership was not removed")
	}
}

func TestRemoveMemberSucceedsWhenRevocationFails(t *testing.T) {
	h := newHarness(t)
	h.revoker.err = errors.New("runtime unavailable")
	status, err := h.svc.RemoveMember(context.Background(), account(writerID), orgs.RemoveMemberInput{OrgID: testOrg, AccountID: readerID})
	if err != nil {
		t.Fatalf("RemoveMember with failing revoker = %v", err)
	}
	if !status.Pending {
		t.Fatalf("status = %+v, want pending after a failed revocation", status)
	}
	if len(h.store.removed) != 1 {
		t.Fatal("membership was not removed")
	}
}

func TestUpdateMemberRoleProtectsLastOwner(t *testing.T) {
	ctx := context.Background()
	for _, role := range []string{access.BuiltinOrgAdminRole, access.BuiltinOrgMemberRole} {
		h := newHarness(t)
		_, err := h.svc.UpdateMemberRole(ctx, account(ownerID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: ownerID, Role: role})
		if !errors.Is(err, orgs.ErrLastOwner) {
			t.Fatalf("demote last owner to %s = %v, want ErrLastOwner", role, err)
		}
		if len(h.store.replaced) != 0 {
			t.Fatal("blocked demotion replaced a role")
		}
	}

	h := newHarness(t)
	if _, err := h.svc.UpdateMemberRole(ctx, account(ownerID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: ownerID, Role: access.BuiltinOrgOwnerRole}); err != nil {
		t.Fatalf("keeping the last owner an owner = %v", err)
	}
}

func TestUpdateMemberRoleRequiresPrivilegedPermissionsToGrantOwner(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	accesstest.AssertForbidden(t, accesstest.Err(h.svc.UpdateMemberRole(ctx, account(transferID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: readerID, Role: access.BuiltinOrgOwnerRole})), "grant owner without org:delete")
	if len(h.store.replaced) != 0 {
		t.Fatal("denied grant replaced a role")
	}

	if _, err := h.svc.UpdateMemberRole(ctx, account(ownerID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: readerID, Role: access.BuiltinOrgOwnerRole}); err != nil {
		t.Fatalf("owner grants owner = %v", err)
	}
	if _, err := h.svc.UpdateMemberRole(ctx, account(transferID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: writerID, Role: access.BuiltinOrgAdminRole}); err != nil {
		t.Fatalf("grant admin with org:transfer_ownership = %v", err)
	}
}

func TestUpdateMemberRoleRevokesDatabaseSessionsOnlyOnDemotion(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	update, err := h.svc.UpdateMemberRole(ctx, account(ownerID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: readerID, Role: access.BuiltinOrgOwnerRole})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.revoker.calls) != 0 || update.Revocation.Revoked != 0 {
		t.Fatalf("promotion revoked database sessions: calls=%v status=%+v", h.revoker.calls, update.Revocation)
	}

	h.revoker.pending = true
	update, err = h.svc.UpdateMemberRole(ctx, account(ownerID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: readerID, Role: access.BuiltinOrgAdminRole})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.revoker.calls) != 1 || h.revoker.calls[0] != [2]string{"1", "8"} || !update.Revocation.Pending {
		t.Fatalf("demotion revoke calls = %v status=%+v", h.revoker.calls, update.Revocation)
	}
}

func TestUpdateMemberRoleReplacesEveryBuiltinRole(t *testing.T) {
	h := newHarness(t)
	if _, err := h.svc.UpdateMemberRole(context.Background(), account(ownerID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: readerID, Role: access.BuiltinOrgAdminRole}); err != nil {
		t.Fatal(err)
	}
	if len(h.store.replaced) != 1 {
		t.Fatalf("replace calls = %v", h.store.replaced)
	}
	call := h.store.replaced[0]
	if call.accountID != readerID || call.roleID != adminRoleID {
		t.Fatalf("replace call = %+v", call)
	}
	if !slices.Equal(call.replacedRoleIDs, []int64{ownerRoleID, adminRoleID, memberRoleID}) {
		t.Fatalf("replaced roles = %v, want only the builtin org roles", call.replacedRoleIDs)
	}
	if len(h.cache.orgs) != 1 || len(h.cache.principals) != 1 {
		t.Fatalf("invalidations orgs=%v principals=%v", h.cache.orgs, h.cache.principals)
	}
	if got := h.actions(); len(got) != 1 || got[0] != orgs.ActionMemberRoleChanged {
		t.Fatalf("audit = %v", got)
	}
}

func TestUpdateMemberRoleFailureLeavesNoPartialEffects(t *testing.T) {
	h := newHarness(t)
	h.store.replaceErr = errors.New("insert failed")
	if _, err := h.svc.UpdateMemberRole(context.Background(), account(ownerID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: readerID, Role: access.BuiltinOrgAdminRole}); err == nil {
		t.Fatal("expected replacement failure")
	}
	if len(h.cache.orgs)+len(h.cache.principals)+len(h.events) != 0 {
		t.Fatal("failed replacement invalidated caches or audited")
	}
}

func TestUpdateMemberRoleValidation(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	var v *orgs.ValidationError
	if _, err := h.svc.UpdateMemberRole(ctx, account(ownerID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: readerID, Role: ""}); !errors.As(err, &v) || v.Fields["role"] != "Role is required." {
		t.Fatalf("empty role = %v", err)
	}
	if _, err := h.svc.UpdateMemberRole(ctx, account(ownerID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: readerID, Role: "Custom"}); !errors.As(err, &v) || v.Fields["role"] != "Role must be Owner, Administrator, or Baseline Access." {
		t.Fatalf("custom role = %v", err)
	}
}

func TestMemberTargetsOutsideTheOrgAreNotFound(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	accesstest.AssertNotFound(t, accesstest.Err(h.svc.GetMember(ctx, account(readerID), orgs.GetMemberInput{OrgID: testOrg, AccountID: nonMemberID})), "GetMember")
	accesstest.AssertNotFound(t, accesstest.Err(h.svc.ListMemberTeams(ctx, account(readerID), orgs.ListMemberTeamsInput{OrgID: testOrg, AccountID: nonMemberID, Params: database.ListTeamsParams{}})), "ListMemberTeams")
	accesstest.AssertNotFound(t, accesstest.Err(h.svc.UpdateMemberRole(ctx, account(ownerID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: nonMemberID, Role: access.BuiltinOrgAdminRole})), "UpdateMemberRole")
}

func TestListMembersScopesToOrgAndValidatesRole(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	page, err := h.svc.ListMembers(ctx, account(readerID), orgs.ListMembersInput{OrgID: testOrg, Params: database.ListOrgMembersParams{OrgID: 99}})
	if err != nil {
		t.Fatal(err)
	}
	if page.Items[0].OrgID != testOrg {
		t.Fatalf("listed org %d, want %d", page.Items[0].OrgID, testOrg)
	}
	var v *orgs.ValidationError
	_, err = h.svc.ListMembers(ctx, account(readerID), orgs.ListMembersInput{OrgID: testOrg, Params: database.ListOrgMembersParams{Role: "Custom"}})
	if !errors.As(err, &v) {
		t.Fatalf("invalid role filter = %v", err)
	}
}

func TestUpdateMemberRoleRevokesWhenDemotingAdministratorToBaseline(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	in := func(role string) orgs.UpdateMemberRoleInput {
		return orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: readerID, Role: role}
	}
	if _, err := h.svc.UpdateMemberRole(ctx, account(ownerID), in(access.BuiltinOrgAdminRole)); err != nil {
		t.Fatal(err)
	}
	if len(h.revoker.calls) != 0 {
		t.Fatalf("promotion revoked database sessions: %v", h.revoker.calls)
	}

	h.revoker.pending = true
	update, err := h.svc.UpdateMemberRole(ctx, account(ownerID), in(access.BuiltinOrgMemberRole))
	if err != nil {
		t.Fatal(err)
	}
	if len(h.revoker.calls) != 1 || h.revoker.calls[0] != [2]string{"1", "8"} || !update.Revocation.Pending {
		t.Fatalf("demotion revoke calls = %v status=%+v", h.revoker.calls, update.Revocation)
	}

	h.revoker.calls = nil
	if _, err := h.svc.UpdateMemberRole(ctx, account(ownerID), in(access.BuiltinOrgMemberRole)); err != nil {
		t.Fatal(err)
	}
	if len(h.revoker.calls) != 0 {
		t.Fatalf("same-role change revoked database sessions: %v", h.revoker.calls)
	}
}

// A refused removal records one denial and has no other effect. The cached
// access of the caller is dropped, because the store may have seen a newer
// role than the cache.
func TestTakingOwnerLevelPermissionsIsRefusedWithoutEffect(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		caller int64
		call   func(h *harness, p access.Principal) error
	}{
		"RemoveMember": {writerID, func(h *harness, p access.Principal) error {
			return accesstest.Err(h.svc.RemoveMember(ctx, p, orgs.RemoveMemberInput{OrgID: testOrg, AccountID: ownerID}))
		}},
		"RemoveTeamMember": {writerID, func(h *harness, p access.Principal) error {
			_, _, _, err := h.svc.RemoveTeamMember(ctx, p, orgs.RemoveTeamMemberInput{OrgID: testOrg, Slug: "core", AccountID: readerID})
			return err
		}},
		"DeleteTeam": {writerID, func(h *harness, p access.Principal) error {
			return accesstest.Err2(h.svc.DeleteTeam(ctx, p, orgs.DeleteTeamInput{OrgID: testOrg, Slug: "core"}))
		}},
		"UpdateMemberRole": {transferID, func(h *harness, p access.Principal) error {
			return accesstest.Err(h.svc.UpdateMemberRole(ctx, p, orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: ownerID, Role: access.BuiltinOrgAdminRole}))
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.store.owners[coOwnerID] = true
			h.store.members[coOwnerID] = true
			h.teams.ownerTeam = true
			var denials []access.Denial
			h.record = func(d access.Denial) { denials = append(denials, d) }

			if err := tc.call(h, account(tc.caller)); !errors.Is(err, orgs.ErrPrivilegedPolicy) {
				t.Fatalf("err = %v, want ErrPrivilegedPolicy", err)
			}
			if len(denials) != 1 || denials[0].Principal.Subject.ID != tc.caller || denials[0].Permission != access.PermOrgDelete {
				t.Fatalf("denials = %+v, want one for org:delete", denials)
			}
			if h.revoker.count() != 0 || len(h.events) != 0 || len(h.store.removed)+len(h.store.replaced)+h.teams.writes() != 0 {
				t.Fatal("a refused removal had side effects")
			}
			if !slices.Equal(h.cache.principals, [][2]int64{{testOrg, tc.caller}}) {
				t.Fatalf("principal invalidations = %v, want the caller", h.cache.principals)
			}

			denials = nil
			if err := tc.call(h, account(coOwnerID)); err != nil {
				t.Fatalf("by a co-owner: %v", err)
			}
			if len(denials) != 0 {
				t.Fatalf("an allowed change recorded denials: %+v", denials)
			}
		})
	}
}

// The permission the caller lacks counts even when its role grants it, for a
// credential with a smaller ceiling.
func TestTakingOwnerLevelPermissionsHonorsTheCeiling(t *testing.T) {
	h := newHarness(t)
	h.store.owners[coOwnerID] = true
	h.store.members[coOwnerID] = true
	p := account(ownerID)
	p.Ceiling = &access.ScopeSet{Permissions: []string{access.PermOrgWrite, access.PermOrgDelete}}
	_, err := h.svc.RemoveMember(context.Background(), p, orgs.RemoveMemberInput{OrgID: testOrg, AccountID: coOwnerID})
	if !errors.Is(err, orgs.ErrPrivilegedPolicy) {
		t.Fatalf("err = %v, want ErrPrivilegedPolicy", err)
	}
}

// The caller loses org:delete after the check and before the store has its
// lock. The answer is the one a caller without it always gets.
func TestMakingAnOwnerIsRefusedWhenTheCallerLosesThePermission(t *testing.T) {
	h := newHarness(t)
	h.store.replaceErr = &database.PrivilegedChangeError{Missing: []string{access.PermOrgDelete}}
	err := accesstest.Err(h.svc.UpdateMemberRole(context.Background(), account(ownerID), orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: readerID, Role: access.BuiltinOrgOwnerRole}))
	accesstest.AssertForbidden(t, err, "UpdateMemberRole")
	if errors.Is(err, orgs.ErrPrivilegedPolicy) || len(h.events) != 0 {
		t.Fatalf("err = %v, events = %v", err, h.events)
	}
}
