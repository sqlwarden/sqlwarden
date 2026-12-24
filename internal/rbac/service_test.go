package rbac_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/access/accesstest"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/pagination"
	"github.com/sqlwarden/internal/rbac"
	"github.com/sqlwarden/internal/revocation"
)

const (
	testOrg    int64 = 1
	otherOrg   int64 = 2
	missingOrg int64 = 3

	actorID     int64 = 5
	readerID    int64 = 7
	nonMemberID int64 = 9
	foreignID   int64 = 10

	teamID        int64 = 30
	foreignTeamID int64 = 31

	ownerRoleID   int64 = 100
	adminRoleID   int64 = 101
	customRoleID  int64 = 103
	wsRoleID      int64 = 104
	privRoleID    int64 = 105
	foreignRoleID int64 = 106
	unboundRoleID int64 = 107

	customBindingID  int64 = 200
	ownerBindingID   int64 = 201
	wsBindingID      int64 = 202
	privBindingID    int64 = 203
	foreignBindingID int64 = 204
)

type bindCall struct {
	roleID, subjectID, resourceID, grantedBy int64
	subjectType, resourceType                string
}

type fakeStore struct {
	roles    map[int64]database.Role
	bindings map[int64]database.RoleBinding
	members  map[int64]bool
	nextRole int64

	workspaces   map[int64]database.Workspace
	environments map[int64]database.Environment
	connections  map[int64]database.Connection

	teamMembers   map[int64][]int64
	targetErr     error
	connListCalls []string

	created   []string
	updated   []int64
	deleted   []int64
	bound     []bindCall
	unbound   []int64
	createErr error
	updateErr error
	// beforeGrant runs at the start of GrantRole, after the service's
	// up-front checks, to change state the way a concurrent request would.
	beforeGrant func()
	// lost lists permissions that every actor lost after the service's
	// up-front checks. lose runs when the store finds that out.
	lost []string
	lose func()
}

func newFakeStore() *fakeStore {
	wsID := testWS
	return &fakeStore{
		roles: map[int64]database.Role{
			ownerRoleID:   {ID: ownerRoleID, OrgID: testOrg, Name: access.BuiltinOrgOwnerRole, ScopeType: "org", IsBuiltin: true},
			adminRoleID:   {ID: adminRoleID, OrgID: testOrg, Name: access.BuiltinOrgAdminRole, ScopeType: "org", IsBuiltin: true},
			customRoleID:  {ID: customRoleID, OrgID: testOrg, Name: "Custom", ScopeType: "org", Permissions: []string{access.PermPolicyRead}},
			wsRoleID:      {ID: wsRoleID, OrgID: testOrg, Name: "Workspace", ScopeType: "workspace", WorkspaceID: &wsID},
			privRoleID:    {ID: privRoleID, OrgID: testOrg, Name: "Deleter", ScopeType: "org", Permissions: []string{access.PermOrgDelete}},
			foreignRoleID: {ID: foreignRoleID, OrgID: otherOrg, Name: "Foreign", ScopeType: "org"},
			unboundRoleID: {ID: unboundRoleID, OrgID: testOrg, Name: "Unbound", ScopeType: "org"},
		},
		bindings: map[int64]database.RoleBinding{
			customBindingID:  {ID: customBindingID, OrgID: testOrg, RoleID: customRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID, ResourceType: "org", ResourceID: testOrg},
			ownerBindingID:   {ID: ownerBindingID, OrgID: testOrg, RoleID: ownerRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: actorID, ResourceType: "org", ResourceID: testOrg},
			wsBindingID:      {ID: wsBindingID, OrgID: testOrg, RoleID: wsRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID, ResourceType: "workspace", ResourceID: wsID},
			privBindingID:    {ID: privBindingID, OrgID: testOrg, RoleID: privRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID, ResourceType: "org", ResourceID: testOrg},
			foreignBindingID: {ID: foreignBindingID, OrgID: otherOrg, RoleID: foreignRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: foreignID, ResourceType: "org", ResourceID: otherOrg},
		},
		members:      map[int64]bool{actorID: true, readerID: true},
		nextRole:     500,
		workspaces:   map[int64]database.Workspace{},
		environments: map[int64]database.Environment{},
		connections:  map[int64]database.Connection{},
	}
}

