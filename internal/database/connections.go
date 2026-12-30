package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/pagination"
	"github.com/uptrace/bun"

	"github.com/sqlwarden/internal/engine/metadata"
)

// Connection is a target database connection of a workspace. Params, TLSConfig
// and SSHConfig hold settings without secrets, which live in ConnectionSecret
// rows. The Encrypted columns belong to legacy rows only.
type Connection struct {
	ID                   int64              `bun:",pk,autoincrement" json:"id"`
	WorkspaceID          int64              `bun:",notnull"          json:"workspace_id"`
	EnvironmentID        int64              `bun:",notnull"          json:"environment_id"`
	Name                 string             `bun:",notnull"          json:"name"`
	Driver               string             `bun:",notnull"          json:"driver"`
	Params               json.RawMessage    `bun:",type:jsonb,notnull,default:'{}'" json:"-"`
	TLSConfig            json.RawMessage    `bun:",type:jsonb"        json:"-"`
	SSHConfig            json.RawMessage    `bun:",type:jsonb"        json:"-"`
	DSNEncrypted         string             `bun:",nullzero"         json:"-"`
	TLSConfigEncrypted   string             `bun:",nullzero"         json:"-"`
	SSHConfigEncrypted   string             `bun:",nullzero"         json:"-"`
	AccessMode           string             `bun:",notnull,default:'open'" json:"access_mode"`
	SchemaSnapshotPolicy string             `bun:",notnull,default:'inherit'" json:"schema_snapshot_policy"`
	ShowSystemSchemas    bool               `bun:",notnull,default:false" json:"show_system_schemas"`
	ShowAllDatabases     bool               `bun:",notnull,default:false" json:"show_all_databases"`
	DefaultScope         metadata.ScopePath `bun:",notnull,default:''" json:"default_scope,omitempty"`
	CreatedAt            time.Time          `bun:",notnull"          json:"created_at"`
	UpdatedAt            time.Time          `bun:",notnull"          json:"updated_at"`
	// NeedsReentry reports a row that still carries legacy encrypted columns
	// after startup conversion. It is derived on scan, never stored.
	NeedsReentry bool `bun:"-" json:"needs_reentry"`
}

var _ bun.AfterScanRowHook = (*Connection)(nil)

// AfterScanRow derives NeedsReentry from the legacy columns, matching
// legacyConnectionWhere.
func (c *Connection) AfterScanRow(context.Context) error {
	c.NeedsReentry = c.HasLegacyColumns()
	return nil
}

// HasLegacyColumns reports whether any legacy encrypted column is non-empty.
func (c Connection) HasLegacyColumns() bool {
	return c.DSNEncrypted != "" || c.TLSConfigEncrypted != "" || c.SSHConfigEncrypted != ""
}

// Values of Connection.SchemaSnapshotPolicy. Inherit follows the organization
// setting.
const (
	SchemaSnapshotPolicyInherit  = "inherit"
	SchemaSnapshotPolicyDisabled = "disabled"
)

// ListConnectionsParams filters, sorts and pages the connections of a
// workspace. Empty filters match everything. Unknown Sort or Order values fall
// back to newest first.
type ListConnectionsParams struct {
	WorkspaceID   int64
	Search        string
	EnvironmentID *int64
	Driver        string
	AccessMode    string
	Sort          string
	Order         string
	Page          int
	PageSize      int
}

// InsertConnection creates a connection with default navigator settings and its
// resource hierarchy row. A nil envID selects the workspace's default
// environment.
func (db *DB) InsertConnection(ctx context.Context, workspaceID int64, envID *int64, name, driver, accessMode string) (Connection, error) {
	return db.InsertConnectionWithScope(ctx, workspaceID, envID, name, driver, accessMode, "", false, false)
}

// InsertConnectionWithScope is InsertConnection with explicit navigator
// settings.
func (db *DB) InsertConnectionWithScope(ctx context.Context, workspaceID int64, envID *int64, name, driver, accessMode string, defaultScope metadata.ScopePath, showSystemSchemas, showAllDatabases bool) (Connection, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var conn Connection
	err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var err error
		conn, err = db.InsertConnectionWithScopeAndExecutor(ctx, tx, workspaceID, envID, name, driver, accessMode, defaultScope, showSystemSchemas, showAllDatabases)
		return err
	})
	if err != nil {
		return Connection{}, err
	}
	return conn, nil
}

// InsertConnectionWithExecutor inserts a connection and its hierarchy row using
// exec so callers can compose connection creation in a larger transaction.
func (db *DB) InsertConnectionWithExecutor(ctx context.Context, exec bun.IDB, workspaceID int64, envID *int64, name, driver, accessMode string) (Connection, error) {
	return db.InsertConnectionWithScopeAndExecutor(ctx, exec, workspaceID, envID, name, driver, accessMode, "", false, false)
}

