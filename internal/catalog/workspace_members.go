package catalog

import (
	"context"
	"errors"
	"strconv"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/pagination"
	"github.com/sqlwarden/internal/revocation"
)

type (
	// WorkspaceMember is a direct member of a workspace as the service returns
	// it.
	WorkspaceMember = database.WorkspaceMemberListItem
	// WorkspaceEffectiveMember is a direct or team member of a workspace with
	// the sources of the membership.
	WorkspaceEffectiveMember = database.WorkspaceEffectiveMemberListItem
	// WorkspaceTeam is a team of a workspace as the service returns it.
	WorkspaceTeam = database.WorkspaceTeamListItem

	// ListWorkspaceMembersParams filters and pages a workspace member list.
	ListWorkspaceMembersParams = database.ListWorkspaceMembersParams
	// ListWorkspaceTeamsParams filters and pages a workspace team list.
	ListWorkspaceTeamsParams = database.ListWorkspaceTeamsParams
)

// ListWorkspaceMembersInput selects a page of the direct members of a
// workspace.
type ListWorkspaceMembersInput struct {
	OrgID       int64
	WorkspaceID int64
	Params      ListWorkspaceMembersParams
}

// ListWorkspaceMembers returns a page of the workspace's direct members.
// params.WorkspaceID is set from workspaceID.
func (s *Service) ListWorkspaceMembers(ctx context.Context, p access.Principal, in ListWorkspaceMembersInput) (pagination.Page[WorkspaceMember], error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID
	params := in.Params

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, access.PermPolicyRead); err != nil {
		return pagination.Page[WorkspaceMember]{}, err
	}
	params.WorkspaceID = workspaceID
	return s.deps.Workspaces.ListWorkspaceMembersPage(ctx, params)
}

// ListWorkspaceEffectiveMembersInput selects a page of the direct and team
// members of a workspace.
type ListWorkspaceEffectiveMembersInput struct {
	OrgID       int64
	WorkspaceID int64
	Params      ListWorkspaceMembersParams
}

// ListWorkspaceEffectiveMembers returns a page of the accounts that belong to
// the workspace directly or through a workspace team. params.WorkspaceID is
// set from workspaceID.
func (s *Service) ListWorkspaceEffectiveMembers(ctx context.Context, p access.Principal, in ListWorkspaceEffectiveMembersInput) (pagination.Page[WorkspaceEffectiveMember], error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID
	params := in.Params

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, access.PermPolicyRead); err != nil {
		return pagination.Page[WorkspaceEffectiveMember]{}, err
	}
	params.WorkspaceID = workspaceID
	return s.deps.Workspaces.ListWorkspaceEffectiveMembersPage(ctx, orgID, params)
}

// AddWorkspaceMemberInput names an organization member to add to a workspace.
type AddWorkspaceMemberInput struct {
	OrgID       int64
	WorkspaceID int64
	AccountID   int64
}

// AddWorkspaceMember adds an organization member to the workspace. Accounts
// outside the organization are reported as ErrNotFound.
func (s *Service) AddWorkspaceMember(ctx context.Context, p access.Principal, in AddWorkspaceMemberInput) error {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID
	accountID := in.AccountID

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, access.PermPolicyModify); err != nil {
		return err
	}
	if accountID <= 0 {
		return validationError("account_id", "Account is required.")
	}
	actorID := p.Subject.ID
	added, err := s.deps.Workspaces.AddOrgWorkspaceMember(ctx, orgID, workspaceID, accountID, &actorID)
	if err != nil {
		if errors.Is(err, database.ErrNotOrgMember) {
			return ErrNotFound
		}
		return err
	}
	if !added {
		return nil
	}
	s.invalidatePrincipals(orgID, accountID)
	s.emitWorkspaceChange(ctx, p, orgID, workspaceID, ActionWorkspaceMemberAdded, "workspace", workspaceID, map[string]string{"account_id": strconv.FormatInt(accountID, 10)})
	return nil
}

// RemoveWorkspaceMemberInput names a direct member to remove from a workspace.
// Membership through a team is not affected.
type RemoveWorkspaceMemberInput struct {
	OrgID       int64
	WorkspaceID int64
	AccountID   int64
}

// RemoveWorkspaceMember removes the account's direct workspace membership and
// closes its database sessions in the workspace. Sessions are revoked even when
// the membership was already gone, so a repeated request finishes a revocation
// an earlier one left pending; only an actual removal is audited.
func (s *Service) RemoveWorkspaceMember(ctx context.Context, p access.Principal, in RemoveWorkspaceMemberInput) (revocation.Status, error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID
	accountID := in.AccountID

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, access.PermPolicyModify); err != nil {
		return revocation.Status{}, err
	}
	removed, err := s.deps.Workspaces.RemoveWorkspaceMember(ctx, workspaceID, accountID)
	if err != nil {
		return revocation.Status{}, err
	}
	// Dropped first: closing the sessions can take a while, in which the account
	// could otherwise connect again on the cached access.
	s.invalidatePrincipals(orgID, accountID)
	status := revocation.Revoke(ctx, s.deps.Revoker, s.deps.Logger, revocation.WorkspaceAccount(workspaceID, accountID))
	if !removed {
		return status, nil
	}
	s.emitWorkspaceChange(ctx, p, orgID, workspaceID, ActionWorkspaceMemberRemoved, "workspace", workspaceID, map[string]string{"account_id": strconv.FormatInt(accountID, 10)})
	return status, nil
}