// requirePrivileged mirrors the store's check of the actor under its lock.
func (s *fakeStore) requirePrivileged(actor database.AccessActor, changed []string) error {
	var missing []string
	for _, permission := range changed {
		if !slices.Contains(actor.Privileged, permission) || slices.Contains(s.lost, permission) {
			missing = append(missing, permission)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if s.lose != nil {
		s.lose()
	}
	return &database.PrivilegedChangeError{Missing: missing}
}

func (s *fakeStore) ListRolesPage(_ context.Context, params database.ListRolesParams) (pagination.Page[database.Role], error) {
	return pagination.Page[database.Role]{Items: []database.Role{{OrgID: params.OrgID}}}, nil
}

func (s *fakeStore) GetRole(_ context.Context, id, orgID int64) (database.Role, bool, error) {
	role, ok := s.roles[id]
	if !ok || role.OrgID != orgID {
		return database.Role{}, false, nil
	}
	return role, true, nil
}

func (s *fakeStore) CreateRole(_ context.Context, orgID int64, workspaceID *int64, name, _, scopeType string, permissions []string, actor database.AccessActor) (int64, error) {
	if err := s.requirePrivileged(actor, database.PrivilegedRoleChange(nil, permissions)); err != nil {
		return 0, err
	}
	if s.createErr != nil {
		return 0, s.createErr
	}
	s.nextRole++
	s.roles[s.nextRole] = database.Role{ID: s.nextRole, OrgID: orgID, WorkspaceID: workspaceID, Name: name, ScopeType: scopeType, Permissions: permissions}
	s.created = append(s.created, name)
	return s.nextRole, nil
}

func (s *fakeStore) UpdateRole(_ context.Context, roleID, orgID int64, name, _ string, expected, permissions []string, actor database.AccessActor) error {
	if err := s.requirePrivileged(actor, database.PrivilegedRoleChange(expected, permissions)); err != nil {
		return err
	}
	if s.updateErr != nil {
		return s.updateErr
	}
	role, ok := s.roles[roleID]
	if !ok || role.OrgID != orgID {
		return access.ErrRoleNotFound
	}
	if role.IsBuiltin {
		return access.ErrBuiltinRole
	}
	role.Name, role.Permissions = name, permissions
	s.roles[roleID] = role
	s.updated = append(s.updated, roleID)
	return nil
}

func (s *fakeStore) DeleteRole(_ context.Context, roleID, orgID int64) error {
	role, ok := s.roles[roleID]
	if !ok || role.OrgID != orgID {
		return access.ErrRoleNotFound
	}
	if role.IsBuiltin {
		return access.ErrBuiltinRole
	}
	count := 0
	for _, b := range s.bindings {
		if b.RoleID == roleID {
			count++
		}
	}
	if count > 0 {
		return access.RoleInUseError{BindingCount: count}
	}
	delete(s.roles, roleID)
	s.deleted = append(s.deleted, roleID)
	return nil
}

func (s *fakeStore) ListOrgPoliciesPage(_ context.Context, params database.ListOrgPoliciesParams) (pagination.Page[database.WorkspacePolicyListItem], error) {
	return pagination.Page[database.WorkspacePolicyListItem]{Items: []database.WorkspacePolicyListItem{{ResourceID: params.OrgID}}}, nil
}

func (s *fakeStore) ListRoleBindingsForRole(_ context.Context, orgID, roleID int64) ([]database.RoleBinding, error) {
	var out []database.RoleBinding
	for _, b := range s.bindings {
		if b.OrgID == orgID && b.RoleID == roleID {
			out = append(out, b)
		}
	}
	return out, nil
}

func (s *fakeStore) GetRoleBinding(_ context.Context, id, orgID int64) (database.RoleBinding, bool, error) {
	b, ok := s.bindings[id]
	if !ok || b.OrgID != orgID {
		return database.RoleBinding{}, false, nil
	}
	return b, true, nil
}

func (s *fakeStore) GetPolicyBindingItem(_ context.Context, orgID int64, b database.RoleBinding) (database.WorkspacePolicyListItem, error) {
	return database.WorkspacePolicyListItem{BindingID: b.ID, ResourceID: orgID}, nil
}

// GrantRole mirrors the store's bind-time checks: the account subject must
// still be an org member, the role's owner-level permissions must still equal
// the set the grant was authorized against, and a custom role with such a
// permission is not given to anyone new.
func (s *fakeStore) GrantRole(_ context.Context, g database.RoleGrant) (bool, error) {
	if s.beforeGrant != nil {
		s.beforeGrant()
	}
	if g.SubjectType == access.SubjectTypeAccount && !s.members[g.SubjectID] {
		return false, database.ErrGrantTargetNotFound
	}
	role, ok := s.roles[g.RoleID]
	if !ok || role.OrgID != g.OrgID {
		return false, database.ErrGrantTargetNotFound
	}
	if !slices.Equal(role.PrivilegedPermissions(), g.Privileged) {
		return false, access.ErrRoleChanged
	}
	if err := s.requirePrivileged(database.AccessActor{AccountID: g.GrantedBy, Privileged: g.Privileged}, g.Privileged); err != nil {
		return false, err
	}
	for _, b := range s.bound {
		if b.roleID == g.RoleID && b.subjectType == g.SubjectType && b.subjectID == g.SubjectID && b.resourceType == g.ResourceType && b.resourceID == g.ResourceID {
			return false, nil
		}
	}
	if len(g.Privileged) > 0 && !role.IsBuiltin {
		for _, b := range s.bindings {
			if b.RoleID == g.RoleID && b.SubjectType == g.SubjectType && b.SubjectID == g.SubjectID && b.ResourceType == g.ResourceType && b.ResourceID == g.ResourceID {
				return false, nil
			}
		}
		return false, database.ErrOwnerLevelCustomRole
	}
	s.bound = append(s.bound, bindCall{roleID: g.RoleID, subjectType: g.SubjectType, subjectID: g.SubjectID, resourceType: g.ResourceType, resourceID: g.ResourceID, grantedBy: g.GrantedBy})
	return true, nil
}

// UnbindRole mirrors the store's in-transaction guard that refuses removing
// the organization's last account owner binding.
func (s *fakeStore) UnbindRole(_ context.Context, bindingID, orgID int64, actor database.AccessActor) error {
	if err := s.requirePrivileged(actor, s.roles[s.bindings[bindingID].RoleID].PrivilegedPermissions()); err != nil {
		return err
	}
	if b := s.bindings[bindingID]; b.RoleID == ownerRoleID && b.SubjectType == access.SubjectTypeAccount {
		owners := 0
		for _, other := range s.bindings {
			if other.OrgID == orgID && other.RoleID == ownerRoleID && other.SubjectType == access.SubjectTypeAccount && other.ResourceType == "org" {
				owners++
			}
		}
		if owners <= 1 {
			return database.ErrLastOrgOwner
		}
	}
	delete(s.bindings, bindingID)
	s.unbound = append(s.unbound, bindingID)
	return nil
}

func (s *fakeStore) GetAccount(_ context.Context, id int64) (database.Account, bool, error) {
	switch id {
	case actorID, readerID, nonMemberID, foreignID:
		return database.Account{ID: id}, true, nil
	}
	return database.Account{}, false, nil
}

func (s *fakeStore) IsOrgMember(_ context.Context, orgID, accountID int64) (bool, error) {
	return orgID == testOrg && s.members[accountID], nil
}

func (s *fakeStore) ListTeamMemberAccountIDs(_ context.Context, id int64) ([]int64, error) {
	if s.targetErr != nil {
		return nil, s.targetErr
	}
	return s.teamMembers[id], nil
}

func (s *fakeStore) ListOrgConnections(_ context.Context, orgID int64) ([]database.Connection, error) {
	s.connListCalls = append(s.connListCalls, "org")
	if s.targetErr != nil {
		return nil, s.targetErr
	}
	out := []database.Connection{}
	for _, conn := range s.connections {
		if ws, ok := s.workspaces[conn.WorkspaceID]; ok && ws.OrgID != nil && *ws.OrgID == orgID {
			out = append(out, conn)
		}
	}
	slices.SortFunc(out, func(a, b database.Connection) int { return int(a.ID - b.ID) })
	return out, nil
}

func (s *fakeStore) ListConnectionIDsInWorkspace(_ context.Context, workspaceID int64, environmentID *int64) ([]int64, error) {
	s.connListCalls = append(s.connListCalls, "workspace")
	if s.targetErr != nil {
		return nil, s.targetErr
	}
	ids := []int64{}
	for _, conn := range s.connections {
		if conn.WorkspaceID == workspaceID && (environmentID == nil || conn.EnvironmentID == *environmentID) {
			ids = append(ids, conn.ID)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// fakeRevoker records the database session revocations a revoked binding
// triggers.
type fakeRevoker struct {
	mu         sync.Mutex
	org        []string
	workspace  []string
	connection []string
	pending    bool
	err        error
}

func (r *fakeRevoker) status() (revocation.Status, error) {
	return revocation.Status{Revoked: 1, Pending: r.pending}, r.err
}

func (r *fakeRevoker) RevokeOrgAccount(_ context.Context, orgID, accountID string) (revocation.Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.org = append(r.org, orgID+"/"+accountID)
	return r.status()
}

func (r *fakeRevoker) RevokeGrant(context.Context, string) (revocation.Status, error) {
	return revocation.Status{}, nil
}

func (r *fakeRevoker) RevokeWorkspaceAccount(_ context.Context, workspaceID, accountID string) (revocation.Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.workspace = append(r.workspace, workspaceID+"/"+accountID)
	return r.status()
}

func (r *fakeRevoker) RevokeConnection(_ context.Context, connectionID string) (revocation.Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connection = append(r.connection, connectionID)
	return r.status()
}

func revokeErr(_ rbac.Binding, _ revocation.Status, err error) error { return err }

func (s *fakeStore) GetTeamByID(_ context.Context, id int64) (database.Team, bool, error) {
	switch id {
	case teamID:
		return database.Team{ID: id, OrgID: testOrg}, true, nil
	case foreignTeamID:
		return database.Team{ID: id, OrgID: otherOrg}, true, nil
	}
	return database.Team{}, false, nil
}

type fakeDirectory struct{ store *fakeStore }

func (d fakeDirectory) GetOrg(_ context.Context, id int64) (access.Org, bool, error) {
	return access.Org{ID: id}, id == testOrg, nil
}

func (d fakeDirectory) IsOrgMember(ctx context.Context, orgID, accountID int64) (bool, error) {
	// missingOrg reports membership so the Requirer reaches its org lookup.
	if orgID == missingOrg {
		return true, nil
	}
	return d.store.IsOrgMember(ctx, orgID, accountID)
}

func (fakeDirectory) IsEffectiveWorkspaceMember(context.Context, int64, int64, int64) (bool, error) {
	return false, nil
}

func (d fakeDirectory) GetWorkspace(_ context.Context, id int64) (access.Workspace, bool, error) {
	ws, ok := d.store.workspaces[id]
	if !ok {
		return access.Workspace{}, false, nil
	}
	return access.Workspace{ID: ws.ID, OrgID: ws.OrgID, OwnerType: ws.OwnerType}, true, nil
}

func (fakeDirectory) GetConnection(context.Context, int64) (access.Connection, bool, error) {
	return access.Connection{}, false, nil
}

// fakePolicy grants each account exactly the organization permissions listed
// for it, and separately the permissions listed for it on workspace testWS.
type fakePolicy struct {
	grants   map[int64]map[string]bool
	wsGrants map[int64]map[string]bool
}

func (p *fakePolicy) Can(_ context.Context, accountID, orgID int64, ownerType, resourceType string, resourceID int64, permission string) bool {
	if ownerType != "org" {
		return false
	}
	switch {
	case resourceType == "org" && resourceID == orgID:
		return p.grants[accountID][permission]
	case resourceType == "workspace" && resourceID == testWS:
		return p.wsGrants[accountID][permission]
	}
	return false
}

// EffectivePermissions echoes the resolved resource so tests can see what
// the service asked about.
func (p *fakePolicy) EffectivePermissions(_ context.Context, accountID, orgID int64, ownerType, resourceType string, resourceID int64) ([]string, error) {
	return []string{fmt.Sprintf("%d/%d/%s/%s/%d", accountID, orgID, ownerType, resourceType, resourceID)}, nil
}

func (*fakePolicy) Prefetch(context.Context, int64, int64, string, string, []int64) error {
	return nil
}

func (p *fakePolicy) setWorkspace(accountID int64, permissions ...string) {
	granted := map[string]bool{}
	for _, permission := range permissions {
		granted[permission] = true
	}
	p.wsGrants[accountID] = granted
}

func (p *fakePolicy) set(accountID int64, permissions ...string) {
	granted := map[string]bool{}
	for _, permission := range permissions {
		granted[permission] = true
	}
	p.grants[accountID] = granted
}

type harness struct {
	svc      *rbac.Service
	store    *fakeStore
	policy   *fakePolicy
	revoker  *fakeRevoker
	events   []audit.Event
	auditErr error
	denials  []access.Denial
}

// RecordDenial implements [access.DenialRecorder].
func (h *harness) RecordDenial(_ context.Context, d access.Denial) { h.denials = append(h.denials, d) }

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{store: newFakeStore(), revoker: &fakeRevoker{}, policy: &fakePolicy{grants: map[int64]map[string]bool{}, wsGrants: map[int64]map[string]bool{}}}
	h.policy.set(actorID, access.AllPermissions()...)
	h.policy.setWorkspace(actorID, access.AllPermissions()...)
	h.svc = rbac.New(rbac.Deps{
		Store:    h.store,
		Revoker:  h.revoker,
		Requirer: access.NewRequirer(fakeDirectory{store: h.store}, h.policy, access.WithDenialRecorder(h)),
		Audit: audit.WriterFunc(func(_ context.Context, e audit.Event) error {
			if h.auditErr != nil {
				return h.auditErr
			}
			h.events = append(h.events, e)
			return nil
		}),
	})
	return h
}

func (h *harness) actions() []string {
	out := make([]string, len(h.events))
	for i, e := range h.events {
		out[i] = e.Action
	}
	return out
}

func account(id int64) access.Principal {
	return access.Principal{Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: id}}
}

func allBut(excluded string) []string {
	out := []string{}
	for _, permission := range access.AllPermissions() {
		if permission != excluded {
			out = append(out, permission)
		}
	}
	return out
}

type methodCase struct {
	name       string
	permission string
	call       func(h *harness, p access.Principal, org int64) error
}

func methodCases() []methodCase {
	ctx := context.Background()
	return []methodCase{
		{"ListRoles", access.PermPolicyRead, func(h *harness, p access.Principal, org int64) error {
			return accesstest.Err(h.svc.ListRoles(ctx, p, listRolesInputFor(org, rbac.ListRolesInput{})))
		}},
		{"GetRole", access.PermPolicyRead, func(h *harness, p access.Principal, org int64) error {
			return accesstest.Err(h.svc.GetRole(ctx, p, rbac.GetRoleInput{OrgID: org, RoleID: customRoleID}))
		}},
		{"CreateRole", access.PermPolicyModify, func(h *harness, p access.Principal, org int64) error {
			return accesstest.Err(h.svc.CreateRole(ctx, p, createRoleInputFor(org, rbac.CreateRoleInput{Name: "New", Permissions: []string{access.PermOrgRead}})))
		}},
		{"UpdateRole", access.PermPolicyModify, func(h *harness, p access.Principal, org int64) error {
			return accesstest.Err2(h.svc.UpdateRole(ctx, p, updateRoleInputFor(org, customRoleID, rbac.UpdateRoleInput{Name: "Renamed"})))
		}},
		{"DeleteRole", access.PermPolicyModify, func(h *harness, p access.Principal, org int64) error {
			return h.svc.DeleteRole(ctx, p, rbac.DeleteRoleInput{OrgID: org, RoleID: unboundRoleID})
		}},
		{"ListPolicies", access.PermPolicyRead, func(h *harness, p access.Principal, org int64) error {
			return accesstest.Err(h.svc.ListPolicies(ctx, p, rbac.ListPoliciesInput{OrgID: org, Params: database.ListOrgPoliciesParams{}}))
		}},
		{"GetPolicy", access.PermPolicyRead, func(h *harness, p access.Principal, org int64) error {
			return accesstest.Err(h.svc.GetPolicy(ctx, p, rbac.GetPolicyInput{OrgID: org, BindingID: customBindingID}))
		}},
		{"GrantPolicy", access.PermPolicyModify, func(h *harness, p access.Principal, org int64) error {
			return h.svc.GrantPolicy(ctx, p, grantPolicyInputFor(org, rbac.GrantPolicyInput{RoleID: customRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID}))
		}},
		{"RevokePolicy", access.PermPolicyModify, func(h *harness, p access.Principal, org int64) error {
			return revokeErr(h.svc.RevokePolicy(ctx, p, rbac.RevokePolicyInput{OrgID: org, BindingID: customBindingID}))
		}},
		{"ListPermissions", "", func(h *harness, p access.Principal, org int64) error {
			return accesstest.Err(h.svc.ListPermissions(ctx, p, rbac.ListPermissionsInput{OrgID: org}))
		}},
	}
}

func TestDenyMatrix(t *testing.T) {
	for _, tc := range methodCases() {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			accesstest.AssertNotFound(t, tc.call(h, account(nonMemberID), testOrg), "non-member")
			accesstest.AssertNotFound(t, tc.call(h, account(actorID), missingOrg), "missing org")
			accesstest.AssertNotFound(t, tc.call(h, account(actorID), otherOrg), "foreign org")

			if tc.permission != "" {
				h.policy.set(readerID, allBut(tc.permission)...)
				accesstest.AssertForbidden(t, tc.call(h, account(readerID), testOrg), "member without "+tc.permission)
				h.policy.set(readerID, tc.permission)
			} else {
				h.policy.set(readerID)
			}
			if err := tc.call(h, account(readerID), testOrg); err != nil {
				t.Fatalf("member holding only %q: %v", tc.permission, err)
			}
		})
	}
}

func TestBuiltinRolesAreImmutable(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	_, _, err := h.svc.UpdateRole(ctx, account(actorID), updateRoleInputFor(testOrg, adminRoleID, rbac.UpdateRoleInput{Name: "Renamed"}))
	if !errors.Is(err, rbac.ErrBuiltinRole) {
		t.Fatalf("UpdateRole builtin error = %v, want ErrBuiltinRole", err)
	}
	if err := h.svc.DeleteRole(ctx, account(actorID), rbac.DeleteRoleInput{OrgID: testOrg, RoleID: adminRoleID}); !errors.Is(err, rbac.ErrBuiltinRole) {
		t.Fatalf("DeleteRole builtin error = %v, want ErrBuiltinRole", err)
	}
	if len(h.store.updated) != 0 || len(h.store.deleted) != 0 || len(h.events) != 0 {
		t.Fatalf("builtin role changed: updated=%v deleted=%v events=%v", h.store.updated, h.store.deleted, h.actions())
	}
}

func TestCreateRoleValidatesScopeBeforeWriting(t *testing.T) {
	ws := int64(9)
	cases := map[string]struct {
		in    rbac.CreateRoleInput
		field string
		msg   string
	}{
		"name":        {rbac.CreateRoleInput{Permissions: []string{access.PermOrgRead}}, "name", "Name is required."},
		"scope":       {rbac.CreateRoleInput{Name: "R", ScopeType: "workspace"}, "scope_type", "Organization roles must have scope_type=org."},
		"workspace":   {rbac.CreateRoleInput{Name: "R", WorkspaceID: &ws}, "workspace_id", "Organization roles cannot set workspace_id."},
		"unknown":     {rbac.CreateRoleInput{Name: "R", Permissions: []string{"nope:nope"}}, "permissions", "Permission nope:nope is not valid for scope org."},
		"first error": {rbac.CreateRoleInput{Name: "R", Permissions: []string{"a:a", "b:b"}}, "permissions", "Permission a:a is not valid for scope org."},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			_, err := h.svc.CreateRole(context.Background(), account(actorID), createRoleInputFor(testOrg, tc.in))
			var validation *rbac.ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("error = %v, want ValidationError", err)
			}
			if got := validation.Fields[tc.field]; got != tc.msg {
				t.Fatalf("field %s = %q, want %q", tc.field, got, tc.msg)
			}
			if len(h.store.created) != 0 {
				t.Fatalf("store called despite invalid input: %v", h.store.created)
			}
		})
	}
}

