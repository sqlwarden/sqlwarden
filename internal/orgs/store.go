package orgs

import (
	"context"

	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/pagination"
	"github.com/sqlwarden/internal/revocation"
)

// Store is the organization metadata the service reads and writes.
type Store interface {
	// CreateOwnedOrg inserts the organization, adds the owner as a member, and
	// seeds the builtin roles and owner binding in one transaction.
	CreateOwnedOrg(ctx context.Context, slug, name string, ownerAccountID int64) (database.Organization, error)
	// GetOrg returns the organization, or false when it does not exist.
	GetOrg(ctx context.Context, id int64) (database.Organization, bool, error)
	// UpdateOrgSettings changes the settings that are not nil.
	UpdateOrgSettings(ctx context.Context, id int64, name *string, snapshotsEnabled *bool, allowConnectionSecretReveal *bool) error
	// DeleteOrg deletes the organization and everything it owns.
	DeleteOrg(ctx context.Context, id int64) error
	// ListOrgConnections returns the connections in every workspace of the
	// organization.
	ListOrgConnections(ctx context.Context, orgID int64) ([]database.Connection, error)
	// DeleteSchemaCache drops the stored schema snapshots of the connection.
	DeleteSchemaCache(ctx context.Context, connID int64) error

	// IsOrgMember reports whether the account belongs to the organization.
	IsOrgMember(ctx context.Context, orgID, accountID int64) (bool, error)
	// ListOrgMembersPage returns a page of members with account details.
	ListOrgMembersPage(ctx context.Context, params database.ListOrgMembersParams) (pagination.Page[database.OrgMemberListItem], error)
	// GetOrgMember returns the member, or false when the account does not
	// belong to the organization.
	GetOrgMember(ctx context.Context, orgID, accountID int64) (database.OrgMemberListItem, bool, error)
	// ListAccountTeamsPage returns a page of the teams the account belongs to
	// in the organization.
	ListAccountTeamsPage(ctx context.Context, params database.ListTeamsParams, accountID int64) (pagination.Page[database.Team], error)
	// RemoveOrgMemberAccess removes the member with its memberships, direct
	// role bindings and organization access sessions in one transaction. It
	// returns database.ErrLastOrgOwner instead of removing the last owner, and
	// a database.PrivilegedChangeError instead of taking owner-level
	// permissions the actor does not hold from someone else.
	RemoveOrgMemberAccess(ctx context.Context, orgID, accountID int64, actor database.AccessActor, reason string) error

	// ListOrgRoles returns roles without their permissions; GetRole loads them.
	ListOrgRoles(ctx context.Context, orgID int64) ([]database.Role, error)
	// GetRole returns the role with its permissions, or false when the
	// organization has no such role.
	GetRole(ctx context.Context, id, orgID int64) (database.Role, bool, error)
	// ReplaceOrgMemberBuiltinRole removes the account's org bindings to
	// replacedRoleIDs and binds roleID in one transaction, and returns the
	// member read in it. It returns database.ErrNotOrgMember when the account
	// does not belong to the organization, and refuses to take owner-level
	// permissions like RemoveOrgMemberAccess.
	ReplaceOrgMemberBuiltinRole(ctx context.Context, orgID, accountID, roleID int64, replacedRoleIDs []int64, actor database.AccessActor) (database.OrgMemberListItem, error)
}

// TeamStore is the team metadata the service reads and writes. Teams are
// always addressed within an organization.
type TeamStore interface {
	// ListTeamsPage returns a page of the organization's teams.
	ListTeamsPage(ctx context.Context, params database.ListTeamsParams) (pagination.Page[database.Team], error)
	// InsertTeam creates a team without members.
	InsertTeam(ctx context.Context, orgID int64, slug, name string) (database.Team, error)
	// GetTeam returns the team, or false when the slug does not exist.
	GetTeam(ctx context.Context, orgID int64, slug string) (database.Team, bool, error)
	// UpdateTeam renames the team and returns it as saved, or false when it does
	// not exist.
	UpdateTeam(ctx context.Context, id, orgID int64, name string) (database.Team, bool, error)
	// DeleteTeam removes the team and every role binding granted to it. It
	// returns a database.PrivilegedChangeError instead of taking owner-level
	// permissions the actor does not hold.
	DeleteTeam(ctx context.Context, id, orgID int64, actor database.AccessActor) error
	// ListTeamMembersPage returns a page of members with account details.
	ListTeamMembersPage(ctx context.Context, params database.ListTeamMembersParams) (pagination.Page[database.TeamMemberListItem], error)
	// AddTeamMember adds the account. Adding an existing member is an error. It
	// returns database.ErrOwnerLevelCustomRole when a custom role gives the team
	// owner-level permissions.
	AddTeamMember(ctx context.Context, teamID, accountID int64) error
	// RemoveTeamMember removes the account and reports whether it was a member.
	// It refuses to take owner-level permissions from someone else like
	// DeleteTeam.
	RemoveTeamMember(ctx context.Context, orgID, teamID, accountID int64, actor database.AccessActor) (bool, error)
	// GetTeamAccessScope returns where the team grants access, which bounds the
	// database sessions to revoke.
	GetTeamAccessScope(ctx context.Context, orgID, teamID int64) (database.TeamAccessScope, error)
	// ListTeamMemberAccountIDs returns the accounts in the team.
	ListTeamMemberAccountIDs(ctx context.Context, teamID int64) ([]int64, error)
}

// SessionRevoker closes database sessions after access changed. Implementations
// queue a retry when revocation fails.
type SessionRevoker = revocation.Revoker

// PolicyCache drops cached policy after bindings or memberships change.
type PolicyCache interface {
	// InvalidateOrgPolicy drops the cached roles and bindings of the
	// organization.
	InvalidateOrgPolicy(orgID int64)
	// InvalidatePrincipals drops the cached memberships of the account in the
	// organization.
	InvalidatePrincipals(orgID, accountID int64)
}
