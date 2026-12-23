package orgs

import (
	"context"
	"errors"
	"strconv"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/pagination"
	"github.com/sqlwarden/internal/rbac"
	"github.com/sqlwarden/internal/revocation"
)

// Member is an organization member with the builtin role it holds.
type Member = database.OrgMemberListItem

// ListMembersParams filters and pages a member list.
type ListMembersParams = database.ListOrgMembersParams

// MemberRemovalReason is recorded on access revoked by a membership removal.
const MemberRemovalReason = "org_membership_removed"

// ValidMemberRole reports whether role names one of the builtin organization
// roles a member can be assigned.
func ValidMemberRole(role string) bool {
	switch role {
	case access.BuiltinOrgOwnerRole, access.BuiltinOrgAdminRole, access.BuiltinOrgMemberRole:
		return true
	default:
		return false
	}
}

// ListMembersInput selects a page of an organization's members.
type ListMembersInput struct {
	OrgID  int64
	Params ListMembersParams
}

// ListMembers returns a page of the organization's members. params.OrgID is
// set from orgID.
func (s *Service) ListMembers(ctx context.Context, p access.Principal, in ListMembersInput) (pagination.Page[Member], error) {
	orgID := in.OrgID
	params := in.Params

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgRead); err != nil {
		return pagination.Page[Member]{}, err
	}
	if params.Role != "" && !ValidMemberRole(params.Role) {
		return pagination.Page[Member]{}, &ValidationError{Fields: map[string]string{"role": "Role must be Owner, Administrator, or Baseline Access."}}
	}
	params.OrgID = orgID
	return s.store.ListOrgMembersPage(ctx, params)
}

// GetMemberInput names a member of an organization.
type GetMemberInput struct {
	OrgID     int64
	AccountID int64
}

// GetMember returns one member. An account outside the organization is
// reported as ErrNotFound.
func (s *Service) GetMember(ctx context.Context, p access.Principal, in GetMemberInput) (Member, error) {
	orgID := in.OrgID
	accountID := in.AccountID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgRead); err != nil {
		return Member{}, err
	}
	member, found, err := s.store.GetOrgMember(ctx, orgID, accountID)
	if err != nil {
		return Member{}, err
	}
	if !found {
		return Member{}, ErrNotFound
	}
	return member, nil
}

// ListMemberTeamsInput selects a page of the teams a member belongs to.
type ListMemberTeamsInput struct {
	OrgID     int64
	AccountID int64
	Params    ListTeamsParams
}

// ListMemberTeams returns a page of the organization teams the member
// belongs to. params.OrgID is set from orgID.
func (s *Service) ListMemberTeams(ctx context.Context, p access.Principal, in ListMemberTeamsInput) (pagination.Page[Team], error) {
	orgID := in.OrgID
	accountID := in.AccountID
	params := in.Params

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgRead); err != nil {
		return pagination.Page[Team]{}, err
	}
	if err := s.requireMember(ctx, orgID, accountID); err != nil {
		return pagination.Page[Team]{}, err
	}
	params.OrgID = orgID
	return s.store.ListAccountTeamsPage(ctx, params, accountID)
}

// RemoveMemberInput names a member to remove from an organization with all its
// access.
type RemoveMemberInput struct {
	OrgID     int64
	AccountID int64
}

// RemoveMember removes the account from the organization, revokes the access
// it held there, and closes its database sessions. Removing an account that is
// not a member succeeds without effect. The last owner cannot be removed.
// Removing someone else who holds owner-level permissions requires the caller
// to hold each of them and is refused with ErrPrivilegedPolicy otherwise.
func (s *Service) RemoveMember(ctx context.Context, p access.Principal, in RemoveMemberInput) (revocation.Status, error) {
	orgID := in.OrgID
	accountID := in.AccountID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return revocation.Status{}, err
	}
	if err := s.store.RemoveOrgMemberAccess(ctx, orgID, accountID, s.accessActor(ctx, p, orgID), MemberRemovalReason); err != nil {
		return revocation.Status{}, s.removalError(ctx, p, orgID, err)
	}
	// Dropped first: closing the sessions can take a while, in which the account
	// could otherwise connect again on the cached access.
	s.invalidateOrgPolicy(orgID)
	s.invalidatePrincipals(orgID, accountID)
	status := revocation.Revoke(ctx, s.revoker, s.logger, revocation.OrgAccount(orgID, accountID))
	s.emit(ctx, p, orgID, ActionMemberRemoved, "account", accountID, nil)
	return status, nil
}

// UpdateMemberRoleInput sets the builtin organization role of a member.
type UpdateMemberRoleInput struct {
	OrgID     int64
	AccountID int64
	Role      string
}

// MemberRoleUpdate is the outcome of UpdateMemberRole. Member is the member as
// saved, or nil when the principal may not read members. Revocation reports the
// database sessions of a member who lost permissions.
type MemberRoleUpdate struct {
	Member     *Member
	Revocation revocation.Status
}