func TestCreateRoleDefaultsToOrgScopeAndAudits(t *testing.T) {
	h := newHarness(t)
	role, err := h.svc.CreateRole(context.Background(), account(actorID), createRoleInputFor(testOrg, rbac.CreateRoleInput{
		Name: "Readers", Permissions: []string{access.PermOrgRead, access.PermPolicyRead},
	}))
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	if role.ScopeType != "org" || role.WorkspaceID != nil || role.Name != "Readers" {
		t.Fatalf("role = %+v", role)
	}
	if len(h.events) != 1 || h.events[0].Action != rbac.ActionRoleCreated {
		t.Fatalf("events = %v", h.actions())
	}
	e := h.events[0]
	if e.Resource != "role" || e.Metadata["permissions"] != access.PermOrgRead+","+access.PermPolicyRead {
		t.Fatalf("event = %+v", e)
	}
}

func TestStorePermissionErrorsBecomeValidation(t *testing.T) {
	for _, storeErr := range []error{access.ErrInvalidScopePermission, access.ErrUnknownPermission} {
		h := newHarness(t)
		h.store.createErr = storeErr
		h.store.updateErr = storeErr
		const want = "Permissions include a permission that is not valid for this scope."
		_, err := h.svc.CreateRole(context.Background(), account(actorID), createRoleInputFor(testOrg, rbac.CreateRoleInput{Name: "R"}))
		var validation *rbac.ValidationError
		if !errors.As(err, &validation) || validation.Fields["permissions"] != want {
			t.Fatalf("CreateRole %v: error = %v", storeErr, err)
		}
		_, _, err = h.svc.UpdateRole(context.Background(), account(actorID), updateRoleInputFor(testOrg, customRoleID, rbac.UpdateRoleInput{Name: "R"}))
		if !errors.As(err, &validation) || validation.Fields["permissions"] != want {
			t.Fatalf("UpdateRole %v: error = %v", storeErr, err)
		}
	}
}

