package database

import (
	"context"
	"testing"

	"github.com/sqlwarden/internal/assert"
)

func TestMigrateUpFromVersion40DropsSchemaSyncJobsAndLazyThreshold(t *testing.T) {
	const countThresholdColumns = "SELECT COUNT(*) FROM pragma_table_info('instance_settings') WHERE name = 'schema_lazy_threshold'"

	ctx := context.Background()
	db := newTestDBAtVersion(t, "sqlite", 40)

	_, err := db.ExecContext(ctx, `INSERT INTO jobs (id, type, visibility, status, run_at) VALUES
		('legacy-sync', 'schema_sync', 'internal', 'queued', CURRENT_TIMESTAMP),
		('other-job', 'query_export', 'user', 'queued', CURRENT_TIMESTAMP)`)
	assert.Nil(t, err)
	var columns int
	assert.Nil(t, db.QueryRowContext(ctx, countThresholdColumns).Scan(&columns))
	assert.Equal(t, columns, 1)

	assert.Nil(t, db.MigrateUp())

	var syncJobs, otherJobs int
	assert.Nil(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs WHERE type = 'schema_sync'").Scan(&syncJobs))
	assert.Nil(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs WHERE id = 'other-job'").Scan(&otherJobs))
	assert.Equal(t, syncJobs, 0)
	assert.Equal(t, otherJobs, 1)

	assert.Nil(t, db.QueryRowContext(ctx, countThresholdColumns).Scan(&columns))
	assert.Equal(t, columns, 0)
}
