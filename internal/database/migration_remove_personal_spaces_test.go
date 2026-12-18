package database

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/sqlwarden/internal/assert"
)

func TestMigration47SQLiteRemovesPersonalSpacesAndKeepsOrgWorkspaces(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "migration-47.db")
	migrateSQLiteToVersion(t, path, 46)

	db, err := New("sqlite", path, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Workspace 10 belongs to the org; workspace 11 is a personal space. Each
	// has the same set of dependents so the assertions can compare survivors.
	_, err = db.ExecContext(ctx, `
		INSERT INTO accounts (id, email, name) VALUES (1, 'owner@example.com', 'Owner');
		INSERT INTO organizations (id, slug, name) VALUES (1, 'migration-47', 'Migration 47');
		INSERT INTO org_members (org_id, account_id) VALUES (1, 1);
		INSERT INTO workspaces (id, org_id, owner_type, owner_id, name, description) VALUES
			(10, 1, 'org', 1, 'Main', ''),
			(11, NULL, 'space', 1, 'Main', '');
		INSERT INTO environments (id, workspace_id, name, description) VALUES
			(20, 10, 'Default', ''),
			(21, 11, 'Default', '');
		INSERT INTO connections (id, workspace_id, environment_id, name, driver, access_mode, schema_snapshot_policy, default_scope, show_system_schemas, show_all_databases) VALUES
			(30, 10, 20, 'Org', 'sqlite', 'open', 'inherit', '', 0, 0),
			(31, 11, 21, 'Space', 'sqlite', 'open', 'inherit', '', 0, 0);
		INSERT INTO connection_secrets (connection_id, name, source, value_encrypted, key_id) VALUES
			(30, 'password', 'stored', 'x', 'k'),
			(31, 'password', 'stored', 'x', 'k');
		INSERT INTO schema_snapshots (id, connection_id, org_id, dialect, database_name, status, is_active, directory_data, generated_at) VALUES
			('snap-org', 30, 1, 'sqlite', 'main', 'ready', 1, X'7B7D', CURRENT_TIMESTAMP),
			('snap-space', 31, 1, 'sqlite', 'main', 'ready', 1, X'7B7D', CURRENT_TIMESTAMP);
		INSERT INTO schema_nodes (connection_id, parent_path, folder, children_data, fetched_at) VALUES
			(30, '', 'databases', X'5B5D', CURRENT_TIMESTAMP),
			(31, '', 'databases', X'5B5D', CURRENT_TIMESTAMP);
		INSERT INTO query_history (connection_id, account_id, sql_text, status) VALUES
			(30, 1, 'SELECT 1', 'ok'),
			(31, 1, 'SELECT 1', 'ok');
		INSERT INTO query_favorites (workspace_id, account_id, connection_id, name, sql_text) VALUES
			(10, 1, 30, 'Favorite', 'SELECT 1'),
			(11, 1, 31, 'Favorite', 'SELECT 1');
		INSERT INTO workspace_files (id, workspace_id, visibility, object_type, name, created_by, updated_by) VALUES
			(60, 10, 'shared', 'file', 'a.sql', 1, 1),
			(61, 11, 'shared', 'file', 'a.sql', 1, 1);
		INSERT INTO workspace_file_contents (id, file_id, version, storage_key, content_hash, size_bytes, created_by) VALUES
			(70, 60, 1, 'org-key', 'h', 1, 1),
			(71, 61, 1, 'space-key', 'h', 1, 1);
		INSERT INTO workspace_file_content_deletions (content_id, storage_backend_id, storage_key) VALUES
			(70, 'local', 'org-key'),
			(71, 'local', 'space-key');
		INSERT INTO jobs (id, type, visibility, status, run_at, workspace_id) VALUES
			('job-org', 'query_export', 'user', 'queued', CURRENT_TIMESTAMP, 10),
			('job-space', 'query_export', 'user', 'queued', CURRENT_TIMESTAMP, 11);
		INSERT INTO job_events (id, job_id, level, code, message) VALUES
			('ev-org', 'job-org', 'info', 'queued', 'queued'),
			('ev-space', 'job-space', 'info', 'queued', 'queued');
		INSERT INTO workspace_members (workspace_id, account_id) VALUES (10, 1), (11, 1);
		INSERT INTO roles (id, org_id, workspace_id, name, description, scope_type, is_builtin) VALUES
			(40, 1, 10, 'Workspace Admin', '', 'workspace', 1),
			(41, 1, 11, 'Workspace Admin', '', 'workspace', 1);
		INSERT INTO role_permissions (role_id, permission) VALUES (40, 'ws:read'), (41, 'ws:read');
		INSERT INTO role_bindings (id, org_id, role_id, subject_type, subject_id, resource_type, resource_id) VALUES
			(50, 1, 40, 'account', 1, 'workspace', 10),
			(51, 1, 41, 'account', 1, 'workspace', 11);
		INSERT INTO resource_hierarchy (child_type, child_id, parent_type, parent_id, owner_type, owner_id) VALUES
			('workspace', 10, 'org', 1, 'org', 1),
			('environment', 20, 'workspace', 10, 'org', 1),
			('connection', 30, 'environment', 20, 'org', 1),
			('environment', 21, 'workspace', 11, 'space', 1),
			('connection', 31, 'environment', 21, 'space', 1);
	`)
	if err != nil {
		t.Fatal(err)
	}

	if err := db.MigrateUp(); err != nil {
		t.Fatal(err)
	}

	counts := map[string]string{
		"workspaces":                       "SELECT COUNT(*) FROM workspaces",
		"environments":                     "SELECT COUNT(*) FROM environments",
		"connections":                      "SELECT COUNT(*) FROM connections",
		"connection_secrets":               "SELECT COUNT(*) FROM connection_secrets",
		"schema_snapshots":                 "SELECT COUNT(*) FROM schema_snapshots",
		"schema_nodes":                     "SELECT COUNT(*) FROM schema_nodes",
		"query_history":                    "SELECT COUNT(*) FROM query_history",
		"query_favorites":                  "SELECT COUNT(*) FROM query_favorites",
		"workspace_files":                  "SELECT COUNT(*) FROM workspace_files",
		"workspace_file_contents":          "SELECT COUNT(*) FROM workspace_file_contents",
		"workspace_file_content_deletions": "SELECT COUNT(*) FROM workspace_file_content_deletions",
		"jobs":                             "SELECT COUNT(*) FROM jobs",
		"job_events":                       "SELECT COUNT(*) FROM job_events",
		"workspace_members":                "SELECT COUNT(*) FROM workspace_members",
		"roles":                            "SELECT COUNT(*) FROM roles",
		"role_permissions":                 "SELECT COUNT(*) FROM role_permissions",
		"role_bindings":                    "SELECT COUNT(*) FROM role_bindings",
	}
	for table, query := range counts {
		var n int
		assert.Nil(t, db.QueryRowContext(ctx, query).Scan(&n))
		if n != 1 {
			t.Errorf("%s: got %d rows, want only the org-owned row", table, n)
		}
	}

	var spaceRows int
	assert.Nil(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM workspaces WHERE owner_type <> 'org'").Scan(&spaceRows))
	assert.Equal(t, spaceRows, 0)
	assert.Nil(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM resource_hierarchy WHERE owner_type <> 'org'").Scan(&spaceRows))
	assert.Equal(t, spaceRows, 0)
	var hierarchy int
	assert.Nil(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM resource_hierarchy").Scan(&hierarchy))
	assert.Equal(t, hierarchy, 3)

	var index int
	assert.Nil(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'workspaces_space_name_unique'").Scan(&index))
	assert.Equal(t, index, 0)
}