func TestCreateRoleDuplicateNameIsValidation(t *testing.T) {
	h := newHarness(t)
	h.store.createErr = errors.New("UNIQUE constraint failed: roles.org_id, roles.name")
	_, err := h.svc.CreateRole(context.Background(), account(actorID), createRoleInputFor(testOrg, rbac.CreateRoleInput{Name: "Dup"}))
	var validation *rbac.ValidationError
	if !errors.As(err, &validation) || validation.Fields["name"] != "A role with this name already exists in this organization." {
		t.Fatalf("duplicate error = %v", err)
	}
}

func TestUpdateRoleValidation(t *testing.T) {
	h := newHarness(t)
	_, _, err := h.svc.UpdateRole(context.Background(), account(actorID), updateRoleInputFor(testOrg, customRoleID, rbac.UpdateRoleInput{}))
	var validation *rbac.ValidationError
	if !errors.As(err, &validation) || validation.Fields["name"] != "Name is required." {
		t.Fatalf("error = %v", err)
	}
	h.store.updateErr = errors.New("UNIQUE constraint failed: roles.org_id, roles.name")
	_, _, err = h.svc.UpdateRole(context.Background(), account(actorID), updateRoleInputFor(testOrg, customRoleID, rbac.UpdateRoleInput{Name: "Dup"}))
	if !errors.As(err, &validation) || validation.Fields["name"] != "A role with this name already exists in this organization." {
		t.Fatalf("duplicate error = %v", err)
	}
}

