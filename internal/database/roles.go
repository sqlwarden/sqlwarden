package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/pagination"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/schema"
)

// Role is a named set of permissions. A nil WorkspaceID means that the role
// belongs to the whole organization. Builtin roles are immutable. Permissions
// is stored separately and only filled by reads that load it.
type Role struct {
	ID          int64     `bun:",pk,autoincrement" json:"id"`
	OrgID       int64     `bun:",notnull"          json:"org_id"`
	WorkspaceID *int64    `bun:",nullzero"         json:"workspace_id,omitempty"`
	Name        string    `bun:",notnull"          json:"name"`
	Description string    `bun:",nullzero"         json:"description,omitempty"`
	ScopeType   string    `bun:",notnull"          json:"scope_type"`
	IsBuiltin   bool      `bun:",notnull"          json:"is_builtin"`
	CreatedAt   time.Time `bun:",notnull"          json:"created_at"`
	UpdatedAt   time.Time `bun:",notnull"          json:"updated_at"`

	// IsAssignable is false for a custom role with an owner-level permission,
	// which nobody can be given any more. Only reads that return whole roles
	// fill it.
	IsAssignable bool     `bun:",scanonly" json:"is_assignable"`
	Permissions  []string `bun:"-"         json:"permissions,omitempty"`
}

// roleIsAssignable is the condition for Role.IsAssignable on the table alias
// "role".
func roleIsAssignable() schema.QueryWithArgs {
	return bun.SafeQuery(`role.is_builtin OR NOT EXISTS (
		SELECT 1 FROM role_permissions AS owner_level
		WHERE owner_level.role_id = role.id AND owner_level.permission IN (?))`, bun.List(access.OwnerLevelPermissions))
}

func selectRoles(q *bun.SelectQuery) *bun.SelectQuery {
	return q.ColumnExpr("role.*").ColumnExpr("(?) AS is_assignable", roleIsAssignable())
}

// ListRolesParams filters, sorts and pages the roles of an organization.
type ListRolesParams struct {
	OrgID       int64
	WorkspaceID *int64
	Scope       string
	Search      string
	Name        string
	IsBuiltin   *bool
	Sort        string
	Order       string
	Page        int
	PageSize    int
}

// GetRole returns the role with its permissions if it belongs to the
// organization, or false.
func (db *DB) GetRole(ctx context.Context, id, orgID int64) (Role, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var role Role
	err := db.NewSelect().Model(&role).Apply(selectRoles).Where("id = ? AND org_id = ?", id, orgID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Role{}, false, nil
	}
	if err != nil {
		return Role{}, false, err
	}

	var perms []string
	err = db.NewSelect().
		TableExpr("role_permissions").
		ColumnExpr("permission").
		Where("role_id = ?", id).
		Scan(ctx, &perms)
	if err != nil {
		return Role{}, false, err
	}
	role.Permissions = perms
	return role, true, nil
}

func (db *DB) listRoles(ctx context.Context, params ListRolesParams) ([]Role, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	params = normalizeRoleListParams(params)

	var roles []Role
	query := db.NewSelect().Model(&roles).Apply(selectRoles).Where("org_id = ?", params.OrgID)

	switch params.Scope {
	case "org":
		query = query.Where("workspace_id IS NULL")
	case "workspace":
		if params.WorkspaceID != nil {
			query = query.Where("workspace_id = ?", *params.WorkspaceID)
		} else {
			query = query.Where("workspace_id IS NOT NULL")
		}
	}

	if params.Search != "" {
		search := "%" + strings.ToLower(params.Search) + "%"
		query = query.Where("(LOWER(name) LIKE ? OR LOWER(description) LIKE ?)", search, search)
	}
	if params.Name != "" {
		query = query.Where("name = ?", params.Name)
	}
	if params.IsBuiltin != nil {
		query = query.Where("is_builtin = ?", *params.IsBuiltin)
	}

	direction := sqlSortDirection(params.Order)
	err := query.OrderExpr(fmt.Sprintf("%s %s, id %s", roleSortColumn(params.Sort), direction, direction)).Scan(ctx)
	return roles, err
}

