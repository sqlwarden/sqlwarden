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
)

// Workspace is a container for environments, connections and files. The counts
// are not stored; only list reads and PopulateWorkspaceCounts fill them.
type Workspace struct {
	ID               int64     `bun:",pk,autoincrement" json:"id"`
	OrgID            *int64    `bun:",nullzero"         json:"org_id,omitempty"`
	OwnerType        string    `bun:",notnull"          json:"owner_type"`
	OwnerID          int64     `bun:",notnull"          json:"owner_id"`
	Name             string    `bun:",notnull"          json:"name"`
	Description      string    `bun:",nullzero"         json:"description,omitempty"`
	EnvironmentCount int       `bun:"-"                 json:"environment_count"`
	ConnectionCount  int       `bun:"-"                 json:"connection_count"`
	CreatedAt        time.Time `bun:",notnull"          json:"created_at"`
	UpdatedAt        time.Time `bun:",notnull"          json:"updated_at"`
}

// ListWorkspacesParams filters, sorts and pages the workspaces of an owner.
// Search matches part of the name and Name all of it. Unknown Sort or Order
// values fall back to name order.
type ListWorkspacesParams struct {
	OwnerType string
	OwnerID   int64
	Search    string
	Name      string
	Sort      string
	Order     string
	Page      int
	PageSize  int
}

// InsertWorkspace creates a workspace with an environment named "Default" and
// their resource hierarchy rows in one transaction. It does not seed the
// builtin workspace roles.
func (db *DB) InsertWorkspace(ctx context.Context, orgID *int64, ownerType string, ownerID int64, name, description string) (Workspace, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var ws Workspace
	err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var err error
		ws, err = db.InsertWorkspaceWithExecutor(ctx, tx, orgID, ownerType, ownerID, name, description)
		return err
	})
	if err != nil {
		return Workspace{}, err
	}

	return ws, nil
}

