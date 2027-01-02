package database

import (
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
)

func TestMCPPolicyMigration(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			ctx := t.Context()
			db := newTestDBAtVersion(t, driver, 51)
			_, err := db.ExecContext(ctx, `INSERT INTO organizations (id,slug,name) VALUES (11,'old','Old'),(12,'empty','Empty')`)
			assert.Nil(t, err)
			_, err = db.ExecContext(ctx, `INSERT INTO organization_runtime_settings(org_id,query_max_result_rows) VALUES (11,42)`)
			assert.Nil(t, err)
			for round := range 2 {
				assert.Nil(t, db.MigrateUp())
				for _, id := range []int64{11, 12} {
					got, err := db.MCPPolicy(ctx, id)
					assert.Nil(t, err)
					if got != (access.MCPPolicy{MaxLifetimeDays: 366}) {
						t.Fatal(got)
					}
				}
				if round == 0 {
					if driver == "sqlite" {
						migrateSQLiteToVersion(t, db.dsn, 51)
					} else {
						migratePostgresToVersion(t, db.dsn, 51)
					}
					if _, err := db.MCPPolicy(ctx, 11); err == nil {
						t.Fatal("rollback retained MCP settings")
					}
				}
			}
			row, found, err := db.GetOrganizationRuntimeSettings(ctx, 11)
			assert.Nil(t, err)
			if !found || row.QueryMaxResultRows == nil || *row.QueryMaxResultRows != 42 {
				t.Fatal("lost override")
			}
			assertMigrateUpChangesNothing(t, db)
		})
	}
}
