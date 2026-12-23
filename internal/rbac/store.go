package rbac

import (
	"context"

	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/pagination"
)

// Store is the role and policy metadata the service reads and writes. Role
// and binding writes go through the enforcer, which drops the cached access rules of
// the organization after each change.
type Store interface {
	// ListRolesPage returns a page of the roles that match params.
	ListRolesPage(ctx context.Context, params database.ListRolesParams) (pagination.Page[database.Role], error)
	// ListWorkspaceRolesPage returns a page of the workspace roles that match
	// params.
	ListWorkspaceRolesPage(ctx context.Context, params database.ListRolesParams) (pagination.Page[database.Role], error)
	// GetRole returns the role with its permissions, or false when the
	// organization has no such role.
	GetRole(ctx context.Context, id, orgID int64) (database.Role, bool, error)
	// CreateRole inserts a custom role with its permissions. A nil workspaceID
	// creates an organization role. It returns a database.PrivilegedChangeError
	// when a permission is owner-level and actor does not hold it.
	CreateRole(ctx context.Context, orgID int64, workspaceID *int64, name, description, scopeType string, permissions []string, actor database.AccessActor) (int64, error)
	// UpdateRole replaces a custom role's name, description, and permissions.
	// It reports access.ErrRoleNotFound, access.ErrBuiltinRole and
	// access.ErrRoleChanged, and returns a database.PrivilegedChangeError when
	// the role would gain or lose an owner-level permission that actor does not
	// hold.
	UpdateRole(ctx context.Context, roleID, orgID int64, name, description string, expected, permissions []string, actor database.AccessActor) error
	// DeleteRole deletes an unbound custom role. It reports
	// access.ErrRoleNotFound, access.ErrBuiltinRole, and
	// access.RoleInUseError.
	DeleteRole(ctx context.Context, roleID, orgID int64) error

	// ListOrgPoliciesPage returns a page of the organization level bindings.
	ListOrgPoliciesPage(ctx context.Context, params database.ListOrgPoliciesParams) (pagination.Page[database.WorkspacePolicyListItem], error)
	// ListWorkspacePoliciesPage lists bindings on the workspace and on the
	// environments and connections inside it.
	ListWorkspacePoliciesPage(ctx context.Context, params database.ListWorkspacePoliciesParams) (pagination.Page[database.WorkspacePolicyListItem], error)
	// GetRoleBinding returns the binding, or false when the organization has no
	// such binding.
	GetRoleBinding(ctx context.Context, id, orgID int64) (database.RoleBinding, bool, error)
	// GetPolicyBindingItem adds the names of the subject, resource and role to
	// a binding.
	GetPolicyBindingItem(ctx context.Context, orgID int64, binding database.RoleBinding) (database.WorkspacePolicyListItem, error)
	// GrantRole binds the role to the subject on the resource after checking,
	// in the same locked transaction, that the subject, resource, and role
	// still qualify (see database.DB.GrantRoleChecked). It reports
	// database.ErrGrantTargetNotFound, access.ErrRoleChanged and, when the
	// grantor does not hold the role's owner-level permissions, a
	// database.PrivilegedChangeError. Binding the same role, subject, and
	// resource again succeeds without a second row. Any other grant of a custom
	// role with owner-level permissions is database.ErrOwnerLevelCustomRole.
	GrantRole(ctx context.Context, g database.RoleGrant) (created bool, err error)
	// UnbindRole removes a binding. It returns database.ErrLastOrgOwner instead
	// of removing the last owner's, and a database.PrivilegedChangeError when
	// the role grants owner-level permissions that actor does not hold.
	UnbindRole(ctx context.Context, bindingID, orgID int64, actor database.AccessActor) error
	// ListRoleBindingsForRole returns every binding of the role.
	ListRoleBindingsForRole(ctx context.Context, orgID, roleID int64) ([]database.RoleBinding, error)

	// GetAccount returns the account, or false when it does not exist.
	GetAccount(ctx context.Context, id int64) (database.Account, bool, error)
	// IsOrgMember reports whether the account belongs to the organization.
	IsOrgMember(ctx context.Context, orgID, accountID int64) (bool, error)
	// GetTeamByID returns a team of any organization, or false when it does not
	// exist.
	GetTeamByID(ctx context.Context, id int64) (database.Team, bool, error)

	// GetWorkspace returns the workspace, or false when it does not exist.
	GetWorkspace(ctx context.Context, id int64) (database.Workspace, bool, error)
	// GetEnvironment returns the environment, or false when it does not exist.
	GetEnvironment(ctx context.Context, id int64) (database.Environment, bool, error)
	// GetConnection returns the connection, or false when it does not exist.
	GetConnection(ctx context.Context, id int64) (database.Connection, bool, error)

	// ListTeamMemberAccountIDs returns the accounts in the team.
	ListTeamMemberAccountIDs(ctx context.Context, teamID int64) ([]int64, error)
	// ListOrgConnections returns the connections in every workspace of the
	// organization.
	ListOrgConnections(ctx context.Context, orgID int64) ([]database.Connection, error)
	// ListConnectionIDsInWorkspace narrows to one environment when
	// environmentID is set.
	ListConnectionIDsInWorkspace(ctx context.Context, workspaceID int64, environmentID *int64) ([]int64, error)
}