func TestUpdateRoleConcurrentChangeIsRefused(t *testing.T) {
	h := newHarness(t)
	h.store.updateErr = access.ErrRoleChanged
	_, _, err := h.svc.UpdateRole(context.Background(), account(actorID), updateRoleInputFor(testOrg, customRoleID, rbac.UpdateRoleInput{Name: "R"}))
	if !errors.Is(err, rbac.ErrRoleChanged) {
		t.Fatalf("error = %v, want ErrRoleChanged", err)
	}
	if len(h.events) != 0 {
		t.Fatalf("refused update audited: %v", h.actions())
	}
}

func TestUpdateRoleRevokesDatabaseSessionsOnlyWhenPermissionsShrink(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	in := rbac.UpdateRoleInput{Name: "Custom", Permissions: []string{access.PermPolicyRead, access.PermOrgRead}}
	if _, status, err := h.svc.UpdateRole(ctx, account(actorID), updateRoleInputFor(testOrg, customRoleID, in)); err != nil || status.Revoked != 0 {
		t.Fatalf("grow: status=%+v err=%v", status, err)
	}
	if len(h.revoker.org) != 0 {
		t.Fatalf("adding a permission revoked database sessions: %v", h.revoker.org)
	}

	h.revoker.pending = true
	in.Permissions = []string{access.PermOrgRead}
	_, status, err := h.svc.UpdateRole(ctx, account(actorID), updateRoleInputFor(testOrg, customRoleID, in))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("%d/%d", testOrg, readerID)
	if !slices.Equal(h.revoker.org, []string{want}) || !status.Pending {
		t.Fatalf("shrink revoked=%v status=%+v", h.revoker.org, status)
	}
}

func TestDeleteRoleInUseIsRefused(t *testing.T) {
	h := newHarness(t)
	err := h.svc.DeleteRole(context.Background(), account(actorID), rbac.DeleteRoleInput{OrgID: testOrg, RoleID: customRoleID})
	if !errors.Is(err, rbac.ErrRoleInUse) {
		t.Fatalf("error = %v, want ErrRoleInUse", err)
	}
	var inUse access.RoleInUseError
	if !errors.As(err, &inUse) || inUse.BindingCount != 1 {
		t.Fatalf("error = %#v, want binding count 1", err)
	}
	if len(h.store.deleted) != 0 || len(h.events) != 0 {
		t.Fatalf("role deleted despite bindings")
	}
}

func TestDeleteRoleAudits(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.DeleteRole(context.Background(), account(actorID), rbac.DeleteRoleInput{OrgID: testOrg, RoleID: unboundRoleID}); err != nil {
		t.Fatalf("DeleteRole: %v", err)
	}
	if !slices.Equal(h.actions(), []string{rbac.ActionRoleDeleted}) || h.events[0].ResourceID != "107" {
		t.Fatalf("events = %+v", h.events)
	}
}

func TestForeignRolesAndBindingsAreNotFound(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	p := account(actorID)
	accesstest.AssertNotFound(t, accesstest.Err(h.svc.GetRole(ctx, p, rbac.GetRoleInput{OrgID: testOrg, RoleID: foreignRoleID})), "GetRole foreign")
	accesstest.AssertNotFound(t, accesstest.Err2(h.svc.UpdateRole(ctx, p, updateRoleInputFor(testOrg, foreignRoleID, rbac.UpdateRoleInput{Name: "X"}))), "UpdateRole foreign")
	accesstest.AssertNotFound(t, h.svc.DeleteRole(ctx, p, rbac.DeleteRoleInput{OrgID: testOrg, RoleID: foreignRoleID}), "DeleteRole foreign")
	accesstest.AssertNotFound(t, accesstest.Err(h.svc.GetPolicy(ctx, p, rbac.GetPolicyInput{OrgID: testOrg, BindingID: foreignBindingID})), "GetPolicy foreign")
	accesstest.AssertNotFound(t, accesstest.Err(h.svc.GetPolicy(ctx, p, rbac.GetPolicyInput{OrgID: testOrg, BindingID: wsBindingID})), "GetPolicy workspace binding")
	accesstest.AssertNotFound(t, revokeErr(h.svc.RevokePolicy(ctx, p, rbac.RevokePolicyInput{OrgID: testOrg, BindingID: foreignBindingID})), "RevokePolicy foreign")
	accesstest.AssertNotFound(t, revokeErr(h.svc.RevokePolicy(ctx, p, rbac.RevokePolicyInput{OrgID: testOrg, BindingID: wsBindingID})), "RevokePolicy workspace binding")
	err := h.svc.GrantPolicy(ctx, p, grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{RoleID: foreignRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID}))
	accesstest.AssertNotFound(t, err, "GrantPolicy foreign role")
	if len(h.store.bound) != 0 || len(h.store.unbound) != 0 {
		t.Fatalf("foreign records changed")
	}
}

