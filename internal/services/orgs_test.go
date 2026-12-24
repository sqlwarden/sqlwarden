package services

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/jobs"
	"github.com/sqlwarden/internal/orgs"
)

type orgRevoker struct {
	execution.Revoker
	mu    sync.Mutex
	err   error
	calls [][2]string
}

func (r *orgRevoker) RevokeOrgAccount(_ context.Context, orgID, accountID string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, [2]string{orgID, accountID})
	return 1, r.err
}

func seedOwnedOrg(t testing.TB, svc *Services, deps Deps, slug string) (database.Organization, database.Account) {
	t.Helper()
	ctx := context.Background()
	owner, err := deps.DB.InsertAccount(ctx, slug+"-owner@example.com", "Owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.InsertInstanceAdmin(ctx, owner.ID); err != nil {
		t.Fatal(err)
	}
	admin := accountPrincipal(owner.ID)
	admin.InstanceAdmin = true
	org, err := svc.Orgs.Create(ctx, admin, orgs.CreateOrgInput{Name: slug})
	if err != nil {
		t.Fatal(err)
	}
	return org, owner
}

func builtinOrgRoleIDs(t *testing.T, deps Deps, orgID int64) map[string]int64 {
	t.Helper()
	roles, err := deps.DB.ListOrgRoles(context.Background(), orgID)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, role := range roles {
		if role.IsBuiltin {
			ids[role.Name] = role.ID
		}
	}
	return ids
}

func TestOrgStoreCreateOwnedOrgRollsBackWhenOwnerMembershipFails(t *testing.T) {
	deps := newTestDeps(t)
	store := orgStore{DB: deps.DB, enforcer: deps.Enforcer}
	ctx := context.Background()

	if _, err := store.CreateOwnedOrg(ctx, "rollback-org", "Rollback Org", 99999999); err == nil {
		t.Fatal("expected owner membership failure")
	}
	_, found, err := deps.DB.GetOrgBySlug(ctx, "rollback-org")
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatal("expected organization insert to roll back")
	}
	var roles []database.Role
	if err := deps.DB.NewSelect().Model(&roles).Where("name IN (?)", []string{access.BuiltinOrgOwnerRole, access.BuiltinOrgAdminRole, access.BuiltinOrgMemberRole}).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if len(roles) != 0 {
		t.Fatalf("expected seeded roles to roll back, got %d", len(roles))
	}
}

