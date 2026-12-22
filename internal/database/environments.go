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

// Environment groups connections inside a workspace.
type Environment struct {
	ID          int64     `bun:",pk,autoincrement" json:"id"`
	WorkspaceID int64     `bun:",notnull"          json:"workspace_id"`
	Name        string    `bun:",notnull"          json:"name"`
	Description string    `bun:",nullzero"         json:"description,omitempty"`
	CreatedAt   time.Time `bun:",notnull"          json:"created_at"`
	UpdatedAt   time.Time `bun:",notnull"          json:"updated_at"`
}

// ListEnvironmentsParams filters, sorts and pages the environments of a
// workspace. Search matches part of the name and Name all of it. Unknown Sort
// or Order values fall back to oldest first.
type ListEnvironmentsParams struct {
	WorkspaceID int64
	Search      string
	Name        string
	Sort        string
	Order       string
	Page        int
	PageSize    int
}

// InsertEnvironment creates an environment and its resource hierarchy row in
// one transaction.
func (db *DB) InsertEnvironment(ctx context.Context, workspaceID int64, name, description string) (Environment, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var env Environment
	err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var err error
		env, err = db.insertEnvironmentWithExecutor(ctx, tx, workspaceID, name, description)
		return err
	})
	if err != nil {
		return Environment{}, err
	}
	return env, nil
}

func (db *DB) insertEnvironmentWithExecutor(ctx context.Context, exec bun.IDB, workspaceID int64, name, description string) (Environment, error) {
	env := Environment{
		WorkspaceID: workspaceID,
		Name:        name,
		Description: description,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
	_, err := exec.NewInsert().Model(&env).Returning("id").Exec(ctx)
	if err != nil {
		return Environment{}, err
	}

	hierarchyOwnerType, hierarchyOwnerID, err := db.workspaceHierarchyOwnerWithExecutor(ctx, exec, workspaceID)
	if err != nil {
		return Environment{}, err
	}
	hm := map[string]interface{}{
		"child_type":  "environment",
		"child_id":    env.ID,
		"parent_type": "workspace",
		"parent_id":   workspaceID,
		"owner_type":  hierarchyOwnerType,
		"owner_id":    hierarchyOwnerID,
	}
	_, err = exec.NewInsert().TableExpr("resource_hierarchy").Model(&hm).Ignore().Exec(ctx)
	if err != nil {
		return Environment{}, err
	}

	return env, nil
}

// DefaultEnvironmentID returns the id of the workspace's environment named
// "Default", which connections use when they name none. It returns
// sql.ErrNoRows when that environment was renamed or deleted.
func (db *DB) DefaultEnvironmentID(ctx context.Context, workspaceID int64) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.defaultEnvironmentIDWithExecutor(ctx, db.DB, workspaceID)
}

func (db *DB) defaultEnvironmentIDWithExecutor(ctx context.Context, exec bun.IDB, workspaceID int64) (int64, error) {
	var env Environment
	err := exec.NewSelect().
		Model(&env).
		Where("workspace_id = ? AND name = 'Default'", workspaceID).
		Scan(ctx)
	if err != nil {
		return 0, err
	}
	return env.ID, nil
}

// GetEnvironment returns the environment with the given id, or false when it
// does not exist.
func (db *DB) GetEnvironment(ctx context.Context, id int64) (Environment, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var env Environment
	err := db.NewSelect().Model(&env).Where("id = ?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Environment{}, false, nil
	}
	if err != nil {
		return Environment{}, false, err
	}
	return env, true, nil
}

