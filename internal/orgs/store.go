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
	GetOrg(ctx context.Context, id int64) (database.Organization, bool, error)
	UpdateOrgSettings(ctx context.Context, id int64, name *string, snapshotsEnabled *bool, allowConnectionSecretReveal *bool) error
	DeleteOrg(ctx context.Context, id int64) error
	ListOrgConnections(ctx context.Context, orgID int64) ([]database.Connection, error)
	DeleteSchemaCache(ctx context.Context, connID int64) error

	IsOrgMember(ctx context.Context, orgID, accountID int64) (bool, error)
	ListOrgMembersPage(ctx context.Context, params database.ListOrgMembersParams) (pagination.Page[database.OrgMemberListItem], error)
	GetOrgMember(ctx context.Context, orgID, accountID int64) (database.OrgMemberListItem, bool, error)
	ListAccountTeamsPage(ctx context.Context, params database.ListTeamsParams, accountID int64) (pagination.Page[database.Team], error)
	RemoveOrgMemberAccess(ctx context.Context, orgID, accountID int64, revokedBy *int64, reason string) error

	// ListOrgRoles returns roles without their permissions; GetRole loads them.
	ListOrgRoles(ctx context.Context, orgID int64) ([]database.Role, error)
	GetRole(ctx context.Context, id, orgID int64) (database.Role, bool, error)
	// ReplaceOrgMemberBuiltinRole removes the account's org bindings to
	// replacedRoleIDs and binds roleID in one transaction.
	ReplaceOrgMemberBuiltinRole(ctx context.Context, orgID, accountID, roleID int64, replacedRoleIDs []int64, grantorID int64) error
}

// TeamStore is the team metadata the service reads and writes. Teams are
// always addressed within an organization.
type TeamStore interface {
	ListTeamsPage(ctx context.Context, params database.ListTeamsParams) (pagination.Page[database.Team], error)
	InsertTeam(ctx context.Context, orgID int64, slug, name string) (database.Team, error)
	GetTeam(ctx context.Context, orgID int64, slug string) (database.Team, bool, error)
	UpdateTeam(ctx context.Context, id, orgID int64, name string) error
	// DeleteTeam removes the team and every role binding granted to it.
	DeleteTeam(ctx context.Context, id, orgID int64) error
	ListTeamMembersPage(ctx context.Context, params database.ListTeamMembersParams) (pagination.Page[database.TeamMemberListItem], error)
	AddTeamMember(ctx context.Context, teamID, accountID int64) error
	RemoveTeamMember(ctx context.Context, teamID, accountID int64) (bool, error)
	GetTeamAccessScope(ctx context.Context, orgID, teamID int64) (database.TeamAccessScope, error)
	ListTeamMemberAccountIDs(ctx context.Context, teamID int64) ([]int64, error)
}

// SessionRevoker closes live sessions after access changed. Implementations
// queue a retry when revocation fails.
type SessionRevoker = revocation.Revoker

// PolicyCache drops cached policy after bindings or memberships change.
type PolicyCache interface {
	InvalidateOrgPolicy(orgID int64)
	InvalidatePrincipals(orgID, accountID int64)
}
