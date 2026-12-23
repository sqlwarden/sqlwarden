package rbac_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/rbac"
)

const (
	orgTeamBindingID     int64 = 300
	orgMembersBindingID  int64 = 301
	wsMembersBindingID   int64 = 302
	envMembersBindingID  int64 = 303
	connMembersBindingID int64 = 304
	wsTeamBindingID      int64 = 305

	otherEnv  int64 = 43
	otherConn int64 = 53
)

// newRevocationHarness extends the workspace harness with group and team
// bindings and a second environment and connection in testWS.
func newRevocationHarness(t *testing.T) *harness {
	t.Helper()
	h := newWorkspaceHarness(t)
	s := h.store
	s.environments[otherEnv] = database.Environment{ID: otherEnv, WorkspaceID: testWS}
	s.connections[otherConn] = database.Connection{ID: otherConn, WorkspaceID: testWS, EnvironmentID: otherEnv}
	s.teamMembers = map[int64][]int64{teamID: {actorID, readerID}}
	s.bindings[orgTeamBindingID] = database.RoleBinding{ID: orgTeamBindingID, OrgID: testOrg, RoleID: customRoleID, SubjectType: access.SubjectTypeTeam, SubjectID: teamID, ResourceType: "org", ResourceID: testOrg}
	s.bindings[orgMembersBindingID] = database.RoleBinding{ID: orgMembersBindingID, OrgID: testOrg, RoleID: customRoleID, SubjectType: access.SubjectTypeOrgMembers, SubjectID: testOrg, ResourceType: "org", ResourceID: testOrg}
	s.bindings[wsMembersBindingID] = database.RoleBinding{ID: wsMembersBindingID, OrgID: testOrg, RoleID: wsRoleID, SubjectType: access.SubjectTypeWorkspaceMembers, SubjectID: testWS, ResourceType: "workspace", ResourceID: testWS}
	s.bindings[envMembersBindingID] = database.RoleBinding{ID: envMembersBindingID, OrgID: testOrg, RoleID: envRoleID, SubjectType: access.SubjectTypeWorkspaceMembers, SubjectID: testWS, ResourceType: "environment", ResourceID: testEnv}
	s.bindings[connMembersBindingID] = database.RoleBinding{ID: connMembersBindingID, OrgID: testOrg, RoleID: connRoleID, SubjectType: access.SubjectTypeWorkspaceMembers, SubjectID: testWS, ResourceType: "connection", ResourceID: testConn}
	s.bindings[wsTeamBindingID] = database.RoleBinding{ID: wsTeamBindingID, OrgID: testOrg, RoleID: wsRoleID, SubjectType: access.SubjectTypeTeam, SubjectID: teamID, ResourceType: "workspace", ResourceID: testWS}
	return h
}

type revokedSessions struct {
	org, workspace, connection []string
}

func assertRevoked(t *testing.T, r *fakeRevoker, want revokedSessions) {
	t.Helper()
	// Targets are revoked concurrently, so their order says nothing.
	for _, calls := range [][]string{r.org, r.workspace, r.connection} {
		slices.Sort(calls)
	}
	if !slices.Equal(r.org, want.org) || !slices.Equal(r.workspace, want.workspace) || !slices.Equal(r.connection, want.connection) {
		t.Fatalf("revoked org=%v workspace=%v connection=%v, want %+v", r.org, r.workspace, r.connection, want)
	}
}