// ListEnvironmentsPage returns one page of the environments that match params.
// It applies no permission filter.
func (db *DB) ListEnvironmentsPage(ctx context.Context, params ListEnvironmentsParams) (pagination.Page[Environment], error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	params = normalizeEnvironmentListParams(params)

	query := db.NewSelect().Model((*Environment)(nil)).
		Where("workspace_id = ?", params.WorkspaceID)
	if params.Search != "" {
		search := "%" + strings.ToLower(params.Search) + "%"
		query = query.Where("LOWER(name) LIKE ?", search)
	}
	if params.Name != "" {
		query = query.Where("name = ?", params.Name)
	}

	var envs []Environment
	err := query.OrderExpr(fmt.Sprintf("%s %s, id %s", environmentSortColumn(params.Sort), sqlSortDirection(params.Order), sqlSortDirection(params.Order))).
		Scan(ctx, &envs)
	if err != nil {
		return pagination.Page[Environment]{}, err
	}
	return pagination.PaginateItems(envs, params.Page, params.PageSize), nil
}

// ListAccessibleEnvironments returns environments in workspaceID that accountID can
// discover within scope. Discovery includes direct environment access and ancestor
// visibility propagated from accessible descendant connections.
func (db *DB) ListAccessibleEnvironments(ctx context.Context, accountID, orgID, workspaceID int64, scope access.DiscoveryScope) ([]Environment, error) {
	if scope.Empty() {
		return []Environment{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	d := newDiscovery(accountID, orgID, scope)
	q := concatFragments(
		d.principals(),
		fragment(`
SELECT DISTINCT e.*
FROM environments e
WHERE e.workspace_id = ?
  AND `, workspaceID),
		d.environmentVisible(workspaceID),
		fragment("\nORDER BY e.name ASC"),
	)

	var envs []Environment
	err := db.NewRaw(q.text, q.args...).Scan(ctx, &envs)
	return envs, err
}

// HasAccessibleEnvironment reports whether ListAccessibleEnvironments would
// include environmentID.
func (db *DB) HasAccessibleEnvironment(ctx context.Context, accountID, orgID, workspaceID, environmentID int64, scope access.DiscoveryScope) (bool, error) {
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
    FROM environments e
    WHERE e.id = ?
      AND e.workspace_id = ?
      AND `, environmentID, workspaceID),
		d.environmentVisible(workspaceID),
		fragment("\n)"),
	)

	var ok bool
	err := db.NewRaw(q.text, q.args...).Scan(ctx, &ok)
	return ok, err
}

// UpdateEnvironment replaces the name and description and returns the saved row.
// It returns false when the environment does not exist.
func (db *DB) UpdateEnvironment(ctx context.Context, id int64, name, description string) (Environment, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var updated Environment
	res, err := db.NewUpdate().Model(&updated).
		Set("name = ?", name).
		Set("description = ?", description).
		Set("updated_at = ?", time.Now()).
		Where("id = ?", id).
		Returning("*").
		Exec(ctx)
	found, err := updatedOne(res, err)
	if err != nil || !found {
		return Environment{}, false, err
	}
	return updated, true, nil
}

// DeleteEnvironment deletes the environment and its resource hierarchy row in
// one transaction. It returns ErrEnvironmentHasConnections while connections
// use it. Callers must invalidate the cached ancestry.
func (db *DB) DeleteEnvironment(ctx context.Context, id int64) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		connCount, err := tx.NewSelect().
			TableExpr("connections").
			Where("environment_id = ?", id).
			Count(ctx)
		if err != nil {
			return err
		}
		if connCount > 0 {
			return ErrEnvironmentHasConnections
		}

		if _, err = tx.NewDelete().Model((*Environment)(nil)).Where("id = ?", id).Exec(ctx); err != nil {
			return err
		}

		// Remove the environment's own hierarchy row.
		_, err = tx.NewDelete().TableExpr("resource_hierarchy").
			Where("child_type = 'environment' AND child_id = ?", id).
			Exec(ctx)
		return err
	})
}

func normalizeEnvironmentListParams(params ListEnvironmentsParams) ListEnvironmentsParams {
	if params.Sort == "" {
		params.Sort = "created_at"
	}
	switch params.Sort {
	case "name", "created_at":
	default:
		params.Sort = "created_at"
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

func environmentSortColumn(sort string) string {
	switch sort {
	case "name":
		return "name"
	default:
		return "created_at"
	}
}
