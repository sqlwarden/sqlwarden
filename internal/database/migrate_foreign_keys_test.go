package database

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/sqlwarden/internal/assert"
)

func TestSQLiteMigrationsRunWithForeignKeysOff(t *testing.T) {
	// The DSN asks for enforcement; a table rebuild must still not cascade.
	dsn := filepath.Join(t.TempDir(), "fk.db") + "?_pragma=foreign_keys(1)"
	db, err := New("sqlite", dsn, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { assert.Close(t, db) })

	stream := fstest.MapFS{
		"sqlite/000001_create.up.sql": {Data: []byte(`
CREATE TABLE fk_parent (id INTEGER PRIMARY KEY);
CREATE TABLE fk_child (parent_id INTEGER NOT NULL REFERENCES fk_parent(id) ON DELETE CASCADE);
INSERT INTO fk_parent (id) VALUES (1);
INSERT INTO fk_child (parent_id) VALUES (1);
`)},
		"sqlite/000001_create.down.sql": {Data: []byte(`DROP TABLE fk_child; DROP TABLE fk_parent;`)},
		"sqlite/000002_rebuild.up.sql": {Data: []byte(`
CREATE TABLE fk_parent_new (id INTEGER PRIMARY KEY, label TEXT NOT NULL DEFAULT '');
INSERT INTO fk_parent_new (id) SELECT id FROM fk_parent;
DROP TABLE fk_parent;
ALTER TABLE fk_parent_new RENAME TO fk_parent;
`)},
		"sqlite/000002_rebuild.down.sql": {Data: []byte(`SELECT 1;`)},
		"postgres/000001_create.up.sql":  {Data: []byte(`SELECT 1;`)},
	}
	if err := db.MigrateStream(stream, "postgres", "sqlite", "fk_test_migrations"); err != nil {
		t.Fatal(err)
	}

	var children int
	if err := db.NewSelect().TableExpr("fk_child").ColumnExpr("COUNT(*)").Scan(context.Background(), &children); err != nil {
		t.Fatal(err)
	}
	if children != 1 {
		t.Fatalf("child rows after rebuild = %d, want 1", children)
	}
}
