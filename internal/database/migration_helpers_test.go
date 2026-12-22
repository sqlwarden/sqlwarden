package database

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/sqlwarden/assets"
	"github.com/sqlwarden/internal/assert"
)

// newTestDBAtVersion opens an otherwise empty database migrated only to version.
func newTestDBAtVersion(t *testing.T, driver string, version uint) *DB {
	t.Helper()
	var dsn string
	switch driver {
	case "postgres":
		dsn = newRawPostgresTestDSN(t)
		migratePostgresToVersion(t, dsn, version)
	case "sqlite":
		dsn = filepath.Join(t.TempDir(), "migration.db")
		migrateSQLiteToVersion(t, dsn, version)
	default:
		t.Fatalf("unsupported driver %q", driver)
	}
	db, err := New(driver, dsn, nilLogger())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { assert.Close(t, db) })
	return db
}

func migrateSQLiteToVersion(t *testing.T, path string, version uint) {
	t.Helper()
	migrator := newSQLiteTestMigrator(t, path)
	if err := migrator.Migrate(version); err != nil {
		closeTestMigrator(t, migrator)
		t.Fatal(err)
	}
	closeTestMigrator(t, migrator)
}

func newSQLiteTestMigrator(t *testing.T, path string) *migrate.Migrate {
	t.Helper()
	source, err := iofs.New(assets.EmbeddedFiles, "migrations_sqlite")
	if err != nil {
		t.Fatal(err)
	}
	migrator, err := migrate.NewWithSourceInstance("iofs", source, "sqlite://"+path)
	if err != nil {
		t.Fatal(err)
	}
	return migrator
}

func closeTestMigrator(t *testing.T, migrator *migrate.Migrate) {
	t.Helper()
	sourceErr, databaseErr := migrator.Close()
	if sourceErr != nil {
		t.Error(sourceErr)
	}
	if databaseErr != nil {
		t.Error(databaseErr)
	}
}

func migratePostgresToVersion(t *testing.T, dsn string, version uint) {
	t.Helper()
	source, err := iofs.New(assets.EmbeddedFiles, "migrations_postgres")
	if err != nil {
		t.Fatal(err)
	}
	migrator, err := migrate.NewWithSourceInstance("iofs", source, "postgres://"+dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrator.Migrate(version); err != nil {
		closeTestMigrator(t, migrator)
		t.Fatal(err)
	}
	closeTestMigrator(t, migrator)
}

// databaseSnapshot returns the schema definition and every row of every table,
// so two snapshots are equal only when nothing changed between them.
func databaseSnapshot(t *testing.T, db *DB) []string {
	t.Helper()
	schemaQueries := map[string][]string{
		"postgres": {
			`SELECT table_name, column_name, data_type, is_nullable, column_default
				FROM information_schema.columns WHERE table_schema = 'public' ORDER BY table_name, column_name`,
			`SELECT indexdef FROM pg_indexes WHERE schemaname = 'public' ORDER BY indexdef`,
			`SELECT conrelid::regclass::text, pg_get_constraintdef(oid) FROM pg_constraint
				WHERE connamespace = 'public'::regnamespace ORDER BY 1, 2`,
		},
		"sqlite": {`SELECT type, name, tbl_name, sql FROM sqlite_master ORDER BY type, name`},
	}
	tableQuery := map[string]string{
		"postgres": `SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY tablename`,
		"sqlite":   `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`,
	}

	var snapshot []string
	for _, query := range schemaQueries[db.driver] {
		snapshot = append(snapshot, queryRowsAsText(t, db, query)...)
	}
	if len(snapshot) == 0 {
		t.Fatal("database has no schema to compare")
	}
	var tables []string
	if err := db.NewRaw(tableQuery[db.driver]).Scan(context.Background(), &tables); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		for _, row := range queryRowsAsText(t, db, `SELECT * FROM "`+table+`" ORDER BY 1, 2`) {
			snapshot = append(snapshot, table+": "+row)
		}
	}
	return snapshot
}

// assertMigrateUpChangesNothing runs MigrateUp on an already migrated database.
func assertMigrateUpChangesNothing(t *testing.T, db *DB) {
	t.Helper()
	before := databaseSnapshot(t, db)
	if err := db.MigrateUp(); err != nil {
		t.Fatal(err)
	}
	after := databaseSnapshot(t, db)
	for _, line := range before {
		if !slices.Contains(after, line) {
			t.Errorf("second MigrateUp removed %s", line)
		}
	}
	for _, line := range after {
		if !slices.Contains(before, line) {
			t.Errorf("second MigrateUp added %s", line)
		}
	}
	if len(before) != len(after) {
		t.Errorf("second MigrateUp changed the row count from %d to %d", len(before), len(after))
	}
}

func queryRowsAsText(t *testing.T, db *DB, query string) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var result []string
	for rows.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		text := make([]string, len(values))
		for i, value := range values {
			if raw, ok := value.([]byte); ok {
				value = string(raw)
			}
			text[i] = fmt.Sprint(value)
		}
		result = append(result, strings.Join(text, " | "))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}
