package rbac_test

import (
	"context"
	"errors"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/access/accesstest"
	"github.com/sqlwarden/internal/rbac"
)

// The caller passes the checks before the write and loses org:delete before the
// store has its lock. The answer is the one a caller without it always gets.
func TestOwnerLevelPermissionLostBeforeTheWriteIsRefused(t *testing.T) {
	ctx := context.Background()
	remove := rbac.UpdateRoleInput{Name: "Changed", Permissions: []string{access.PermOrgRead}}
	cases := map[string]struct {
		want error
		call func(h *harness, p access.Principal) error
	}{
		"grant owner": {rbac.ErrPrivilegedPolicy, func(h *harness, p access.Principal) error {
			return h.svc.GrantPolicy(ctx, p, rbac.GrantPolicyInput{OrgID: testOrg, RoleID: ownerRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID})
		}},
		"grant an old custom role": {rbac.ErrPrivilegedPolicy, func(h *harness, p access.Principal) error {
			return h.svc.GrantPolicy(ctx, p, rbac.GrantPolicyInput{OrgID: testOrg, RoleID: privRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: actorID})
		}},
		"revoke": {rbac.ErrPrivilegedPolicy, func(h *harness, p access.Principal) error {
			return revokeErr(h.svc.RevokePolicy(ctx, p, rbac.RevokePolicyInput{OrgID: testOrg, BindingID: privBindingID}))
		}},
		"update role": {rbac.ErrPrivilegedRole, func(h *harness, p access.Principal) error {
			return accesstest.Err2(h.svc.UpdateRole(ctx, p, updateRoleInputFor(testOrg, privRoleID, remove)))
		}},
		"workspace grant": {rbac.ErrPrivilegedPolicy, func(h *harness, p access.Principal) error {
			return accesstest.Err(h.svc.GrantWorkspacePolicy(ctx, p, rbac.GrantWorkspacePolicyInput{OrgID: testOrg, WorkspaceID: testWS, RoleID: wsPrivRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: actorID}))
		}},
		"workspace revoke": {rbac.ErrPrivilegedPolicy, func(h *harness, p access.Principal) error {
			return revokeErr(h.svc.RevokeWorkspacePolicy(ctx, p, rbac.RevokeWorkspacePolicyInput{OrgID: testOrg, WorkspaceID: testWS, BindingID: wsPrivBindingID}))
		}},
		"update workspace role": {rbac.ErrPrivilegedRole, func(h *harness, p access.Principal) error {
			return accesstest.Err2(h.svc.UpdateWorkspaceRole(ctx, p, updateWorkspaceRoleInputFor(testOrg, testWS, wsPrivRoleID, rbac.UpdateRoleInput{Name: "Changed", Permissions: []string{access.PermWsRead}})))
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newWorkspaceHarness(t)
			h.policy.set(readerID, access.PermPolicyModify, access.PermOrgDelete, access.PermOrgTransferOwnership)
			h.policy.setWorkspace(readerID, access.PermPolicyModify)
			h.store.lost = []string{access.PermOrgDelete}
			h.store.lose = func() { h.policy.set(readerID, access.PermPolicyModify) }

			err := tc.call(h, account(readerID))
			var refusal *rbac.RefusalError
			if !errors.Is(err, tc.want) || !errors.As(err, &refusal) {
				t.Fatalf("err = %v, want a refusal with %v", err, tc.want)
			}
			if len(h.denials) != 1 || h.denials[0].Permission != access.PermOrgDelete || h.denials[0].Principal.Subject.ID != readerID {
				t.Fatalf("denials = %+v, want one for org:delete", h.denials)
			}
			if len(h.events)+len(h.store.bound)+len(h.store.unbound)+len(h.store.created)+len(h.store.updated)+len(h.revoker.org)+len(h.revoker.workspace) != 0 {
				t.Fatal("a refused change had side effects")
			}

			h.denials, h.store.lost = nil, nil
			err = tc.call(h, account(actorID))
			if name == "grant an old custom role" || name == "workspace grant" {
				assertOwnerLevelRoleRefused(t, h, err)
			} else if err != nil {
				t.Fatalf("by a holder: %v", err)
			}
			if len(h.denials) != 0 {
				t.Fatalf("an allowed change recorded denials: %+v", h.denials)
			}
		})
	}
}