// InsertConnectionWithScopeAndExecutor is InsertConnectionWithScope on exec,
// which must be a transaction because the connection and its resource hierarchy
// row belong together.
func (db *DB) InsertConnectionWithScopeAndExecutor(ctx context.Context, exec bun.IDB, workspaceID int64, envID *int64, name, driver, accessMode string, defaultScope metadata.ScopePath, showSystemSchemas, showAllDatabases bool) (Connection, error) {
	resolvedEnvID := int64(0)
	if envID == nil {
		var err error
		resolvedEnvID, err = db.defaultEnvironmentIDWithExecutor(ctx, exec, workspaceID)
		if err != nil {
			return Connection{}, err
		}
	} else {
		resolvedEnvID = *envID
	}

	conn := Connection{
		WorkspaceID:          workspaceID,
		EnvironmentID:        resolvedEnvID,
		Name:                 name,
		Driver:               driver,
		Params:               json.RawMessage(`{}`),
		AccessMode:           accessMode,
		SchemaSnapshotPolicy: SchemaSnapshotPolicyInherit,
		ShowSystemSchemas:    showSystemSchemas,
		ShowAllDatabases:     showAllDatabases,
		DefaultScope:         defaultScope,
		CreatedAt:            time.Now(),
		UpdatedAt:            time.Now(),
	}
	_, err := exec.NewInsert().Model(&conn).Returning("id").Exec(ctx)
	if err != nil {
		return Connection{}, err
	}

	hierarchyOwnerType, hierarchyOwnerID, err := db.workspaceHierarchyOwnerWithExecutor(ctx, exec, workspaceID)
	if err != nil {
		return Connection{}, err
	}

	envRow := map[string]interface{}{
		"child_type":  "connection",
		"child_id":    conn.ID,
		"parent_type": "environment",
		"parent_id":   resolvedEnvID,
		"owner_type":  hierarchyOwnerType,
		"owner_id":    hierarchyOwnerID,
	}
	_, err = exec.NewInsert().TableExpr("resource_hierarchy").Model(&envRow).Ignore().Exec(ctx)
	if err != nil {
		return Connection{}, err
	}

	return conn, nil
}

// GetConnection returns the connection with the given id, or false when it does
// not exist.
func (db *DB) GetConnection(ctx context.Context, id int64) (Connection, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return getConnection(ctx, db.DB, id)
}

func getConnection(ctx context.Context, idb bun.IDB, id int64) (Connection, bool, error) {
	var conn Connection
	err := idb.NewSelect().Model(&conn).Where("id = ?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Connection{}, false, nil
	}
	if err != nil {
		return Connection{}, false, err
	}
	return conn, true, nil
}

// UpdateConnectionWithScopeAndPolicy updates the mutable connection fields.
// Workspace, environment, ownership, and driver are intentionally immutable,
// and the legacy dsn_encrypted column is never touched.
func (db *DB) UpdateConnectionWithScopeAndPolicy(ctx context.Context, id int64, name, accessMode, snapshotPolicy string, defaultScope metadata.ScopePath, showSystemSchemas, showAllDatabases bool) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return updateConnectionSettings(ctx, db.DB, id, name, accessMode, snapshotPolicy, defaultScope, showSystemSchemas, showAllDatabases)
}

func updateConnectionSettings(ctx context.Context, idb bun.IDB, id int64, name, accessMode, snapshotPolicy string, defaultScope metadata.ScopePath, showSystemSchemas, showAllDatabases bool) error {
	_, err := idb.NewUpdate().Model((*Connection)(nil)).
		Set("name = ?", name).
		Set("access_mode = ?", accessMode).
		Set("schema_snapshot_policy = ?", snapshotPolicy).
		Set("default_scope = ?", defaultScope).
		Set("show_system_schemas = ?", showSystemSchemas).
		Set("show_all_databases = ?", showAllDatabases).
		Set("updated_at = ?", time.Now()).
		Where("id = ?", id).
		Exec(ctx)
	return err
}

// NavigatorSettings are the per-connection settings the schema navigator
// applies at read time. SchemaSnapshots is false when the connection policy
// disables snapshots or its organization turned them off.
type NavigatorSettings struct {
	DefaultScope      metadata.ScopePath
	ShowSystemSchemas bool
	ShowAllDatabases  bool
	SchemaSnapshots   bool
}

