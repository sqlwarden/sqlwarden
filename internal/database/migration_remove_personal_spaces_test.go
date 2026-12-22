package database

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/assert"
)

// Workspace 10 belongs to the org; workspace 11 is a personal space. Each has
// the same set of dependents so the assertions can compare survivors.
const migration47Seed = `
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
			(30, 10, 20, 'Org', 'sqlite', 'open', 'inherit', '', FALSE, FALSE),
			(31, 11, 21, 'Space', 'sqlite', 'open', 'inherit', '', FALSE, FALSE);
		INSERT INTO connection_secrets (connection_id, name, source, value_encrypted, key_id) VALUES
			(30, 'password', 'stored', 'x', 'k'),
			(31, 'password', 'stored', 'x', 'k');
		INSERT INTO schema_snapshots (id, connection_id, org_id, dialect, database_name, status, is_active, directory_data, generated_at) VALUES
			('snap-org', 30, 1, 'sqlite', 'main', 'ready', TRUE, {{blob}}, CURRENT_TIMESTAMP),
			('snap-space', 31, 1, 'sqlite', 'main', 'ready', TRUE, {{blob}}, CURRENT_TIMESTAMP);
		INSERT INTO schema_snapshot_objects (snapshot_id, scope, kind, name, object_data) VALUES
			('snap-org', 'main', 'table', 't', {{blob}}),
			('snap-space', 'main', 'table', 't', {{blob}});
		INSERT INTO schema_snapshot_relationships (snapshot_id, scope, relationship_data) VALUES
			('snap-org', 'main', {{blob}}),
			('snap-space', 'main', {{blob}});
		INSERT INTO schema_objects (connection_id, scope, kind, name, object_data, fetched_at) VALUES
			(30, 'main', 'table', 't', {{blob}}, CURRENT_TIMESTAMP),
			(31, 'main', 'table', 't', {{blob}}, CURRENT_TIMESTAMP);
		INSERT INTO schema_relationships (connection_id, scope, data, fetched_at) VALUES
			(30, 'main', {{blob}}, CURRENT_TIMESTAMP),
			(31, 'main', {{blob}}, CURRENT_TIMESTAMP);
		INSERT INTO schema_nodes (connection_id, parent_path, folder, children_data, fetched_at) VALUES
			(30, '', 'databases', {{blob}}, CURRENT_TIMESTAMP),
			(31, '', 'databases', {{blob}}, CURRENT_TIMESTAMP);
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
		INSERT INTO teams (id, org_id, slug, name) VALUES (80, 1, 'team', 'Team');
		INSERT INTO workspace_teams (workspace_id, team_id) VALUES (10, 80), (11, 80);
		INSERT INTO roles (id, org_id, workspace_id, name, description, scope_type, is_builtin) VALUES
			(40, 1, 10, 'Workspace Admin', '', 'workspace', TRUE),
			(41, 1, 11, 'Workspace Admin', '', 'workspace', TRUE);
		INSERT INTO role_permissions (role_id, permission) VALUES (40, 'ws:read'), (41, 'ws:read');
		INSERT INTO role_bindings (id, org_id, role_id, subject_type, subject_id, resource_type, resource_id) VALUES
			(50, 1, 40, 'account', 1, 'workspace', 10),
			(51, 1, 41, 'account', 1, 'workspace', 11),
			(52, 1, 40, 'account', 1, 'environment', 21),
			(53, 1, 40, 'account', 1, 'connection', 31);
		INSERT INTO resource_hierarchy (child_type, child_id, parent_type, parent_id, owner_type, owner_id) VALUES
			('workspace', 10, 'org', 1, 'org', 1),
			('environment', 20, 'workspace', 10, 'org', 1),
			('connection', 30, 'environment', 20, 'org', 1),
			('environment', 21, 'workspace', 11, 'space', 1),
			('connection', 31, 'environment', 21, 'space', 1);
`

func TestMigration47RemovesPersonalSpacesAndKeepsOrgWorkspaces(t *testing.T) {
	blobLiteral := map[string]string{"postgres": `'\x7B7D'`, "sqlite": `X'7B7D'`}

	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			ctx := context.Background()
			db := newTestDBAtVersion(t, driver, 46)
			if _, err := db.ExecContext(ctx, strings.ReplaceAll(migration47Seed, "{{blob}}", blobLiteral[driver])); err != nil {
				t.Fatal(err)
			}

			if err := db.MigrateUp(); err != nil {
				t.Fatal(err)
			}

			survivors := []struct {
				table, column, want string
			}{
				{"workspaces", "id", "10"},
				{"environments", "id", "20"},
				{"connections", "id", "30"},
				{"connection_secrets", "connection_id", "30"},
				{"schema_snapshots", "id", "snap-org"},
				{"schema_snapshot_objects", "snapshot_id", "snap-org"},
				{"schema_snapshot_relationships", "snapshot_id", "snap-org"},
				{"schema_nodes", "connection_id", "30"},
				{"schema_objects", "connection_id", "30"},
				{"schema_relationships", "connection_id", "30"},
				{"query_history", "connection_id", "30"},
				{"query_favorites", "workspace_id", "10"},
				{"workspace_files", "id", "60"},
				{"workspace_file_contents", "id", "70"},
				{"workspace_file_content_deletions", "content_id", "70"},
				{"jobs", "id", "job-org"},
				{"job_events", "id", "ev-org"},
				{"workspace_members", "workspace_id", "10"},
				{"workspace_teams", "workspace_id", "10"},
				{"roles", "id", "40"},
				{"role_permissions", "role_id", "40"},
				{"role_bindings", "id", "50"},
			}
			for _, tc := range survivors {
				got := queryRowsAsText(t, db, "SELECT CAST("+tc.column+" AS TEXT) FROM "+tc.table+" ORDER BY 1")
				if !reflect.DeepEqual(got, []string{tc.want}) {
					t.Errorf("%s.%s = %v, want only the org-owned row %s", tc.table, tc.column, got, tc.want)
				}
			}

			hierarchy := queryRowsAsText(t, db, "SELECT child_type || ' ' || child_id || ' ' || owner_type FROM resource_hierarchy ORDER BY child_id")
			assert.Equal(t, strings.Join(hierarchy, ","), "workspace 10 org,environment 20 org,connection 30 org")

			for _, definition := range databaseSnapshot(t, db) {
				if strings.Contains(definition, "workspaces_space_name_unique") {
					t.Errorf("personal space index survived: %s", definition)
				}
			}

			assertMigrateUpChangesNothing(t, db)
		})
	}
}