// ListWorkspaceTeamsInput selects a page of the teams of a workspace.
type ListWorkspaceTeamsInput struct {
	OrgID       int64
	WorkspaceID int64
	Params      ListWorkspaceTeamsParams
}

// ListWorkspaceTeams returns a page of the teams granted the workspace.
// params.WorkspaceID is set from workspaceID.
func (s *Service) ListWorkspaceTeams(ctx context.Context, p access.Principal, in ListWorkspaceTeamsInput) (pagination.Page[WorkspaceTeam], error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID
	params := in.Params

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, access.PermPolicyRead); err != nil {
		return pagination.Page[WorkspaceTeam]{}, err
	}
	params.WorkspaceID = workspaceID
	return s.deps.Workspaces.ListWorkspaceTeamsPage(ctx, params)
}

// AddWorkspaceTeamInput names a team whose members all join a workspace.
type AddWorkspaceTeamInput struct {
	OrgID       int64
	WorkspaceID int64
	TeamID      int64
}

// AddWorkspaceTeam grants the organization's team the workspace and returns
// the number of team members affected. Database sessions of those members in
// the workspace are closed so they reopen under the new grants. A team of
// another organization is reported as ErrNotFound.
func (s *Service) AddWorkspaceTeam(ctx context.Context, p access.Principal, in AddWorkspaceTeamInput) (int, error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID
	teamID := in.TeamID

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, access.PermPolicyModify); err != nil {
		return 0, err
	}
	if teamID <= 0 {
		return 0, validationError("team_id", "Team is required.")
	}
	team, found, err := s.deps.Workspaces.GetTeamByID(ctx, teamID)
	if err != nil {
		return 0, err
	}
	if !found || team.OrgID != orgID {
		return 0, ErrNotFound
	}
	actorID := p.Subject.ID
	added, err := s.deps.Workspaces.AddWorkspaceTeam(ctx, workspaceID, teamID, &actorID)
	if err != nil {
		return 0, err
	}
	accountIDs, err := s.deps.Workspaces.ListWorkspaceTeamMemberAccountIDs(ctx, workspaceID, teamID)
	if err != nil {
		return 0, err
	}
	if !added {
		return len(accountIDs), nil
	}
	for _, accountID := range accountIDs {
		s.invalidatePrincipals(orgID, accountID)
	}
	revocation.Revoke(ctx, s.deps.Revoker, s.deps.Logger, workspaceAccounts(workspaceID, accountIDs)...)
	s.emitWorkspaceChange(ctx, p, orgID, workspaceID, ActionWorkspaceTeamAdded, "workspace", workspaceID, map[string]string{"team_id": strconv.FormatInt(teamID, 10)})
	return len(accountIDs), nil
}

// RemoveWorkspaceTeamInput names a team to remove from a workspace.
type RemoveWorkspaceTeamInput struct {
	OrgID       int64
	WorkspaceID int64
	TeamID      int64
}

// RemoveWorkspaceTeam revokes the team's workspace grant, closes its members'
// database sessions in the workspace, and returns the number of members
// affected and the outcome of the session revocation.
func (s *Service) RemoveWorkspaceTeam(ctx context.Context, p access.Principal, in RemoveWorkspaceTeamInput) (int, revocation.Status, error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID
	teamID := in.TeamID

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, access.PermPolicyModify); err != nil {
		return 0, revocation.Status{}, err
	}
	// Membership through the team is gone after the removal, so the affected
	// accounts are collected first.
	accountIDs, err := s.deps.Workspaces.ListWorkspaceTeamMemberAccountIDs(ctx, workspaceID, teamID)
	if err != nil {
		return 0, revocation.Status{}, err
	}
	removed, err := s.deps.Workspaces.RemoveWorkspaceTeam(ctx, workspaceID, teamID)
	if err != nil {
		return 0, revocation.Status{}, err
	}
	for _, accountID := range accountIDs {
		s.invalidatePrincipals(orgID, accountID)
	}
	status := revocation.Revoke(ctx, s.deps.Revoker, s.deps.Logger, workspaceAccounts(workspaceID, accountIDs)...)
	if !removed {
		return len(accountIDs), status, nil
	}
	s.emitWorkspaceChange(ctx, p, orgID, workspaceID, ActionWorkspaceTeamRemoved, "workspace", workspaceID, map[string]string{"team_id": strconv.FormatInt(teamID, 10)})
	return len(accountIDs), status, nil
}

func (s *Service) invalidatePrincipals(orgID, accountID int64) {
	if s.deps.Cache != nil {
		s.deps.Cache.InvalidatePrincipals(orgID, accountID)
	}
}

func workspaceAccounts(workspaceID int64, accountIDs []int64) []revocation.Target {
	targets := make([]revocation.Target, 0, len(accountIDs))
	for _, accountID := range accountIDs {
		targets = append(targets, revocation.WorkspaceAccount(workspaceID, accountID))
	}
	return targets
}
