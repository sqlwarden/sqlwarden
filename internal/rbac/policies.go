package rbac

import (
	"context"
	"errors"
	"strconv"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/pagination"
	"github.com/sqlwarden/internal/revocation"
)

// PolicyItem is a role binding as lists and lookups return it.
type PolicyItem = database.WorkspacePolicyListItem

// Binding is a stored role binding.
type Binding = database.RoleBinding

// ListPoliciesParams filters and pages a list of organization role bindings.
type ListPoliciesParams = database.ListOrgPoliciesParams

// ListWorkspacePoliciesParams filters and pages a list of workspace role bindings.
type ListWorkspacePoliciesParams = database.ListWorkspacePoliciesParams

// PrivilegedPermissions returns the owner-level permissions role grants.
// Only an actor who already holds each of them may grant or revoke the role,
// or remove them from a custom role.
func PrivilegedPermissions(role Role) []string {
	return role.PrivilegedPermissions()
}

// ValidSubjectType reports whether subjectType can be the subject of an
// organization role binding.
func ValidSubjectType(subjectType string) bool {
	switch subjectType {
	case access.SubjectTypeAccount, access.SubjectTypeTeam, access.SubjectTypeOrgMembers:
		return true
	default:
		return false
	}
}

// ListPoliciesInput selects a page of an organization's own role bindings.
type ListPoliciesInput struct {
	OrgID  int64
	Params ListPoliciesParams
}

// ListPolicies returns a page of the organization-level role bindings.
// params.OrgID is set from orgID.
func (s *Service) ListPolicies(ctx context.Context, p access.Principal, in ListPoliciesInput) (pagination.Page[PolicyItem], error) {
	orgID := in.OrgID
	params := in.Params

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermPolicyRead); err != nil {
		return pagination.Page[PolicyItem]{}, err
	}
	params.OrgID = orgID
	return s.store.ListOrgPoliciesPage(ctx, params)
}

// GetPolicyInput names a role binding on an organization.
type GetPolicyInput struct {
	OrgID     int64
	BindingID int64
}

// GetPolicy returns one organization-level binding. Bindings on workspaces and
// the resources inside them are reported as ErrNotFound.
func (s *Service) GetPolicy(ctx context.Context, p access.Principal, in GetPolicyInput) (PolicyItem, error) {
	orgID := in.OrgID
	bindingID := in.BindingID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermPolicyRead); err != nil {
		return PolicyItem{}, err
	}
	binding, err := s.loadOrgBinding(ctx, orgID, bindingID)
	if err != nil {
		return PolicyItem{}, err
	}
	return s.store.GetPolicyBindingItem(ctx, orgID, binding)
}

// GrantPolicyInput binds an organization role to a subject.
type GrantPolicyInput struct {
	OrgID       int64
	RoleID      int64
	SubjectType string
	SubjectID   int64
}

// GrantPolicy binds an organization role to a subject on the organization.
// The subject must belong to the organization, and granting a role with
// owner-level permissions requires the caller to hold each of them. A custom
// role with such a permission can no longer be granted. Granting an existing
// binding again succeeds without effect.
func (s *Service) GrantPolicy(ctx context.Context, p access.Principal, in GrantPolicyInput) error {
	orgID := in.OrgID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermPolicyModify); err != nil {
		return err
	}
	fields := map[string]string{}
	if in.RoleID <= 0 {
		addField(fields, "role_id", "Role is required.")
	}
	if !ValidSubjectType(in.SubjectType) {
		addField(fields, "subject_type", "Choose who to assign the role to: account, team, or org_members.")
	}
	if in.SubjectID <= 0 {
		addField(fields, "subject_id", "Choose who to assign the role to.")
	}
	if len(fields) != 0 {
		return &ValidationError{Fields: fields}
	}

	exists, err := s.subjectExists(ctx, orgID, in.SubjectType, in.SubjectID)
	if err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	role, err := s.loadRole(ctx, orgID, in.RoleID)
	if err != nil {
		return err
	}
	if role.ScopeType != "org" || role.WorkspaceID != nil {
		return &ValidationError{Fields: map[string]string{"role_id": "Role scope must match resource type."}}
	}
	if !s.holdsPrivileged(ctx, p, orgID, role) {
		return &RefusalError{Err: ErrPrivilegedPolicy, Role: role}
	}
	created, err := s.grantRole(ctx, database.RoleGrant{
		OrgID:        orgID,
		RoleID:       role.ID,
		SubjectType:  in.SubjectType,
		SubjectID:    in.SubjectID,
		ResourceType: "org",
		ResourceID:   orgID,
		GrantedBy:    p.Subject.ID,
		Privileged:   PrivilegedPermissions(role),
	})
	if DenyPrivileged(ctx, s.requirer, p, orgID, err) {
		return &RefusalError{Err: ErrPrivilegedPolicy, Role: role}
	}
	if err != nil {
		return err
	}
	if !created {
		return nil
	}
	s.emit(ctx, p, orgID, ActionPolicyGranted, "role", role.ID, map[string]string{
		"subject_type":  in.SubjectType,
		"subject_id":    strconv.FormatInt(in.SubjectID, 10),
		"resource_type": "org",
		"resource_id":   strconv.FormatInt(orgID, 10),
	})
	return nil
}