func TestGrantPolicySubjectMustExistInOrg(t *testing.T) {
	cases := map[string]struct {
		subjectType string
		subjectID   int64
		ok          bool
	}{
		"member account":         {access.SubjectTypeAccount, readerID, true},
		"non-member account":     {access.SubjectTypeAccount, nonMemberID, false},
		"unknown account":        {access.SubjectTypeAccount, 999, false},
		"org team":               {access.SubjectTypeTeam, teamID, true},
		"foreign team":           {access.SubjectTypeTeam, foreignTeamID, false},
		"unknown team":           {access.SubjectTypeTeam, 999, false},
		"org members":            {access.SubjectTypeOrgMembers, testOrg, true},
		"foreign org members":    {access.SubjectTypeOrgMembers, otherOrg, false},
		"foreign member account": {access.SubjectTypeAccount, foreignID, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			err := h.svc.GrantPolicy(context.Background(), account(actorID), grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{RoleID: customRoleID, SubjectType: tc.subjectType, SubjectID: tc.subjectID}))
			if tc.ok {
				if err != nil {
					t.Fatalf("GrantPolicy: %v", err)
				}
				want := bindCall{roleID: customRoleID, subjectType: tc.subjectType, subjectID: tc.subjectID, resourceType: "org", resourceID: testOrg, grantedBy: actorID}
				if !slices.Equal(h.store.bound, []bindCall{want}) {
					t.Fatalf("bound = %+v", h.store.bound)
				}
				return
			}
			accesstest.AssertNotFound(t, err, "GrantPolicy")
			if len(h.store.bound) != 0 {
				t.Fatalf("bound = %+v", h.store.bound)
			}
		})
	}
}

func TestGrantPolicyValidation(t *testing.T) {
	h := newHarness(t)
	err := h.svc.GrantPolicy(context.Background(), account(actorID), grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{SubjectType: "role"}))
	var validation *rbac.ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("error = %v", err)
	}
	want := map[string]string{
		"role_id":      "Role is required.",
		"subject_type": "Choose who to assign the role to: account, team, or org_members.",
		"subject_id":   "Choose who to assign the role to.",
	}
	for field, msg := range want {
		if validation.Fields[field] != msg {
			t.Fatalf("field %s = %q, want %q", field, validation.Fields[field], msg)
		}
	}

	err = h.svc.GrantPolicy(context.Background(), account(actorID), grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{RoleID: wsRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID}))
	if !errors.As(err, &validation) || validation.Fields["role_id"] != "Role scope must match resource type." {
		t.Fatalf("workspace role error = %v", err)
	}
	if len(h.store.bound) != 0 {
		t.Fatalf("bound = %+v", h.store.bound)
	}
}

func TestPrivilegedGrantRequiresActorToHoldPermissions(t *testing.T) {
	for _, roleID := range []int64{ownerRoleID, privRoleID} {
		h := newHarness(t)
		h.policy.set(readerID, access.PermPolicyModify, access.PermOrgTransferOwnership)
		err := h.svc.GrantPolicy(context.Background(), account(readerID), grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{RoleID: roleID, SubjectType: access.SubjectTypeAccount, SubjectID: actorID}))
		var refusal *rbac.RefusalError
		if !errors.Is(err, rbac.ErrPrivilegedPolicy) || !errors.As(err, &refusal) || refusal.Role.ID != roleID {
			t.Fatalf("role %d: error = %v, want privileged refusal", roleID, err)
		}
		if len(h.store.bound) != 0 || len(h.events) != 0 {
			t.Fatalf("role %d bound despite refusal", roleID)
		}

		h.policy.set(readerID, access.PermPolicyModify, access.PermOrgDelete, access.PermOrgTransferOwnership)
		err = h.svc.GrantPolicy(context.Background(), account(readerID), grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{RoleID: roleID, SubjectType: access.SubjectTypeAccount, SubjectID: actorID}))
		if roleID == ownerRoleID && err != nil {
			t.Fatalf("role %d with privileges: %v", roleID, err)
		}
		if roleID == privRoleID {
			assertOwnerLevelRoleRefused(t, h, err)
		}
	}
}

// assertOwnerLevelRoleRefused checks the refusal of a custom role with an
// owner-level permission for a caller who holds that permission.
func assertOwnerLevelRoleRefused(t *testing.T, h *harness, err error) {
	t.Helper()
	const message = "This custom role can delete the organization or transfer its ownership, so it can no longer be assigned. Assign the built-in Owner role instead, or remove these permissions from the role first."
	var validation *rbac.ValidationError
	if !errors.As(err, &validation) || validation.Fields["role_id"] != message {
		t.Fatalf("error = %v, want a role_id validation error", err)
	}
	if len(h.store.bound) != 0 || len(h.events) != 0 {
		t.Fatalf("bound = %+v, events = %v", h.store.bound, h.actions())
	}
}

func TestGrantingOwnerLevelCustomRoleAgainHasNoEffect(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.GrantPolicy(context.Background(), account(actorID), grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{RoleID: privRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID})); err != nil {
		t.Fatal(err)
	}
	if len(h.store.bound) != 0 || len(h.events) != 0 {
		t.Fatalf("bound = %+v, events = %v", h.store.bound, h.actions())
	}
}

func TestPrivilegedRevokeRequiresActorToHoldPermissions(t *testing.T) {
	h := newHarness(t)
	h.policy.set(readerID, access.PermPolicyModify)
	_, _, err := h.svc.RevokePolicy(context.Background(), account(readerID), rbac.RevokePolicyInput{OrgID: testOrg, BindingID: privBindingID})
	var refusal *rbac.RefusalError
	if !errors.Is(err, rbac.ErrPrivilegedPolicy) || !errors.As(err, &refusal) || refusal.Binding.ID != privBindingID || refusal.Role.ID != privRoleID {
		t.Fatalf("error = %v, want privileged refusal", err)
	}
	if len(h.store.unbound) != 0 {
		t.Fatalf("unbound despite refusal")
	}
	h.policy.set(readerID, access.PermPolicyModify, access.PermOrgDelete)
	if _, _, err := h.svc.RevokePolicy(context.Background(), account(readerID), rbac.RevokePolicyInput{OrgID: testOrg, BindingID: privBindingID}); err != nil {
		t.Fatalf("RevokePolicy with privilege: %v", err)
	}
}