func TestOrgStoreReplaceBuiltinRoleRollsBackWhenNewBindingFails(t *testing.T) {
	deps := newTestDeps(t)
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, owner := seedOwnedOrg(t, svc, deps, "role-replace")
	member, err := deps.DB.InsertAccount(ctx, "role-replace-member@example.com", "Member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.AddOrgMember(ctx, org.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	ids := builtinOrgRoleIDs(t, deps, org.ID)
	adminRoleID := ids[access.BuiltinOrgAdminRole]
	if err := deps.Enforcer.BindRole(ctx, org.ID, adminRoleID, "account", member.ID, "org", org.ID, owner.ID); err != nil {
		t.Fatal(err)
	}

	store := orgStore{DB: deps.DB, enforcer: deps.Enforcer}
	replaced := []int64{ids[access.BuiltinOrgOwnerRole], adminRoleID}
	if _, err := store.ReplaceOrgMemberBuiltinRole(ctx, org.ID, member.ID, 99999999, replaced, database.AccessActor{AccountID: owner.ID}); err == nil {
		t.Fatal("expected invalid role binding failure")
	}
	hasAdmin, err := deps.DB.AccountHasRoleBinding(ctx, org.ID, adminRoleID, member.ID, "org", org.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !hasAdmin {
		t.Fatal("expected previous admin binding to remain after rollback")
	}
}

func TestOrgsUpdateMemberRoleReplacesBuiltinRole(t *testing.T) {
	deps := newTestDeps(t)
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, owner := seedOwnedOrg(t, svc, deps, "role-update")
	member, err := deps.DB.InsertAccount(ctx, "role-update-member@example.com", "Member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.AddOrgMember(ctx, org.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	ids := builtinOrgRoleIDs(t, deps, org.ID)

	_, err = svc.Orgs.UpdateMemberRole(ctx, accountPrincipal(owner.ID), orgs.UpdateMemberRoleInput{OrgID: org.ID, AccountID: member.ID, Role: access.BuiltinOrgAdminRole})
	assert.Nil(t, err)
	_, err = svc.Orgs.UpdateMemberRole(ctx, accountPrincipal(owner.ID), orgs.UpdateMemberRoleInput{OrgID: org.ID, AccountID: member.ID, Role: access.BuiltinOrgOwnerRole})
	assert.Nil(t, err)

	for name, want := range map[string]bool{
		access.BuiltinOrgAdminRole: false,
		access.BuiltinOrgOwnerRole: true,
	} {
		has, err := deps.DB.AccountHasRoleBinding(ctx, org.ID, ids[name], member.ID, "org", org.ID)
		if err != nil {
			t.Fatal(err)
		}
		if has != want {
			t.Fatalf("binding to %s = %v, want %v", name, has, want)
		}
	}
}

func TestOrgsRemoveMemberRevokesDatabaseSessionsInOrg(t *testing.T) {
	deps := newTestDeps(t)
	revoker := &orgRevoker{Revoker: deps.Runtime}
	deps.Revoker = revoker
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, owner := seedOwnedOrg(t, svc, deps, "remove-member")
	member, err := deps.DB.InsertAccount(ctx, "remove-member@example.com", "Member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.AddOrgMember(ctx, org.ID, member.ID); err != nil {
		t.Fatal(err)
	}

	status, err := svc.Orgs.RemoveMember(ctx, accountPrincipal(owner.ID), orgs.RemoveMemberInput{OrgID: org.ID, AccountID: member.ID})
	assert.Nil(t, err)
	assert.Equal(t, status.Pending, false)

	want := [2]string{strconv.FormatInt(org.ID, 10), strconv.FormatInt(member.ID, 10)}
	if len(revoker.calls) != 1 || revoker.calls[0] != want {
		t.Fatalf("revoke calls = %v, want [%v]", revoker.calls, want)
	}
	isMember, err := deps.DB.IsOrgMember(ctx, org.ID, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if isMember {
		t.Fatal("member was not removed")
	}
	assert.Equal(t, sessionRevokeJobs(t, deps), 0)
}

// Such sessions end by themselves. A retry would close the sessions that were
// opened since.
func TestQueuedRevokerReportsSlowClosesWithoutARetry(t *testing.T) {
	deps := newTestDeps(t)
	revoker := &orgRevoker{Revoker: deps.Runtime, err: fmt.Errorf("%w: %w", execution.ErrStillClosing, context.DeadlineExceeded)}
	queued := queuedRevoker{revoker: revoker, queue: jobs.NewStore(deps.DB), logger: deps.Logger}

	status, err := queued.RevokeOrgAccount(context.Background(), "7", "9")
	assert.Nil(t, err)
	assert.Equal(t, status.Pending, true)
	assert.Equal(t, status.Revoked, 1)
	assert.Equal(t, sessionRevokeJobs(t, deps), 0)
}

func TestQueuedRevokerQueuesOrgAccountRetryOnFailure(t *testing.T) {
	deps := newTestDeps(t)
	revoker := &orgRevoker{Revoker: deps.Runtime, err: errors.New("runtime unavailable")}
	queued := queuedRevoker{revoker: revoker, queue: jobs.NewStore(deps.DB), logger: deps.Logger}

	status, err := queued.RevokeOrgAccount(context.Background(), "7", "9")
	assert.Nil(t, err)
	assert.Equal(t, status.Pending, true)
	assert.Equal(t, status.Revoked, 0)
	assert.Equal(t, sessionRevokeJobs(t, deps), 1)

	in := jobs.SessionRevokeInput{Kind: jobs.SessionRevokeOrgAccount, OrgID: "7", AccountID: "9"}
	if _, found, err := jobs.NewStore(deps.DB).ActiveBySingletonKey(context.Background(), in.UniqueKey()); err != nil || !found {
		t.Fatalf("retry job for %s found=%v err=%v", in.UniqueKey(), found, err)
	}
}

func sessionRevokeJobs(t *testing.T, deps Deps) int {
	t.Helper()
	n, err := deps.DB.NewSelect().TableExpr("jobs").Where("type = ?", jobs.TypeSessionRevoke).Count(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestOrgStoreAcceptOrganizationInvitation(t *testing.T) {
	deps := newTestDeps(t)
	store := orgStore{DB: deps.DB, enforcer: deps.Enforcer}
	ctx := context.Background()
	owner, err := deps.DB.InsertAccount(ctx, "accept-owner@example.com", "Owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	org, err := deps.DB.InsertOrg(ctx, "accept-org", "Accept Org")
	if err != nil {
		t.Fatal(err)
	}
	invite := func(email string, expiresAt time.Time) database.OrganizationInvitation {
		t.Helper()
		inv, err := deps.DB.InsertOrganizationInvitation(ctx, org.ID, email, "hash-"+email, owner.ID, expiresAt)
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}
	future := time.Now().Add(time.Hour)

	t.Run("existing account joins and invitation is consumed", func(t *testing.T) {
		member, err := deps.DB.InsertAccount(ctx, "accept-existing@example.com", "Existing", nil)
		if err != nil {
			t.Fatal(err)
		}
		inv := invite("accept-existing@example.com", future)
		account, err := store.AcceptOrganizationInvitation(ctx, inv, member.ID, nil)
		if err != nil || account.ID != member.ID {
			t.Fatalf("accept = %+v, %v", account, err)
		}
		if ok, _ := deps.DB.IsOrgMember(ctx, org.ID, member.ID); !ok {
			t.Fatal("account was not added to the organization")
		}
		if _, err := store.AcceptOrganizationInvitation(ctx, inv, member.ID, nil); !errors.Is(err, orgs.ErrInvitationUnavailable) {
			t.Fatalf("second accept err = %v", err)
		}
	})

	t.Run("new account is created and joins", func(t *testing.T) {
		inv := invite("accept-new@example.com", future)
		account, err := store.AcceptOrganizationInvitation(ctx, inv, 0, &orgs.InvitedAccount{Email: "accept-new@example.com", Name: "New", PasswordHash: "hash"})
		if err != nil || account.ID == 0 {
			t.Fatalf("accept = %+v, %v", account, err)
		}
		if ok, _ := deps.DB.IsOrgMember(ctx, org.ID, account.ID); !ok {
			t.Fatal("new account was not added to the organization")
		}
	})

	for name, prepare := range map[string]func(*testing.T) database.OrganizationInvitation{
		"expired": func(*testing.T) database.OrganizationInvitation {
			return invite("accept-expired@example.com", time.Now().Add(-time.Minute))
		},
		"revoked": func(t *testing.T) database.OrganizationInvitation {
			inv := invite("accept-revoked@example.com", future)
			if ok, err := deps.DB.RevokeOrganizationInvitation(ctx, org.ID, inv.ID); err != nil || !ok {
				t.Fatalf("revoke = %v, %v", ok, err)
			}
			return inv
		},
	} {
		t.Run(name+" invitation rolls back membership and new account", func(t *testing.T) {
			inv := prepare(t)
			_, err := store.AcceptOrganizationInvitation(ctx, inv, 0, &orgs.InvitedAccount{Email: inv.Email, Name: "Late", PasswordHash: "hash"})
			if !errors.Is(err, orgs.ErrInvitationUnavailable) {
				t.Fatalf("err = %v, want ErrInvitationUnavailable", err)
			}
			if _, found, _ := deps.DB.GetAccountByEmail(ctx, inv.Email); found {
				t.Fatal("unavailable invitation left a created account behind")
			}
		})
	}
}