func TestRevokePolicyRevokesDatabaseSessionsBySubject(t *testing.T) {
	for _, tc := range []struct {
		name      string
		bindingID int64
		want      revokedSessions
	}{
		{"account", customBindingID, revokedSessions{org: []string{"1/7"}}},
		{"team", orgTeamBindingID, revokedSessions{org: []string{"1/5", "1/7"}}},
		{"org members", orgMembersBindingID, revokedSessions{connection: []string{"50", "51", "53"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRevocationHarness(t)
			_, status, err := h.svc.RevokePolicy(context.Background(), account(actorID), rbac.RevokePolicyInput{OrgID: testOrg, BindingID: tc.bindingID})
			if err != nil {
				t.Fatalf("RevokePolicy: %v", err)
			}
			assertRevoked(t, h.revoker, tc.want)
			if status.Pending {
				t.Fatalf("status = %+v, want nothing pending", status)
			}
		})
	}
}

func TestRevokeWorkspacePolicyRevokesDatabaseSessionsBySubject(t *testing.T) {
	for _, tc := range []struct {
		name      string
		bindingID int64
		want      revokedSessions
	}{
		{"account on workspace", wsBindingID, revokedSessions{workspace: []string{"9/7"}}},
		{"account on environment", envBindingID, revokedSessions{workspace: []string{"9/7"}}},
		{"team on workspace", wsTeamBindingID, revokedSessions{workspace: []string{"9/5", "9/7"}}},
		{"workspace members on workspace", wsMembersBindingID, revokedSessions{connection: []string{"50", "53"}}},
		{"workspace members on environment", envMembersBindingID, revokedSessions{connection: []string{"50"}}},
		{"workspace members on connection", connMembersBindingID, revokedSessions{connection: []string{"50"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRevocationHarness(t)
			_, status, err := h.svc.RevokeWorkspacePolicy(context.Background(), account(actorID), rbac.RevokeWorkspacePolicyInput{OrgID: testOrg, WorkspaceID: testWS, BindingID: tc.bindingID})
			if err != nil {
				t.Fatalf("RevokeWorkspacePolicy: %v", err)
			}
			assertRevoked(t, h.revoker, tc.want)
			if status.Pending {
				t.Fatalf("status = %+v, want nothing pending", status)
			}
		})
	}
}

func TestRevokePolicyReportsPendingRevocation(t *testing.T) {
	for name, mutate := range map[string]func(*harness){
		"queued":         func(h *harness) { h.revoker.pending = true },
		"revoke failed":  func(h *harness) { h.revoker.err = errors.New("runtime unavailable") },
		"targets failed": func(h *harness) { h.store.targetErr = errors.New("store unavailable") },
	} {
		t.Run(name, func(t *testing.T) {
			h := newRevocationHarness(t)
			mutate(h)
			_, status, err := h.svc.RevokePolicy(context.Background(), account(actorID), rbac.RevokePolicyInput{OrgID: testOrg, BindingID: orgTeamBindingID})
			if err != nil {
				t.Fatalf("RevokePolicy: %v", err)
			}
			if !status.Pending {
				t.Fatalf("status = %+v, want pending", status)
			}
			if !slices.Equal(h.store.unbound, []int64{orgTeamBindingID}) {
				t.Fatalf("unbound = %v", h.store.unbound)
			}
		})
	}
}

func TestRevokeWorkspacePolicyReportsPendingRevocation(t *testing.T) {
	for name, mutate := range map[string]func(*harness){
		"queued":         func(h *harness) { h.revoker.pending = true },
		"revoke failed":  func(h *harness) { h.revoker.err = errors.New("runtime unavailable") },
		"targets failed": func(h *harness) { h.store.targetErr = errors.New("store unavailable") },
	} {
		t.Run(name, func(t *testing.T) {
			h := newRevocationHarness(t)
			mutate(h)
			_, status, err := h.svc.RevokeWorkspacePolicy(context.Background(), account(actorID), rbac.RevokeWorkspacePolicyInput{OrgID: testOrg, WorkspaceID: testWS, BindingID: wsMembersBindingID})
			if err != nil {
				t.Fatalf("RevokeWorkspacePolicy: %v", err)
			}
			if !status.Pending {
				t.Fatalf("status = %+v, want pending", status)
			}
			if !slices.Equal(h.store.unbound, []int64{wsMembersBindingID}) {
				t.Fatalf("unbound = %v", h.store.unbound)
			}
		})
	}
}

func TestRefusedPolicyRevocationRevokesNoDatabaseSessions(t *testing.T) {
	ctx := context.Background()
	h := newRevocationHarness(t)
	h.policy.set(readerID, access.PermPolicyModify)
	h.policy.setWorkspace(readerID, access.PermPolicyModify)
	if _, _, err := h.svc.RevokePolicy(ctx, account(readerID), rbac.RevokePolicyInput{OrgID: testOrg, BindingID: privBindingID}); !errors.Is(err, rbac.ErrPrivilegedPolicy) {
		t.Fatalf("RevokePolicy error = %v, want privileged refusal", err)
	}
	if _, _, err := h.svc.RevokeWorkspacePolicy(ctx, account(readerID), rbac.RevokeWorkspacePolicyInput{OrgID: testOrg, WorkspaceID: testWS, BindingID: wsPrivBindingID}); !errors.Is(err, rbac.ErrPrivilegedPolicy) {
		t.Fatalf("RevokeWorkspacePolicy error = %v, want privileged refusal", err)
	}
	if _, _, err := h.svc.RevokePolicy(ctx, account(nonMemberID), rbac.RevokePolicyInput{OrgID: testOrg, BindingID: customBindingID}); err == nil {
		t.Fatal("RevokePolicy by non member succeeded")
	}
	assertRevoked(t, h.revoker, revokedSessions{})
}
