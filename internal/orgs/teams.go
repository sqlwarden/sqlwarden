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

// Team is an organization team as the service returns it.
type Team = database.Team

// TeamMember is a team member with its account details.
type TeamMember = database.TeamMemberListItem

// ListTeamsParams filters and pages a team list.
type ListTeamsParams = database.ListTeamsParams

// ListTeamMembersParams filters and pages a team member list.
type ListTeamMembersParams = database.ListTeamMembersParams

// ListTeamsInput selects a page of an organization's teams.
type ListTeamsInput struct {
	OrgID  int64
	Params ListTeamsParams
}

// ListTeams returns a page of the organization's teams. params.OrgID is set
// from orgID.
func (s *Service) ListTeams(ctx context.Context, p access.Principal, in ListTeamsInput) (pagination.Page[Team], error) {
	orgID := in.OrgID
	params := in.Params

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgRead); err != nil {
		return pagination.Page[Team]{}, err
	}
	params.OrgID = orgID
	return s.teams.ListTeamsPage(ctx, params)
}

// CreateTeamInput describes a new team.
type CreateTeamInput struct {
	OrgID int64
	Slug  string
	Name  string
}

// CreateTeam creates a team in the organization. Slugs are unique within an
// organization.
func (s *Service) CreateTeam(ctx context.Context, p access.Principal, in CreateTeamInput) (Team, error) {
	orgID := in.OrgID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return Team{}, err
	}
	fields := map[string]string{}
	if in.Name == "" {
		addField(fields, "name", "Name is required.")
	}
	if in.Slug == "" {
		addField(fields, "slug", "Slug is required.")
	} else if !ValidSlug(in.Slug) {
		addField(fields, "slug", "Slug may only contain lowercase letters, numbers, and hyphens.")
	}
	if len(fields) != 0 {
		return Team{}, &ValidationError{Fields: fields}
	}

	team, err := s.teams.InsertTeam(ctx, orgID, in.Slug, in.Name)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return Team{}, &ValidationError{Fields: map[string]string{"slug": "A team with this slug already exists in this organization."}}
		}
		return Team{}, err
	}
	return team, nil
}

// GetTeamInput names a team of an organization by slug.
type GetTeamInput struct {
	OrgID int64
	Slug  string
}

// GetTeam returns the organization's team with slug. A team of another
// organization is reported as ErrNotFound.
func (s *Service) GetTeam(ctx context.Context, p access.Principal, in GetTeamInput) (Team, error) {
	orgID := in.OrgID
	slug := in.Slug

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgRead); err != nil {
		return Team{}, err
	}
	return s.loadTeam(ctx, orgID, slug)
}

// UpdateTeamInput mirrors the update request. Slug and OrgID are immutable;
// supplying either is a validation failure.
type UpdateTeamInput struct {
	OrganizationID int64
	TeamSlug       string
	Name           string
	Slug           *string
	OrgID          *int64
}

// UpdateTeam renames the team and returns it as saved. The team is nil when the
// principal may update teams but not read them.
func (s *Service) UpdateTeam(ctx context.Context, p access.Principal, in UpdateTeamInput) (*Team, error) {
	orgID := in.OrganizationID
	slug := in.TeamSlug

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return nil, err
	}
	fields := map[string]string{}
	if in.Name == "" {
		addField(fields, "name", "Name is required.")
	}
	if in.Slug != nil {
		addField(fields, "slug", "Slug is immutable.")
	}
	if in.OrgID != nil {
		addField(fields, "org_id", "Organization is immutable.")
	}
	if len(fields) != 0 {
		return nil, &ValidationError{Fields: fields}
	}

	team, err := s.loadTeam(ctx, orgID, slug)
	if err != nil {
		return nil, err
	}
	readable := s.requirer.Can(ctx, p, orgID, "org", "org", orgID, access.PermOrgRead)
	updated, found, err := s.teams.UpdateTeam(ctx, team.ID, orgID, in.Name)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNotFound
	}
	if !readable {
		return nil, nil
	}
	return &updated, nil
}

// DeleteTeamInput names a team to delete with the access it grants.
type DeleteTeamInput struct {
	OrgID int64
	Slug  string
}

// DeleteTeam deletes the team together with the role bindings granted to it,
// and closes the database sessions its members hold in the organization. The
// returned status reports that revocation. Deleting a team whose roles grant
// owner-level permissions requires the caller to hold each of them and is
// refused with ErrPrivilegedPolicy otherwise.
func (s *Service) DeleteTeam(ctx context.Context, p access.Principal, in DeleteTeamInput) (Team, revocation.Status, error) {
	orgID := in.OrgID
	slug := in.Slug

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return Team{}, revocation.Status{}, err
	}
	team, err := s.loadTeam(ctx, orgID, slug)
	if err != nil {
		return Team{}, revocation.Status{}, err
	}
	members, err := s.teams.ListTeamMemberAccountIDs(ctx, team.ID)
	if err != nil {
		return Team{}, revocation.Status{}, err
	}
	if err := s.teams.DeleteTeam(ctx, team.ID, orgID, rbac.PrivilegedActor(ctx, s.requirer, p, orgID)); err != nil {
		return Team{}, revocation.Status{}, s.removalError(ctx, p, orgID, err)
	}
	s.invalidateOrgPolicy(orgID)
	targets := make([]revocation.Target, 0, len(members))
	for _, accountID := range members {
		s.invalidatePrincipals(orgID, accountID)
		targets = append(targets, revocation.OrgAccount(orgID, accountID))
	}
	status := revocation.Revoke(ctx, s.revoker, s.logger, targets...)
	return team, status, nil
}