// UpdateMemberRole replaces the member's builtin organization role with role.
// The caller must be able to transfer ownership, and granting a role with
// owner-level permissions requires the caller to hold each of them. The last
// owner cannot be demoted.
//
// Database sessions of a member who loses permissions are closed.
func (s *Service) UpdateMemberRole(ctx context.Context, p access.Principal, in UpdateMemberRoleInput) (MemberRoleUpdate, error) {
	orgID := in.OrgID
	accountID := in.AccountID
	role := in.Role

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgTransferOwnership); err != nil {
		return MemberRoleUpdate{}, err
	}
	if err := validateMemberRole(role); err != nil {
		return MemberRoleUpdate{}, err
	}

	roles, err := s.store.ListOrgRoles(ctx, orgID)
	if err != nil {
		return MemberRoleUpdate{}, err
	}
	targetID, replaced := builtinRoleIDs(roles, role)
	if targetID == 0 {
		return MemberRoleUpdate{}, ErrNotFound
	}
	target, found, err := s.store.GetRole(ctx, targetID, orgID)
	if err != nil {
		return MemberRoleUpdate{}, err
	}
	if !found {
		return MemberRoleUpdate{}, ErrNotFound
	}
	for _, permission := range rbac.PrivilegedPermissions(target) {
		if err := s.requirer.Authorize(ctx, p, orgID, "org", "org", orgID, permission); err != nil {
			return MemberRoleUpdate{}, err
		}
	}
	member, found, err := s.store.GetOrgMember(ctx, orgID, accountID)
	if err != nil {
		return MemberRoleUpdate{}, err
	}
	if !found {
		return MemberRoleUpdate{}, ErrNotFound
	}
	losesAccess, err := s.losesPermissions(ctx, orgID, roles, member.Role, target)
	if err != nil {
		return MemberRoleUpdate{}, err
	}

	saved, err := s.store.ReplaceOrgMemberBuiltinRole(ctx, orgID, accountID, target.ID, replaced, p.Subject.ID)
	if errors.Is(err, database.ErrNotOrgMember) {
		return MemberRoleUpdate{}, ErrNotFound
	}
	if err != nil {
		return MemberRoleUpdate{}, lastOwnerError(err)
	}
	s.invalidateOrgPolicy(orgID)
	s.invalidatePrincipals(orgID, accountID)
	var update MemberRoleUpdate
	if losesAccess {
		update.Revocation = revocation.Revoke(ctx, s.revoker, s.logger, revocation.OrgAccount(orgID, accountID))
	}
	s.emit(ctx, p, orgID, ActionMemberRoleChanged, "account", accountID, map[string]string{"role_id": strconv.FormatInt(target.ID, 10)})
	// Checked after the change, which may be to the caller's own role.
	if s.requirer.Can(ctx, p, orgID, "org", "org", orgID, access.PermOrgRead) {
		update.Member = &saved
	}
	return update, nil
}

func validateMemberRole(role string) error {
	fields := map[string]string{}
	if role == "" {
		addField(fields, "role", "Role is required.")
	}
	if !ValidMemberRole(role) {
		addField(fields, "role", "Role must be Owner, Administrator, or Baseline Access.")
	}
	if len(fields) != 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

// builtinRoleIDs returns the ID of the builtin member role with the given name,
// or 0, and the IDs of all builtin member roles that an assignment replaces.
func builtinRoleIDs(roles []database.Role, name string) (int64, []int64) {
	var targetID int64
	var replaced []int64
	for _, r := range roles {
		if !r.IsBuiltin || !ValidMemberRole(r.Name) {
			continue
		}
		replaced = append(replaced, r.ID)
		if r.Name == name && targetID == 0 {
			targetID = r.ID
		}
	}
	return targetID, replaced
}

// losesPermissions reports whether moving a member from the builtin role
// currentRole to target removes a permission. An unknown current role counts as
// a loss.
func (s *Service) losesPermissions(ctx context.Context, orgID int64, roles []database.Role, currentRole string, target database.Role) (bool, error) {
	losesAccess := true
	for _, r := range roles {
		if !r.IsBuiltin || r.Name != currentRole {
			continue
		}
		current, ok, err := s.store.GetRole(ctx, r.ID, orgID)
		if err != nil {
			return false, err
		}
		if ok {
			losesAccess = !containsAll(target.Permissions, current.Permissions)
		}
	}
	return losesAccess, nil
}

func containsAll(have, want []string) bool {
	set := make(map[string]bool, len(have))
	for _, p := range have {
		set[p] = true
	}
	for _, p := range want {
		if !set[p] {
			return false
		}
	}
	return true
}

func (s *Service) requireMember(ctx context.Context, orgID, accountID int64) error {
	ok, err := s.store.IsOrgMember(ctx, orgID, accountID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// accessActor returns the caller with the owner-level permissions it holds. The
// store decides under its lock whether the change needs one, so nothing is
// recorded as a denial here.
func (s *Service) accessActor(ctx context.Context, p access.Principal, orgID int64) database.AccessActor {
	actor := database.AccessActor{AccountID: p.Subject.ID}
	for _, permission := range rbac.PrivilegedPermissions(database.Role{Permissions: access.AllPermissions()}) {
		if s.requirer.Can(ctx, p, orgID, "org", "org", orgID, permission) {
			actor.Privileged = append(actor.Privileged, permission)
		}
	}
	return actor
}

// removalError reports the store's refusals as ErrLastOwner and
// ErrPrivilegedPolicy, and records the latter as a denial.
func (s *Service) removalError(ctx context.Context, p access.Principal, orgID int64, err error) error {
	var refusal *database.PrivilegedRemovalError
	if !errors.As(err, &refusal) {
		return lastOwnerError(err)
	}
	// The caller may have lost the permission a moment ago, so the denial is
	// decided on current access and not on what is cached.
	s.invalidateOrgPolicy(orgID)
	s.invalidatePrincipals(orgID, p.Subject.ID)
	for _, permission := range refusal.Missing {
		if s.requirer.Authorize(ctx, p, orgID, "org", "org", orgID, permission) != nil {
			break
		}
	}
	return ErrPrivilegedPolicy
}

// lastOwnerError reports the store's last-owner refusal as ErrLastOwner.
func lastOwnerError(err error) error {
	if errors.Is(err, database.ErrLastOrgOwner) {
		return ErrLastOwner
	}
	return err
}