// Holding the permission makes no difference: only the builtin owner role can
// have it.
func TestCustomRoleCannotGainOwnerLevelPermission(t *testing.T) {
	ctx := context.Background()
	const message = `Only the built-in Owner role can include "Delete organization" or "Transfer ownership". To give someone these permissions, make them an owner.`
	calls := map[string]func(h *harness, permission string) error{
		"create": func(h *harness, permission string) error {
			return accesstest.Err(h.svc.CreateRole(ctx, account(readerID), rbac.CreateRoleInput{OrgID: testOrg, Name: "Escalated", Permissions: []string{access.PermOrgRead, permission}}))
		},
		"update": func(h *harness, permission string) error {
			return accesstest.Err2(h.svc.UpdateRole(ctx, account(readerID), updateRoleInputFor(testOrg, customRoleID, rbac.UpdateRoleInput{Name: "Custom", Permissions: []string{access.PermPolicyRead, permission}})))
		},
	}
	for name, call := range calls {
		for _, permission := range []string{access.PermOrgDelete, access.PermOrgTransferOwnership} {
			for _, held := range [][]string{{access.PermPolicyModify}, {access.PermPolicyModify, permission}} {
				t.Run(fmt.Sprint(name, "/", permission, "/holds ", len(held)), func(t *testing.T) {
					h := newHarness(t)
					h.policy.set(readerID, held...)
					var validation *rbac.ValidationError
					if err := call(h, permission); !errors.As(err, &validation) || validation.Fields["permissions"] != message {
						t.Fatalf("error = %v, want permissions validation", err)
					}
					if len(h.store.created) != 0 || len(h.store.updated) != 0 || len(h.events) != 0 ||
						!slices.Equal(h.store.roles[customRoleID].Permissions, []string{access.PermPolicyRead}) {
						t.Fatalf("role written despite refusal: created=%v updated=%v events=%v", h.store.created, h.store.updated, h.actions())
					}
				})
			}
		}
	}
}

func TestUpdateRoleKeepingPrivilegedPermissionIsNotRechecked(t *testing.T) {
	h := newHarness(t)
	h.policy.set(readerID, access.PermPolicyModify)
	in := rbac.UpdateRoleInput{Name: "Renamed", Permissions: []string{access.PermOrgDelete, access.PermOrgRead}}
	if _, _, err := h.svc.UpdateRole(context.Background(), account(readerID), updateRoleInputFor(testOrg, privRoleID, in)); err != nil {
		t.Fatalf("UpdateRole keeping org:delete: %v", err)
	}
	if !slices.Equal(h.store.updated, []int64{privRoleID}) {
		t.Fatalf("updated = %v", h.store.updated)
	}
}

func TestUpdateRoleRemovingPrivilegedPermissionRequiresActorToHoldIt(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.policy.set(readerID, access.PermPolicyModify, access.PermOrgTransferOwnership)
	in := rbac.UpdateRoleInput{Name: "Deleter", Permissions: []string{access.PermOrgRead}}
	_, _, err := h.svc.UpdateRole(ctx, account(readerID), updateRoleInputFor(testOrg, privRoleID, in))
	if !errors.Is(err, rbac.ErrPrivilegedPolicy) {
		t.Fatalf("error = %v, want ErrPrivilegedPolicy", err)
	}
	if len(h.store.updated) != 0 || !slices.Equal(h.store.roles[privRoleID].Permissions, []string{access.PermOrgDelete}) {
		t.Fatalf("role changed despite refusal: %v", h.store.roles[privRoleID].Permissions)
	}

	h.policy.set(readerID, access.PermPolicyModify, access.PermOrgDelete)
	if _, _, err := h.svc.UpdateRole(ctx, account(readerID), updateRoleInputFor(testOrg, privRoleID, in)); err != nil {
		t.Fatalf("UpdateRole holding org:delete: %v", err)
	}
}

func TestUpdateRoleValidatesScopeBeforePrivilegeCheck(t *testing.T) {
	h := newHarness(t)
	h.policy.set(readerID, access.PermPolicyModify)
	_, _, err := h.svc.UpdateRole(context.Background(), account(readerID), updateRoleInputFor(testOrg, customRoleID, rbac.UpdateRoleInput{Name: "Custom", Permissions: []string{access.PermOrgDelete, "bogus:perm"}}))
	var validation *rbac.ValidationError
	if !errors.As(err, &validation) || validation.Fields["permissions"] != "Permissions include a permission that is not valid for this scope." {
		t.Fatalf("error = %v, want permissions validation", err)
	}
	if len(h.store.updated) != 0 {
		t.Fatalf("updated = %v", h.store.updated)
	}
}

func TestUpdateRoleAudits(t *testing.T) {
	h := newHarness(t)
	if _, _, err := h.svc.UpdateRole(context.Background(), account(actorID), updateRoleInputFor(testOrg, customRoleID, rbac.UpdateRoleInput{Name: "Renamed"})); err != nil {
		t.Fatalf("UpdateRole: %v", err)
	}
	if !slices.Equal(h.actions(), []string{rbac.ActionRoleUpdated}) || h.events[0].Resource != "role" || h.events[0].ResourceID != "103" || len(h.events[0].Metadata) != 0 {
		t.Fatalf("events = %+v", h.events)
	}

	h.auditErr = errors.New("audit down")
	if _, _, err := h.svc.UpdateRole(context.Background(), account(actorID), updateRoleInputFor(testOrg, customRoleID, rbac.UpdateRoleInput{Name: "Again"})); err != nil {
		t.Fatalf("UpdateRole with failing audit: %v", err)
	}
}

func TestRevokeLastOwnerIsRefused(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	_, _, err := h.svc.RevokePolicy(ctx, account(actorID), rbac.RevokePolicyInput{OrgID: testOrg, BindingID: ownerBindingID})
	var refusal *rbac.RefusalError
	if !errors.Is(err, rbac.ErrLastOwner) || !errors.As(err, &refusal) || refusal.Binding.SubjectID != actorID {
		t.Fatalf("error = %v, want ErrLastOwner", err)
	}
	if len(h.store.unbound) != 0 || len(h.events) != 0 {
		t.Fatalf("last owner revoked")
	}

	h.store.bindings[300] = database.RoleBinding{ID: 300, OrgID: testOrg, RoleID: ownerRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID, ResourceType: "org", ResourceID: testOrg}
	if _, _, err := h.svc.RevokePolicy(ctx, account(actorID), rbac.RevokePolicyInput{OrgID: testOrg, BindingID: ownerBindingID}); err != nil {
		t.Fatalf("revoke with a second owner: %v", err)
	}
}