// RevokePolicyInput names a role binding on an organization to remove.
type RevokePolicyInput struct {
	OrgID     int64
	BindingID int64
}

// RevokePolicy removes an organization-level binding and returns it. Revoking
// a role with owner-level permissions requires the caller to hold each of
// them, and the organization's last owner binding cannot be revoked. The
// database sessions the binding may have allowed are closed.
func (s *Service) RevokePolicy(ctx context.Context, p access.Principal, in RevokePolicyInput) (Binding, revocation.Status, error) {
	orgID := in.OrgID
	bindingID := in.BindingID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermPolicyModify); err != nil {
		return Binding{}, revocation.Status{}, err
	}
	binding, err := s.loadOrgBinding(ctx, orgID, bindingID)
	if err != nil {
		return Binding{}, revocation.Status{}, err
	}
	role, err := s.loadRole(ctx, orgID, binding.RoleID)
	if err != nil {
		return Binding{}, revocation.Status{}, err
	}
	if !s.holdsPrivileged(ctx, p, orgID, role) {
		return Binding{}, revocation.Status{}, &RefusalError{Err: ErrPrivilegedPolicy, Role: role, Binding: binding}
	}
	if err := s.store.UnbindRole(ctx, binding.ID, orgID, PrivilegedActor(ctx, s.requirer, p, orgID)); err != nil {
		if errors.Is(err, database.ErrLastOrgOwner) {
			return Binding{}, revocation.Status{}, &RefusalError{Err: ErrLastOwner, Role: role, Binding: binding}
		}
		if DenyPrivileged(ctx, s.requirer, p, orgID, err) {
			return Binding{}, revocation.Status{}, &RefusalError{Err: ErrPrivilegedPolicy, Role: role, Binding: binding}
		}
		return Binding{}, revocation.Status{}, err
	}
	s.emit(ctx, p, orgID, ActionPolicyRevoked, "role_binding", binding.ID, map[string]string{
		"role_id":       strconv.FormatInt(binding.RoleID, 10),
		"subject_type":  binding.SubjectType,
		"subject_id":    strconv.FormatInt(binding.SubjectID, 10),
		"resource_type": binding.ResourceType,
		"resource_id":   strconv.FormatInt(binding.ResourceID, 10),
	})
	status := s.revokeBindingSessions(ctx, orgID, 0, binding)
	return binding, status, nil
}

// grantRole writes a binding whose subject, resource, and role the caller
// has validated and the grantor was authorized for. The store repeats those
// checks under lock, so a removal that commits after the caller's checks is
// reported as ErrNotFound and a role whose owner-level permissions changed as
// ErrRoleChanged. A custom role with owner-level permissions is a validation
// error, unless the subject already has it.
func (s *Service) grantRole(ctx context.Context, g database.RoleGrant) (bool, error) {
	created, err := s.store.GrantRole(ctx, g)
	if errors.Is(err, database.ErrGrantTargetNotFound) {
		return false, ErrNotFound
	}
	if errors.Is(err, database.ErrOwnerLevelCustomRole) {
		return false, &ValidationError{Fields: map[string]string{"role_id": ownerLevelRoleMessage}}
	}
	return created, err
}

// loadOrgBinding returns a binding on the organization itself.
func (s *Service) loadOrgBinding(ctx context.Context, orgID, bindingID int64) (Binding, error) {
	binding, found, err := s.store.GetRoleBinding(ctx, bindingID, orgID)
	if err != nil {
		return Binding{}, err
	}
	if !found || binding.ResourceType != "org" || binding.ResourceID != orgID {
		return Binding{}, ErrNotFound
	}
	return binding, nil
}

func (s *Service) holdsPrivileged(ctx context.Context, p access.Principal, orgID int64, role Role) bool {
	return s.holdsOrgPermissions(ctx, p, orgID, PrivilegedPermissions(role))
}

// holdsPrivilegedChange reports whether the actor holds every owner-level
// permission that replacing role's permissions with permissions would remove.
// Owner-level permissions the role keeps are not checked again.
func (s *Service) holdsPrivilegedChange(ctx context.Context, p access.Principal, orgID int64, role Role, permissions []string) bool {
	return s.holdsOrgPermissions(ctx, p, orgID, database.PrivilegedRoleChange(role.Permissions, permissions))
}

func (s *Service) holdsOrgPermissions(ctx context.Context, p access.Principal, orgID int64, permissions []string) bool {
	for _, permission := range permissions {
		if s.requirer.Authorize(ctx, p, orgID, "org", "org", orgID, permission) != nil {
			return false
		}
	}
	return true
}

// subjectExists reports whether the subject belongs to the organization.
func (s *Service) subjectExists(ctx context.Context, orgID int64, subjectType string, subjectID int64) (bool, error) {
	switch subjectType {
	case access.SubjectTypeAccount:
		_, found, err := s.store.GetAccount(ctx, subjectID)
		if err != nil || !found {
			return false, err
		}
		return s.store.IsOrgMember(ctx, orgID, subjectID)
	case access.SubjectTypeTeam:
		team, found, err := s.store.GetTeamByID(ctx, subjectID)
		if err != nil || !found {
			return false, err
		}
		return team.OrgID == orgID, nil
	case access.SubjectTypeOrgMembers:
		return subjectID == orgID, nil
	default:
		return false, nil
	}
}
