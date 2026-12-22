package databasetest_test

import (
	"context"
	"testing"

	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/database/databasetest"
)

func TestNewSQLiteIsFullyMigrated(t *testing.T) {
	db := databasetest.NewSQLite(t)

	var version uint
	var dirty bool
	if err := db.QueryRowContext(context.Background(), "SELECT version, dirty FROM schema_migrations").Scan(&version, &dirty); err != nil {
		t.Fatal(err)
	}
	if version != database.CoreMigrationVersion || dirty {
		t.Fatalf("schema version = %d (dirty %t), want %d", version, dirty, database.CoreMigrationVersion)
	}

	var foreignKeys int
	if err := db.QueryRowContext(context.Background(), "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if foreignKeys != 1 {
		t.Fatal("foreign keys are not enforced")
	}
}

func TestNewSQLiteDatabasesAreIndependent(t *testing.T) {
	ctx := context.Background()
	first := databasetest.NewSQLite(t)
	if _, err := first.InsertOrg(ctx, "only-in-first", "Only In First"); err != nil {
		t.Fatal(err)
	}

	for name, db := range map[string]*database.DB{"open alongside": databasetest.NewSQLite(t), "first": first} {
		count, err := db.NewSelect().Model((*database.Organization)(nil)).Count(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want := 0
		if db == first {
			want = 1
		}
		if count != want {
			t.Fatalf("%s: %d organizations, want %d", name, count, want)
		}
	}
}