// ListTeamMembersInput selects a page of a team's members.
type ListTeamMembersInput struct {
	OrgID  int64
	Slug   string
	Params ListTeamMembersParams
}

// ListTeamMembers returns a page of the team's members. params.TeamID is set
// from the resolved team.
func (s *Service) ListTeamMembers(ctx context.Context, p access.Principal, in ListTeamMembersInput) (pagination.Page[TeamMember], error) {
	orgID := in.OrgID
	slug := in.Slug
	params := in.Params

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgRead); err != nil {
		return pagination.Page[TeamMember]{}, err
	}
	team, err := s.loadTeam(ctx, orgID, slug)
	if err != nil {
		return pagination.Page[TeamMember]{}, err
	}
	params.TeamID = team.ID
	return s.teams.ListTeamMembersPage(ctx, params)
}

// AddTeamMemberInput names an organization member to add to a team.
type AddTeamMemberInput struct {
	OrgID     int64
	Slug      string
	AccountID int64
}

// AddTeamMember adds an organization member to the team. Accounts outside the
// organization are reported as ErrNotFound; adding an existing member
// succeeds without effect. Nobody can be added to a team with a custom role that
// grants owner-level permissions, because that would give them to someone new.
func (s *Service) AddTeamMember(ctx context.Context, p access.Principal, in AddTeamMemberInput) (Team, error) {
	orgID := in.OrgID
	slug := in.Slug
	accountID := in.AccountID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return Team{}, err
	}
	if accountID <= 0 {
		return Team{}, &ValidationError{Fields: map[string]string{"account_id": "Account is required."}}
	}
	team, err := s.loadTeam(ctx, orgID, slug)
	if err != nil {
		return Team{}, err
	}
	if err := s.requireMember(ctx, orgID, accountID); err != nil {
		return Team{}, err
	}
	if err := s.teams.AddTeamMember(ctx, team.ID, accountID); err != nil {
		switch {
		case database.IsUniqueViolation(err):
			return team, nil
		case errors.Is(err, database.ErrOwnerLevelCustomRole):
			return Team{}, &ValidationError{Fields: map[string]string{"account_id": "This team has a custom role that can delete the organization or transfer its ownership, so nobody can be added to it. Revoke that role assignment, or remove these permissions from the role first."}}
		case database.IsForeignKeyViolation(err):
			return Team{}, ErrNotFound
		default:
			return Team{}, err
		}
	}
	s.invalidatePrincipals(orgID, accountID)
	s.emit(ctx, p, orgID, ActionTeamMemberAdded, "team", team.ID, map[string]string{"account_id": strconv.FormatInt(accountID, 10)})
	return team, nil
}

// RemoveTeamMemberInput names an account to remove from a team.
type RemoveTeamMemberInput struct {
	OrgID     int64
	Slug      string
	AccountID int64
}

// RemoveTeamMember removes the account from the team and closes its database
// sessions wherever the team grants access: the whole organization when the
// team holds an organization binding, else every workspace it is attached to
// or holds a binding in. It returns the team, the number of those workspaces
// (0 for the whole organization), and the outcome of the session revocation.
// Removing someone else from a team whose roles grant owner-level permissions
// requires the caller to hold each of them and is refused with
// ErrPrivilegedPolicy otherwise.
func (s *Service) RemoveTeamMember(ctx context.Context, p access.Principal, in RemoveTeamMemberInput) (Team, int, revocation.Status, error) {
	orgID := in.OrgID
	slug := in.Slug
	accountID := in.AccountID

	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return Team{}, 0, revocation.Status{}, err
	}
	team, err := s.loadTeam(ctx, orgID, slug)
	if err != nil {
		return Team{}, 0, revocation.Status{}, err
	}
	removed, err := s.teams.RemoveTeamMember(ctx, orgID, team.ID, accountID, rbac.PrivilegedActor(ctx, s.requirer, p, orgID))
	if err != nil {
		return Team{}, 0, revocation.Status{}, s.removalError(ctx, p, orgID, err)
	}
	scope, err := s.teams.GetTeamAccessScope(ctx, orgID, team.ID)
	if err != nil {
		return Team{}, 0, revocation.Status{}, err
	}
	var targets []revocation.Target
	affected := 0
	if scope.OrgWide {
		targets = append(targets, revocation.OrgAccount(orgID, accountID))
	} else {
		affected = len(scope.WorkspaceIDs)
		for _, workspaceID := range scope.WorkspaceIDs {
			targets = append(targets, revocation.WorkspaceAccount(workspaceID, accountID))
		}
	}
	// Dropped first: closing the sessions can take a while, in which the account
	// could otherwise connect again on the cached access.
	s.invalidatePrincipals(orgID, accountID)
	status := revocation.Revoke(ctx, s.revoker, s.logger, targets...)
	if removed {
		s.emit(ctx, p, orgID, ActionTeamMemberRemoved, "team", team.ID, map[string]string{"account_id": strconv.FormatInt(accountID, 10)})
	}
	return team, affected, status, nil
}

func (s *Service) loadTeam(ctx context.Context, orgID int64, slug string) (Team, error) {
	team, found, err := s.teams.GetTeam(ctx, orgID, slug)
	if err != nil {
		return Team{}, err
	}
	if !found {
		return Team{}, ErrNotFound
	}
	return team, nil
}
