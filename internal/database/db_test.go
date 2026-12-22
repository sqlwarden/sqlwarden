package database

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/sqlwarden/internal/assert"
)

func newRawPostgresTestDSN(t *testing.T) string {
	t.Helper()

	dbName := fmt.Sprintf("internal_database_raw_%d", atomic.AddUint64(&pgTestDBCounter, 1))

	pgTemplateCloneMu.Lock()
	_, err := pgAdminDB.ExecContext(context.Background(), fmt.Sprintf("CREATE DATABASE %s", dbName))
	pgTemplateCloneMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	dsn := trimPostgresScheme(dsnWithDatabase("postgres://"+pgAdminDSN, dbName))
	t.Cleanup(func() {
		pgTemplateCloneMu.Lock()
		defer pgTemplateCloneMu.Unlock()
		_, _ = pgAdminDB.ExecContext(context.Background(),
			"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()",
			dbName)
		_, err := pgAdminDB.ExecContext(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS %s", dbName))
		if err != nil {
			t.Error(err)
		}
	})

	return dsn
}

func TestNew(t *testing.T) {
	drivers := []struct {
		name   string
		driver string
	}{
		{"PostgreSQL", "postgres"},
		{"SQLite", "sqlite"},
	}

	for _, tc := range drivers {
		t.Run(tc.name+": Creates DB connection pool", func(t *testing.T) {
			dsn := "test.db"
			if tc.driver == "sqlite" {
				defer os.Remove(dsn)
			} else {
				dsn = newRawPostgresTestDSN(t)
			}

			db, err := New(tc.driver, dsn, slog.New(slog.NewTextHandler(io.Discard, nil)))
			assert.Nil(t, err)
			assert.NotNil(t, db)
			assert.NotNil(t, db.DB)
			defer db.Close()

			err = db.Ping()
			assert.Nil(t, err)

			expectedMaxOpen := 25
			if tc.driver == "sqlite" {
				expectedMaxOpen = 1
			}
			assert.Equal(t, expectedMaxOpen, db.DB.DB.Stats().MaxOpenConnections)
		})

		t.Run("Fails with invalid DSN", func(t *testing.T) {
			dsn := "fake_user:fake_pass@127.0.0.1:1/fake_db?sslmode=disable"

			db, err := New("postgres", dsn, slog.New(slog.NewTextHandler(io.Discard, nil)))
			assert.NotNil(t, err)
			assert.Nil(t, db)
		})
	}
}

func TestMigrateUp(t *testing.T) {
	drivers := []struct {
		name   string
		driver string
	}{
		{"PostgreSQL", "postgres"},
		{"SQLite", "sqlite"},
	}

	for _, tc := range drivers {
		t.Run(tc.name+": Applies all up migrations", func(t *testing.T) {
			dsn := "test.db"
			if tc.driver == "sqlite" {
				defer os.Remove(dsn)
			} else {
				dsn = newRawPostgresTestDSN(t)
			}

			db, err := New(tc.driver, dsn, slog.New(slog.NewTextHandler(io.Discard, nil)))
			assert.Nil(t, err)
			assert.NotNil(t, db)
			defer db.Close()

			err = db.MigrateUp()
			assert.Nil(t, err)

			var version int
			err = db.NewSelect().ColumnExpr("version").TableExpr("schema_migrations").Limit(1).Scan(context.Background(), &version)
			assert.Nil(t, err)
			assert.Equal(t, version, int(CoreMigrationVersion))

			assertMigrateUpChangesNothing(t, db)
		})
	}
}

func TestMigrateUpAddsQueryCursorPageSizeAfterVersion29(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "version-29.db")
	db, err := New("sqlite", dsn, slog.New(slog.NewTextHandler(io.Discard, nil)))
	assert.Nil(t, err)
	assert.NotNil(t, db)
	defer db.Close()

	assert.Nil(t, db.MigrateUp())
	_, err = db.ExecContext(context.Background(), "ALTER TABLE instance_settings DROP COLUMN query_cursor_page_size")
	assert.Nil(t, err)
	_, err = db.ExecContext(context.Background(), "ALTER TABLE instance_settings RENAME COLUMN base_url TO public_url")
	assert.Nil(t, err)
	_, err = db.ExecContext(context.Background(), `
		DROP TABLE connection_secrets;
		ALTER TABLE organizations ADD COLUMN mask_connection_credentials_on_edit INTEGER NOT NULL DEFAULT 0;
		ALTER TABLE organizations DROP COLUMN allow_connection_secret_reveal;
		ALTER TABLE connections DROP COLUMN params;
		ALTER TABLE connections DROP COLUMN tls_config;
		ALTER TABLE connections DROP COLUMN ssh_config;
		ALTER TABLE instance_settings DROP COLUMN query_history_mode;
		ALTER TABLE instance_settings DROP COLUMN query_history_retention_count;
		ALTER TABLE instance_settings DROP COLUMN query_history_retention_count_max;
		ALTER TABLE instance_settings DROP COLUMN query_favorites_mode;
		ALTER TABLE instance_settings DROP COLUMN sqlite_local_targets_enabled;
		ALTER TABLE instance_settings DROP COLUMN sqlite_memory_targets_enabled;
		ALTER TABLE organization_runtime_settings DROP COLUMN query_history_mode;
		ALTER TABLE organization_runtime_settings DROP COLUMN query_history_retention_count;
		ALTER TABLE organization_runtime_settings DROP COLUMN query_favorites_mode;
		DROP TABLE query_history;
		DROP TABLE query_favorites;
		ALTER TABLE connections DROP COLUMN tls_config_encrypted;
		ALTER TABLE connections DROP COLUMN ssh_config_encrypted;
		ALTER TABLE connections DROP COLUMN show_system_schemas;
		ALTER TABLE connections DROP COLUMN show_all_databases;
		DROP TABLE schema_nodes;
		DROP TABLE schema_objects;
		DROP TABLE schema_relationships;
		ALTER TABLE instance_settings ADD COLUMN schema_snapshot_freshness_seconds INTEGER NOT NULL DEFAULT 86400;
		ALTER TABLE organization_runtime_settings ADD COLUMN schema_snapshot_freshness_seconds INTEGER;
		ALTER TABLE instance_settings ADD COLUMN personal_spaces_enabled BOOLEAN NOT NULL DEFAULT TRUE;
		DROP TABLE audit_events;
		ALTER TABLE auth_sessions DROP COLUMN assurance;
		ALTER TABLE auth_sessions DROP COLUMN auth_method;
	`)
	assert.Nil(t, err)
	_, err = db.ExecContext(context.Background(), "UPDATE schema_migrations SET version = 29, dirty = 0")
	assert.Nil(t, err)

	assert.Nil(t, db.MigrateUp())
	var pageSize int
	err = db.NewSelect().TableExpr("instance_settings").ColumnExpr("query_cursor_page_size").Where("id = 1").Scan(context.Background(), &pageSize)
	assert.Nil(t, err)
	assert.Equal(t, pageSize, DefaultQueryCursorPageSize)
}

func TestSQLSortDirectionUsesOnlyLiteralTokens(t *testing.T) {
	assert.Equal(t, "ASC", sqlSortDirection("asc"))
	assert.Equal(t, "DESC", sqlSortDirection("desc"))
	assert.Equal(t, "DESC", sqlSortDirection("desc; DROP TABLE accounts"))
}