// InsertWorkspaceWithExecutor inserts a workspace, its hierarchy row, and its
// default environment using exec for transaction composition.
func (db *DB) InsertWorkspaceWithExecutor(ctx context.Context, exec bun.IDB, orgID *int64, ownerType string, ownerID int64, name, description string) (Workspace, error) {
	ws := Workspace{
		OrgID:       orgID,
		OwnerType:   ownerType,
		OwnerID:     ownerID,
		Name:        name,
		Description: description,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
	_, err := exec.NewInsert().Model(&ws).Returning("id").Exec(ctx)
	if err != nil {
		return Workspace{}, err
	}

	if ownerType == "org" {
		hm := map[string]interface{}{
			"child_type":  "workspace",
			"child_id":    ws.ID,
			"parent_type": "org",
			"parent_id":   ownerID,
			"owner_type":  "org",
			"owner_id":    ownerID,
		}
		_, err = exec.NewInsert().TableExpr("resource_hierarchy").Model(&hm).Ignore().Exec(ctx)
		if err != nil {
			return Workspace{}, err
		}
	}

	_, err = db.insertEnvironmentWithExecutor(ctx, exec, ws.ID, "Default", "")
	if err != nil {
		return Workspace{}, err
	}

	return ws, nil
}

// GetWorkspace returns the workspace with the given id, or false when it does
// not exist. Its counts are zero.
func (db *DB) GetWorkspace(ctx context.Context, id int64) (Workspace, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var ws Workspace
	err := db.NewSelect().Model(&ws).Where("id = ?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Workspace{}, false, nil
	}
	if err != nil {
		return Workspace{}, false, err
	}
	return ws, true, nil
}

// ListWorkspacesPage returns one page of the workspaces that match params, with
// their counts. It applies no permission filter.
func (db *DB) ListWorkspacesPage(ctx context.Context, params ListWorkspacesParams) (pagination.Page[Workspace], error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	params = normalizeWorkspaceListParams(params)

	query := db.NewSelect().Model((*Workspace)(nil)).
		Where("owner_type = ? AND owner_id = ?", params.OwnerType, params.OwnerID)
	if params.Search != "" {
		search := "%" + strings.ToLower(params.Search) + "%"
		query = query.Where("LOWER(name) LIKE ?", search)
	}
	if params.Name != "" {
		query = query.Where("name = ?", params.Name)
	}

	var workspaces []Workspace
	direction := sqlSortDirection(params.Order)
	err := query.OrderExpr(fmt.Sprintf("%s %s, id %s", workspaceSortColumn(params.Sort), direction, direction)).Scan(ctx, &workspaces)
	if err != nil {
		return pagination.Page[Workspace]{}, err
	}
	result := pagination.PaginateItems(workspaces, params.Page, params.PageSize)
	if err = db.PopulateWorkspaceCounts(ctx, result.Items); err != nil {
		return pagination.Page[Workspace]{}, err
	}
	return result, nil
}

// PopulateWorkspaceCounts adds environment and connection counts for the provided
// page of workspaces. It is intentionally page-bounded to avoid global aggregates.
func (db *DB) PopulateWorkspaceCounts(ctx context.Context, workspaces []Workspace) error {
	if len(workspaces) == 0 {
		return nil
	}

	ids := make([]int64, 0, len(workspaces))
	for _, workspace := range workspaces {
		ids = append(ids, workspace.ID)
	}

	var envCounts []struct {
		WorkspaceID int64 `bun:"workspace_id"`
		Count       int   `bun:"count"`
	}
	if err := db.NewSelect().
		TableExpr("environments").
		ColumnExpr("workspace_id, COUNT(*) AS count").
		Where("workspace_id IN (?)", bun.List(ids)).
		GroupExpr("workspace_id").
		Scan(ctx, &envCounts); err != nil {
		return err
	}

	var connCounts []struct {
		WorkspaceID int64 `bun:"workspace_id"`
		Count       int   `bun:"count"`
	}
	if err := db.NewSelect().
		TableExpr("connections").
		ColumnExpr("workspace_id, COUNT(*) AS count").
		Where("workspace_id IN (?)", bun.List(ids)).
		GroupExpr("workspace_id").
		Scan(ctx, &connCounts); err != nil {
		return err
	}

	countsByWorkspace := make(map[int64]struct {
		environments int
		connections  int
	}, len(workspaces))
	for _, row := range envCounts {
		counts := countsByWorkspace[row.WorkspaceID]
		counts.environments = row.Count
		countsByWorkspace[row.WorkspaceID] = counts
	}
	for _, row := range connCounts {
		counts := countsByWorkspace[row.WorkspaceID]
		counts.connections = row.Count
		countsByWorkspace[row.WorkspaceID] = counts
	}

	for index := range workspaces {
		counts := countsByWorkspace[workspaces[index].ID]
		workspaces[index].EnvironmentCount = counts.environments
		workspaces[index].ConnectionCount = counts.connections
	}

	return nil
}

// ListAccessibleWorkspaces returns workspaces within orgID that accountID can discover
// within scope. Discovery includes direct workspace access and ancestor visibility
// propagated from accessible descendant environments and connections.
func (db *DB) ListAccessibleWorkspaces(ctx context.Context, accountID, orgID int64, scope access.DiscoveryScope) ([]Workspace, error) {
	if scope.Empty() {
		return []Workspace{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	d := newDiscovery(accountID, orgID, scope)
	q := concatFragments(
		d.principals(),
		fragment(`
SELECT DISTINCT w.*
FROM workspaces w
WHERE w.owner_type = 'org' AND w.owner_id = ?
  AND `, orgID),
		d.workspaceVisible(),
		fragment("\nORDER BY w.name ASC"),
	)

	var wss []Workspace
	err := db.NewRaw(q.text, q.args...).Scan(ctx, &wss)
	return wss, err
}

// HasAccessibleWorkspace reports whether ListAccessibleWorkspaces would
// include workspaceID.
func (db *DB) HasAccessibleWorkspace(ctx context.Context, accountID, orgID, workspaceID int64, scope access.DiscoveryScope) (bool, error) {
	if scope.Empty() {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	d := newDiscovery(accountID, orgID, scope)
	q := concatFragments(
		d.principals(),
		fragment(`
SELECT EXISTS (
    SELECT 1
    FROM workspaces w
    WHERE w.id = ?
      AND w.owner_type = 'org'
      AND w.owner_id = ?
      AND `, workspaceID, orgID),
		d.workspaceVisible(),
		fragment("\n)"),
	)

	var ok bool
	err := db.NewRaw(q.text, q.args...).Scan(ctx, &ok)
	return ok, err
}

// UpdateWorkspace replaces the name and description and returns the saved row,
// whose counts are zero. It returns false when the workspace does not exist.
func (db *DB) UpdateWorkspace(ctx context.Context, id int64, name, description string) (Workspace, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var updated Workspace
	res, err := db.NewUpdate().Model(&updated).
		Set("name = ?", name).
		Set("description = ?", description).
		Set("updated_at = ?", time.Now()).
		Where("id = ?", id).
		Returning("*").
		Exec(ctx)
	found, err := updatedOne(res, err)
	if err != nil || !found {
		return Workspace{}, false, err
	}
	return updated, true, nil
}

// DeleteWorkspace deletes the workspace with everything in it, including the
// role bindings on it and its children, in one transaction. Callers must
// invalidate the cached ancestry and revoke database sessions.
func (db *DB) DeleteWorkspace(ctx context.Context, id int64) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// Writing the workspace row first takes its row lock, so a concurrent
		// GrantRoleChecked either commits before the bindings below are
		// deleted or sees the workspace gone.
		if _, err := tx.NewUpdate().TableExpr("workspaces").
			Set("updated_at = ?", time.Now()).
			Where("id = ?", id).
			Exec(ctx); err != nil {
			return err
		}

		// A role binding has no foreign key to its resource, so delete the bindings
		// on this workspace or its children before workspace-scoped roles cascade.
		if _, err := tx.NewDelete().TableExpr("role_bindings").
			Where(`(resource_type = 'workspace' AND resource_id = ?)
			    OR (resource_type = 'environment' AND resource_id IN (SELECT id FROM environments WHERE workspace_id = ?))
			    OR (resource_type = 'connection' AND resource_id IN (SELECT id FROM connections WHERE workspace_id = ?))
			    OR role_id IN (SELECT id FROM roles WHERE workspace_id = ?)`, id, id, id, id).
			Exec(ctx); err != nil {
			return err
		}

		// Clean up hierarchy rows for this workspace and all its children.
		// resource_hierarchy has no FK constraints so we must do this manually.
		if _, err := tx.NewDelete().TableExpr("resource_hierarchy").
			Where(`(child_type = 'workspace' AND child_id = ?)
			    OR (parent_type = 'workspace' AND parent_id = ?)
			    OR (child_type = 'connection' AND parent_type = 'environment'
			        AND child_id IN (SELECT id FROM connections WHERE workspace_id = ?))`, id, id, id).
			Exec(ctx); err != nil {
			return err
		}

		// connections.environment_id is ON DELETE RESTRICT, so remove
		// connections before deleting the workspace and its environments.
		if _, err := tx.NewDelete().
			Model((*Connection)(nil)).
			Where("workspace_id = ?", id).
			Exec(ctx); err != nil {
			return err
		}

		_, err := tx.NewDelete().Model((*Workspace)(nil)).Where("id = ?", id).Exec(ctx)
		return err
	})
}

func normalizeWorkspaceListParams(params ListWorkspacesParams) ListWorkspacesParams {
	if params.OwnerType == "" {
		params.OwnerType = "org"
	}
	if params.Sort == "" {
		params.Sort = "name"
	}
	switch params.Sort {
	case "name", "created_at":
	default:
		params.Sort = "name"
	}
	switch params.Order {
	case "asc", "desc":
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

func workspaceSortColumn(sort string) string {
	switch sort {
	case "created_at":
		return "created_at"
	default:
		return "name"
	}
}
