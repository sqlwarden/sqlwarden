package orgs_test

import (
	"context"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/access/accesstest"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/orgs"
)

// limited returns the account restricted to permissions, for a caller who may
// update a record but not read it.
func limited(id int64, permissions ...string) access.Principal {
	p := account(id)
	p.Ceiling = &access.ScopeSet{Permissions: permissions}
	return p
}

func TestUpdateTeamReturnsTheSavedTeam(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	in := updateTeamInputFor(testOrg, "core", orgs.UpdateTeamInput{Name: "Renamed"})
	team, err := h.svc.UpdateTeam(ctx, account(writerID), in)
	if err != nil {
		t.Fatal(err)
	}
	if want := (database.Team{ID: coreTeamID, OrgID: testOrg, Slug: "core", Name: "Renamed"}); team == nil || *team != want {
		t.Fatalf("team = %+v, want %+v", team, want)
	}

	team, err = h.svc.UpdateTeam(ctx, limited(writerID, access.PermOrgWrite), in)
	if err != nil || team != nil {
		t.Fatalf("team without org:read = %+v, %v; want none", team, err)
	}
	if len(h.teams.updated) != 2 {
		t.Fatalf("updates = %v, want both saved", h.teams.updated)
	}

	h.teams.vanished = true
	accesstest.AssertNotFound(t, accesstest.Err(h.svc.UpdateTeam(ctx, account(writerID), in)), "team deleted during the update")
}

func TestUpdateMemberRoleReturnsTheSavedMember(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.revoker.pending = true
	in := orgs.UpdateMemberRoleInput{OrgID: testOrg, AccountID: readerID, Role: access.BuiltinOrgAdminRole}
	update, err := h.svc.UpdateMemberRole(ctx, account(ownerID), in)
	if err != nil {
		t.Fatal(err)
	}
	if want := (orgs.Member{OrgID: testOrg, AccountID: readerID, Role: access.BuiltinOrgAdminRole}); update.Member == nil || *update.Member != want {
		t.Fatalf("member = %+v, want %+v", update.Member, want)
	}

	in.Role = access.BuiltinOrgMemberRole
	update, err = h.svc.UpdateMemberRole(ctx, limited(ownerID, access.PermOrgTransferOwnership), in)
	if err != nil || update.Member != nil || !update.Revocation.Pending {
		t.Fatalf("update without org:read = %+v, %v; want only the pending revocation", update, err)
	}

	h.store.replaceErr = database.ErrNotOrgMember
	accesstest.AssertNotFound(t, accesstest.Err(h.svc.UpdateMemberRole(ctx, account(ownerID), in)), "member removed during the update")
}