// ListRolesPage returns one page of the roles that match params.
func (db *DB) ListRolesPage(ctx context.Context, params ListRolesParams) (pagination.Page[Role], error) {
	roles, err := db.listRoles(ctx, params)
	if err != nil {
		return pagination.Page[Role]{}, err
	}
	return pagination.PaginateItems(roles, params.Page, params.PageSize), nil
}

// ListRoles returns all roles for an org (org-level and all workspace-level).
func (db *DB) ListRoles(ctx context.Context, orgID int64) ([]Role, error) {
	return db.listRoles(ctx, ListRolesParams{
		OrgID: orgID,
		Scope: "all",
	})
}

// ListOrgRolesPage is ListRolesPage for organization roles. It overrides the
// scope and workspace in params.
func (db *DB) ListOrgRolesPage(ctx context.Context, params ListRolesParams) (pagination.Page[Role], error) {
	params.Scope = "org"
	params.WorkspaceID = nil
	return db.ListRolesPage(ctx, params)
}

// ListOrgRoles returns only the org-level roles (workspace_id IS NULL) for an org.
func (db *DB) ListOrgRoles(ctx context.Context, orgID int64) ([]Role, error) {
	return db.listRoles(ctx, ListRolesParams{
		OrgID: orgID,
		Scope: "org",
	})
}

// ListWorkspaceRolesPage is ListRolesPage for workspace roles. It overrides the
// scope in params.
func (db *DB) ListWorkspaceRolesPage(ctx context.Context, params ListRolesParams) (pagination.Page[Role], error) {
	params.Scope = "workspace"
	return db.ListRolesPage(ctx, params)
}

// ListWorkspaceRoles returns only the roles scoped to a specific workspace.
func (db *DB) ListWorkspaceRoles(ctx context.Context, orgID, workspaceID int64) ([]Role, error) {
	return db.listRoles(ctx, ListRolesParams{
		OrgID:       orgID,
		WorkspaceID: &workspaceID,
		Scope:       "workspace",
	})
}

// OwnerLevelCustomRole names a custom role with an owner-level permission.
type OwnerLevelCustomRole struct {
	ID      int64  `bun:"id" json:"id"`
	Name    string `bun:"name" json:"name"`
	OrgSlug string `bun:"org_slug" json:"organization"`
}

// ListOwnerLevelCustomRoles returns the custom roles of every organization that
// hold an owner-level permission, ordered by ID.
func (db *DB) ListOwnerLevelCustomRoles(ctx context.Context) ([]OwnerLevelCustomRole, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var roles []OwnerLevelCustomRole
	err := db.NewSelect().TableExpr("roles AS role").
		ColumnExpr("role.id, role.name, o.slug AS org_slug").
		Join("JOIN organizations AS o ON o.id = role.org_id").
		Where("NOT (?)", roleIsAssignable()).
		OrderExpr("role.id").
		Scan(ctx, &roles)
	return roles, err
}

func normalizeRoleListParams(params ListRolesParams) ListRolesParams {
	switch params.Scope {
	case "org", "workspace":
	default:
		params.Scope = "all"
	}
	switch params.Sort {
	case "created_at":
		params.Sort = "created_at"
	default:
		params.Sort = "name"
	}
	switch params.Order {
	case "desc":
		params.Order = "desc"
	default:
		params.Order = "asc"
	}
	params.Search = strings.TrimSpace(params.Search)
	params.Name = strings.TrimSpace(params.Name)
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize < 1 {
		params.PageSize = 25
	}
	return params
}

func roleSortColumn(sort string) string {
	switch sort {
	case "created_at":
		return "created_at"
	default:
		return "name"
	}
}