// GetNavigatorSettings reads a connection's navigator settings in one query.
func (db *DB) GetNavigatorSettings(ctx context.Context, connectionID int64) (NavigatorSettings, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var row struct {
		DefaultScope      metadata.ScopePath `bun:"default_scope"`
		ShowSystemSchemas bool               `bun:"show_system_schemas"`
		ShowAllDatabases  bool               `bun:"show_all_databases"`
		Policy            string             `bun:"schema_snapshot_policy"`
		OrgEnabled        *bool              `bun:"schema_snapshots_enabled"`
	}
	err := db.NewSelect().
		TableExpr("connections AS c").
		ColumnExpr("c.default_scope").
		ColumnExpr("c.show_system_schemas").
		ColumnExpr("c.show_all_databases").
		ColumnExpr("c.schema_snapshot_policy").
		ColumnExpr("o.schema_snapshots_enabled").
		Join("JOIN workspaces AS w ON w.id = c.workspace_id").
		Join("JOIN organizations AS o ON o.id = w.org_id").
		Where("c.id = ?", connectionID).
		Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return NavigatorSettings{}, false, nil
	}
	if err != nil {
		return NavigatorSettings{}, false, err
	}
	return NavigatorSettings{
		DefaultScope:      row.DefaultScope,
		ShowSystemSchemas: row.ShowSystemSchemas,
		ShowAllDatabases:  row.ShowAllDatabases,
		SchemaSnapshots:   row.Policy != SchemaSnapshotPolicyDisabled && (row.OrgEnabled == nil || *row.OrgEnabled),
	}, true, nil
}

// ListOrgConnections returns the connections in every workspace of the
// organization, ordered by id.
func (db *DB) ListOrgConnections(ctx context.Context, orgID int64) ([]Connection, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	var conns []Connection
	err := db.NewSelect().Model(&conns).
		Join("JOIN workspaces AS w ON w.id = connection.workspace_id").
		Where("w.org_id = ?", orgID).
		OrderExpr("connection.id ASC").
		Scan(ctx)
	return conns, err
}

// ListConnectionIDsInWorkspace returns the ids of the workspace's connections,
// narrowed to one environment when environmentID is set.
func (db *DB) ListConnectionIDsInWorkspace(ctx context.Context, workspaceID int64, environmentID *int64) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var ids []int64
	query := db.NewSelect().Model((*Connection)(nil)).Column("id").Where("workspace_id = ?", workspaceID)
	if environmentID != nil {
		query = query.Where("environment_id = ?", *environmentID)
	}
	err := query.OrderExpr("id ASC").Scan(ctx, &ids)
	return ids, err
}

// UpdateConnectionStructured replaces the connection's parameters and its TLS
// and SSH configuration. A missing connection is not an error.
func (db *DB) UpdateConnectionStructured(ctx context.Context, id int64, params, tlsConfig, sshConfig json.RawMessage) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return updateConnectionStructured(ctx, db.DB, id, params, tlsConfig, sshConfig)
}

func updateConnectionStructured(ctx context.Context, idb bun.IDB, id int64, params, tlsConfig, sshConfig json.RawMessage) error {
	_, err := idb.NewUpdate().Model((*Connection)(nil)).
		Set("params = ?", rawJSONValue(params)).
		Set("tls_config = ?", rawJSONValue(tlsConfig)).
		Set("ssh_config = ?", rawJSONValue(sshConfig)).
		Set("updated_at = ?", time.Now()).
		Where("id = ?", id).
		Exec(ctx)
	return err
}

func rawJSONValue(value json.RawMessage) any {
	if len(value) == 0 {
		return nil
	}
	return string(value)
}

// ClearLegacyConnectionColumns drops the legacy encrypted columns of a
// connection whose structured configuration was re-entered.
func (db *DB) ClearLegacyConnectionColumns(ctx context.Context, id int64) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return clearLegacyConnectionColumns(ctx, db.DB, id)
}

func clearLegacyConnectionColumns(ctx context.Context, idb bun.IDB, id int64) error {
	_, err := idb.NewUpdate().Model((*Connection)(nil)).
		Set("dsn_encrypted = NULL").
		Set("tls_config_encrypted = NULL").
		Set("ssh_config_encrypted = NULL").
		Where("id = ?", id).
		Exec(ctx)
	return err
}