func TestRepeatGrantPolicyIsNotAuditedTwice(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	in := grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{RoleID: customRoleID, SubjectType: access.SubjectTypeTeam, SubjectID: teamID})
	for range 2 {
		if err := h.svc.GrantPolicy(ctx, account(actorID), in); err != nil {
			t.Fatalf("GrantPolicy: %v", err)
		}
	}
	if len(h.store.bound) != 1 || !slices.Equal(h.actions(), []string{rbac.ActionPolicyGranted}) {
		t.Fatalf("bound = %+v, events = %v", h.store.bound, h.actions())
	}
}

func TestPolicyAuditEvents(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := h.svc.GrantPolicy(ctx, account(actorID), grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{RoleID: customRoleID, SubjectType: access.SubjectTypeTeam, SubjectID: teamID})); err != nil {
		t.Fatalf("GrantPolicy: %v", err)
	}
	b, _, err := h.svc.RevokePolicy(ctx, account(actorID), rbac.RevokePolicyInput{OrgID: testOrg, BindingID: customBindingID})
	if err != nil {
		t.Fatalf("RevokePolicy: %v", err)
	}
	if b.ID != customBindingID || b.SubjectID != readerID {
		t.Fatalf("revoked binding = %+v", b)
	}
	if !slices.Equal(h.actions(), []string{rbac.ActionPolicyGranted, rbac.ActionPolicyRevoked}) {
		t.Fatalf("events = %v", h.actions())
	}
	granted := h.events[0]
	if granted.Resource != "role" || granted.ResourceID != "103" || granted.Metadata["subject_type"] != access.SubjectTypeTeam ||
		granted.Metadata["subject_id"] != "30" || granted.Metadata["resource_type"] != "org" || granted.Metadata["resource_id"] != "1" {
		t.Fatalf("granted = %+v", granted)
	}
	revoked := h.events[1]
	if revoked.Resource != "role_binding" || revoked.ResourceID != "200" || revoked.Metadata["role_id"] != "103" ||
		revoked.Metadata["subject_id"] != "7" || revoked.Actor.SubjectID == nil || *revoked.Actor.SubjectID != actorID {
		t.Fatalf("revoked = %+v", revoked)
	}
}

func TestAuditFailureDoesNotFailChange(t *testing.T) {
	h := newHarness(t)
	h.auditErr = errors.New("audit down")
	if err := h.svc.GrantPolicy(context.Background(), account(actorID), grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{RoleID: customRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID})); err != nil {
		t.Fatalf("GrantPolicy with failing audit: %v", err)
	}
	if len(h.store.bound) != 1 {
		t.Fatalf("bound = %+v", h.store.bound)
	}
}

func TestListRolesValidatesFilters(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	var validation *rbac.ValidationError
	_, err := h.svc.ListRoles(ctx, account(actorID), listRolesInputFor(testOrg, rbac.ListRolesInput{Builtin: "yes"}))
	if !errors.As(err, &validation) || validation.Fields["builtin"] != "Built-in flag must be true or false." {
		t.Fatalf("builtin error = %v", err)
	}
	_, err = h.svc.ListRoles(ctx, account(actorID), listRolesInputFor(testOrg, rbac.ListRolesInput{Scope: "team"}))
	if !errors.As(err, &validation) || validation.Fields["scope"] != "Scope must be all, org, or workspace." {
		t.Fatalf("scope error = %v", err)
	}
}

func TestListPermissionsReturnsCatalog(t *testing.T) {
	h := newHarness(t)
	catalog, err := h.svc.ListPermissions(context.Background(), account(actorID), rbac.ListPermissionsInput{OrgID: testOrg})
	if err != nil {
		t.Fatalf("ListPermissions: %v", err)
	}
	if !slices.Equal(catalog.Permissions, access.AllPermissions()) || len(catalog.ScopeMap) == 0 || len(catalog.ResourceDetails) == 0 {
		t.Fatalf("catalog = %+v", catalog)
	}
}

func TestPrivilegedPermissions(t *testing.T) {
	cases := []struct {
		name string
		role database.Role
		want []string
	}{
		{"builtin owner", database.Role{Name: access.BuiltinOrgOwnerRole, IsBuiltin: true, ScopeType: "org"}, []string{access.PermOrgDelete, access.PermOrgTransferOwnership}},
		{"custom transfer", database.Role{Name: "Transfer", ScopeType: "org", Permissions: []string{access.PermOrgRead, access.PermOrgTransferOwnership}}, []string{access.PermOrgTransferOwnership}},
		{"builtin admin", database.Role{Name: access.BuiltinOrgAdminRole, IsBuiltin: true, ScopeType: "org"}, []string{}},
		{"custom named owner", database.Role{Name: access.BuiltinOrgOwnerRole, ScopeType: "org"}, []string{}},
	}
	for _, tc := range cases {
		if got := rbac.PrivilegedPermissions(tc.role); !slices.Equal(got, tc.want) {
			t.Errorf("%s: PrivilegedPermissions = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestGrantPolicySubjectRemovedBeforeBindIsNotFound(t *testing.T) {
	h := newHarness(t)
	h.store.beforeGrant = func() { delete(h.store.members, readerID) }
	err := h.svc.GrantPolicy(context.Background(), account(actorID), grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{RoleID: adminRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID}))
	accesstest.AssertNotFound(t, err, "GrantPolicy")
	if len(h.store.bound) != 0 || len(h.events) != 0 {
		t.Fatalf("bound = %+v, events = %v", h.store.bound, h.actions())
	}
}

func TestGrantPolicyRoleChangedBeforeBindConflicts(t *testing.T) {
	h := newHarness(t)
	h.store.beforeGrant = func() {
		role := h.store.roles[customRoleID]
		role.Permissions = append(slices.Clone(role.Permissions), access.PermOrgDelete)
		h.store.roles[customRoleID] = role
	}
	err := h.svc.GrantPolicy(context.Background(), account(actorID), grantPolicyInputFor(testOrg, rbac.GrantPolicyInput{RoleID: customRoleID, SubjectType: access.SubjectTypeAccount, SubjectID: readerID}))
	if !errors.Is(err, rbac.ErrRoleChanged) {
		t.Fatalf("error = %v, want ErrRoleChanged", err)
	}
	if len(h.store.bound) != 0 || len(h.events) != 0 {
		t.Fatalf("bound = %+v, events = %v", h.store.bound, h.actions())
	}
}
