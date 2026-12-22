package database

import (
	"context"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
)

const (
	oldOwnerDescription          = "Full organization owner access, including all organization, workspace, environment, connection, and policy permissions."
	newOwnerDescription          = "Full organization owner access, including all organization, workspace, environment, connection, role, and role assignment permissions."
	oldWorkspaceAdminDescription = "Full workspace administration access, including shared files, workspace updates, environments, connections, queries, and workspace policies."
	newWorkspaceAdminDescription = "Full workspace administration access, including shared files, workspace updates, environments, connections, queries, roles, and role assignments."
)

// Roles 40 and 41 are the only ones migration 48 may change. Each other role
// misses exactly one of the conditions the migration matches on.
const migration48Seed = `
		INSERT INTO accounts (id, email, name) VALUES (1, 'owner@example.com', 'Owner');
		INSERT INTO organizations (id, slug, name) VALUES (1, 'migration-48', 'Migration 48'), (2, 'edited', 'Edited');
		INSERT INTO org_members (org_id, account_id) VALUES (1, 1);
		INSERT INTO workspaces (id, org_id, owner_type, owner_id, name, description) VALUES
			(10, 1, 'org', 1, 'Main', ''),
			(11, 1, 'org', 1, 'Second', '');
		INSERT INTO roles (id, org_id, workspace_id, name, description, scope_type, is_builtin, updated_at) VALUES
			(40, 1, NULL, 'Owner', '{{old_owner}}', 'org', TRUE, '2026-01-02 03:04:05'),
			(41, 1, 10, 'Workspace Admin', '{{old_admin}}', 'workspace', TRUE, '2026-01-02 03:04:05'),
			(42, 1, NULL, 'Administrator', '{{old_owner}}', 'org', TRUE, '2026-01-02 03:04:05'),
			(43, 1, NULL, 'Custom owner', '{{old_owner}}', 'org', FALSE, '2026-01-02 03:04:05'),
			(44, 1, 10, 'Custom admin', '{{old_admin}}', 'workspace', FALSE, '2026-01-02 03:04:05'),
			(45, 1, 11, 'Owner', '{{old_owner}}', 'workspace', FALSE, '2026-01-02 03:04:05'),
			(46, 1, 11, 'Workspace Admin', '{{old_admin}}', 'workspace', FALSE, '2026-01-02 03:04:05'),
			(47, 2, NULL, 'Owner', 'Edited by an operator', 'org', TRUE, '2026-01-02 03:04:05'),
			(48, 2, NULL, 'Custom new text', '{{new_owner}}', 'org', FALSE, '2026-01-02 03:04:05');
		INSERT INTO role_permissions (role_id, permission) VALUES
			(40, 'policy:read'), (40, 'policy:modify'), (41, 'policy:read'), (43, 'org:read'), (44, 'ws:read');
		INSERT INTO role_bindings (id, org_id, role_id, subject_type, subject_id, resource_type, resource_id) VALUES
			(50, 1, 40, 'account', 1, 'org', 1),
			(51, 1, 41, 'account', 1, 'workspace', 10),
			(52, 1, 43, 'account', 1, 'org', 1);
`

func newMigration48TestDB(t *testing.T, driver string) *DB {
	t.Helper()
	db := newTestDBAtVersion(t, driver, 47)
	seed := strings.NewReplacer(
		"{{old_owner}}", oldOwnerDescription,
		"{{new_owner}}", newOwnerDescription,
		"{{old_admin}}", oldWorkspaceAdminDescription,
	).Replace(migration48Seed)
	if _, err := db.ExecContext(context.Background(), seed); err != nil {
		t.Fatal(err)
	}
	return db
}

func migrateTestDBToVersion(t *testing.T, db *DB, version uint) {
	t.Helper()
	migrateTo := map[string]func(*testing.T, string, uint){
		"postgres": migratePostgresToVersion,
		"sqlite":   migrateSQLiteToVersion,
	}
	migrateTo[db.driver](t, db.dsn, version)
}

// snapshotWithoutVersion returns every definition and row except the recorded
// migration version, which changes with each migration.
func snapshotWithoutVersion(t *testing.T, db *DB) string {
	t.Helper()
	var kept []string
	for _, line := range databaseSnapshot(t, db) {
		if !strings.HasPrefix(line, "schema_migrations: ") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

func roleDescription(t *testing.T, db *DB, id int64) string {
	t.Helper()
	var description string
	if err := db.NewSelect().TableExpr("roles").Column("description").Where("id = ?", id).Scan(context.Background(), &description); err != nil {
		t.Fatal(err)
	}
	return description
}

func TestMigration48RewordsOnlyUneditedBuiltinRoles(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newMigration48TestDB(t, driver)
			before := snapshotWithoutVersion(t, db)

			migrateTestDBToVersion(t, db, 48)

			assert.Equal(t, roleDescription(t, db, 40), newOwnerDescription)
			assert.Equal(t, roleDescription(t, db, 41), newWorkspaceAdminDescription)
			for _, id := range []int64{42, 43, 45} {
				assert.Equal(t, roleDescription(t, db, id), oldOwnerDescription)
			}
			for _, id := range []int64{44, 46} {
				assert.Equal(t, roleDescription(t, db, id), oldWorkspaceAdminDescription)
			}
			assert.Equal(t, roleDescription(t, db, 47), "Edited by an operator")

			// Undoing the two expected edits must give back the whole old
			// database, which covers permissions and role assignments.
			if _, err := db.ExecContext(context.Background(), `
				UPDATE roles SET description = ? WHERE id = 40;
				UPDATE roles SET description = ? WHERE id = 41;`,
				oldOwnerDescription, oldWorkspaceAdminDescription); err != nil {
				t.Fatal(err)
			}
			assert.Equal(t, snapshotWithoutVersion(t, db), before)
		})
	}
}

func TestMigration48DownRestoresOldDescriptions(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newMigration48TestDB(t, driver)
			before := snapshotWithoutVersion(t, db)

			migrateTestDBToVersion(t, db, 48)
			assert.Equal(t, roleDescription(t, db, 40), newOwnerDescription)
			migrateTestDBToVersion(t, db, 47)

			assert.Equal(t, snapshotWithoutVersion(t, db), before)
		})
	}
}

// New organizations and workspaces get their text from internal/access, so an
// upgraded database must end with the same text.
func TestMigratedBuiltinRoleDescriptionsMatchSeededOnes(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			db := newMigration48TestDB(t, driver)
			if err := db.MigrateUp(); err != nil {
				t.Fatal(err)
			}
			assert.Equal(t, roleDescription(t, db, 40), access.OrgBuiltinRoleDescriptions[access.BuiltinOrgOwnerRole])
			assert.Equal(t, roleDescription(t, db, 41), access.WorkspaceBuiltinRoleDescriptions[access.BuiltinWorkspaceAdminRole])
			assertMigrateUpChangesNothing(t, db)
		})
	}
}