// ListConnectionsPage returns one page of the connections that match params. It
// applies no permission filter.
func (db *DB) ListConnectionsPage(ctx context.Context, params ListConnectionsParams) (pagination.Page[Connection], error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	params = normalizeConnectionListParams(params)

	query := db.NewSelect().Model((*Connection)(nil)).Where("workspace_id = ?", params.WorkspaceID)
	countQuery := db.NewSelect().Model((*Connection)(nil)).Where("workspace_id = ?", params.WorkspaceID)

	if params.Search != "" {
		searchTerm := "%" + strings.ToLower(params.Search) + "%"
		query = query.Where("LOWER(name) LIKE ?", searchTerm)
		countQuery = countQuery.Where("LOWER(name) LIKE ?", searchTerm)
	}
	if params.EnvironmentID != nil {
		query = query.Where("environment_id = ?", *params.EnvironmentID)
		countQuery = countQuery.Where("environment_id = ?", *params.EnvironmentID)
	}
	if params.Driver != "" {
		query = query.Where("driver = ?", params.Driver)
		countQuery = countQuery.Where("driver = ?", params.Driver)
	}
	if params.AccessMode != "" {
		query = query.Where("access_mode = ?", params.AccessMode)
		countQuery = countQuery.Where("access_mode = ?", params.AccessMode)
	}

	total, err := countQuery.Count(ctx)
	if err != nil {
		return pagination.Page[Connection]{}, err
	}

	var items []Connection
	err = query.
		OrderExpr(fmt.Sprintf("%s %s, id %s", connectionSortColumn(params.Sort), sqlSortDirection(params.Order), sqlSortDirection(params.Order))).
		Limit(params.PageSize).
		Offset((params.Page-1)*params.PageSize).
		Scan(ctx, &items)
	if err != nil {
		return pagination.Page[Connection]{}, err
	}

	return pagination.Page[Connection]{
		Items:    items,
		Page:     params.Page,
		PageSize: params.PageSize,
		Total:    total,
	}, nil
}

// ListAccessibleConnections returns connections in workspaceID that accountID can
// discover within scope.
func (db *DB) ListAccessibleConnections(ctx context.Context, accountID, orgID, workspaceID int64, scope access.DiscoveryScope) ([]Connection, error) {
	if scope.Empty() {
		return []Connection{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	d := newDiscovery(accountID, orgID, scope)
	q := concatFragments(
		d.principals(),
		fragment(`
SELECT DISTINCT c.*
FROM connections c
WHERE c.workspace_id = ?
  AND `, workspaceID),
		d.connectionVisible(workspaceID),
		fragment("\nORDER BY c.name ASC"),
	)

	var conns []Connection
	err := db.NewRaw(q.text, q.args...).Scan(ctx, &conns)
	return conns, err
}

// ConnectionLabel names a connection and where it is, without its configuration.
type ConnectionLabel struct {
	Driver          string
	Operations      []string `bun:"-"`
	NativeExecution bool     `bun:"-"`
	ID              int64
	Name            string
	WorkspaceName   string
	EnvironmentName string
}

// ListConnectionLabels returns the labels of those connections in ids that belong
// to an org-owned workspace of orgID, ordered by workspace, environment and name.
// It checks no permission.
func (db *DB) ListConnectionLabels(ctx context.Context, orgID int64, ids []int64) ([]ConnectionLabel, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var labels []ConnectionLabel
	err := db.NewSelect().
		TableExpr("connections AS c").
		ColumnExpr("c.id, c.name, c.driver, w.name AS workspace_name, e.name AS environment_name").
		Join("JOIN workspaces AS w ON w.id = c.workspace_id").
		Join("JOIN environments AS e ON e.id = c.environment_id").
		Where("w.owner_type = 'org' AND w.org_id = ?", orgID).
		Where("c.id IN (?)", bun.List(ids)).
		OrderExpr("w.name, e.name, c.name, c.id").
		Scan(ctx, &labels)
	return labels, err
}

// ListConnectionIDsByEnvironment returns the IDs of all connections tagged to the given environment.
// Used before environment deletion to know which connection ancestry caches need invalidation.
func (db *DB) ListConnectionIDsByEnvironment(ctx context.Context, envID int64) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var ids []int64
	err := db.NewSelect().
		TableExpr("connections").
		ColumnExpr("id").
		Where("environment_id = ?", envID).
		Scan(ctx, &ids)
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// DeleteConnection deletes the connection and its resource hierarchy row in one
// transaction. Callers must invalidate the cached ancestry.
func (db *DB) DeleteConnection(ctx context.Context, id int64) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewDelete().Model((*Connection)(nil)).Where("id = ?", id).Exec(ctx); err != nil {
			return err
		}

		_, err := tx.NewDelete().TableExpr("resource_hierarchy").
			Where("child_type = 'connection' AND child_id = ?", id).
			Exec(ctx)
		return err
	})
}

func normalizeConnectionListParams(params ListConnectionsParams) ListConnectionsParams {
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize < 1 {
		params.PageSize = 25
	}
	if params.Sort == "" {
		params.Sort = "created_at"
	}
	switch params.Sort {
	case "name", "driver", "created_at":
	default:
		params.Sort = "created_at"
	}
	switch params.Order {
	case "asc", "desc":
	default:
		params.Order = "desc"
	}
	params.Search = strings.TrimSpace(params.Search)
	params.Driver = strings.TrimSpace(params.Driver)
	params.AccessMode = strings.TrimSpace(params.AccessMode)
	return params
}

func connectionSortColumn(sort string) string {
	switch sort {
	case "name":
		return "name"
	case "driver":
		return "driver"
	default:
		return "created_at"
	}
}
