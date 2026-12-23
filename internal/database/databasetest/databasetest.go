// Package databasetest provides migrated application databases for tests outside
// internal/database.
package databasetest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/database"
)

// closeTimeout bounds how long cleanup waits for a test to release its
// connection.
const closeTimeout = 10 * time.Second

// sqliteTemplate returns the contents of a fully migrated SQLite application
// database. Running the migration chain takes about a second, so each test
// binary runs it once.
var sqliteTemplate = sync.OnceValues(func() (contents []byte, err error) {
	dir, err := os.MkdirTemp("", "sqlwarden-databasetest-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	path := filepath.Join(dir, "template.db")
	db, err := database.New("sqlite", path, slog.New(slog.DiscardHandler))
	if err != nil {
		return nil, err
	}
	// The file is complete only after every connection to it is closed.
	if err := errors.Join(db.MigrateUp(), db.Close()); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

// NewSQLite returns a migrated SQLite application database that belongs to t
// alone. It is closed and removed when t ends. Tests of the migrations
// themselves must call database.DB.MigrateUp on an empty database instead.
func NewSQLite(t testing.TB) *database.DB {
	t.Helper()
	contents, err := sqliteTemplate()
	if err != nil {
		t.Fatalf("build migrated SQLite template: %v", err)
	}
	path := filepath.Join(t.TempDir(), "sqlwarden.db")
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := database.New("sqlite", path, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeIdle(db); err != nil {
			t.Errorf("close SQLite database: %v", err)
		}
	})
	return db
}

// closeIdle closes db once nothing uses its connection. After a query is
// cancelled, database/sql rolls the transaction back and replaces the
// connection on its own goroutines, and DB.Close does not wait for them. A
// replacement opened late recreates the database file while the test's
// directory is being removed. The pool holds one connection, so acquiring it
// proves that neither is still running.
func closeIdle(db *database.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	conn, err := db.DB.DB.Conn(ctx)
	if err != nil {
		return errors.Join(fmt.Errorf("connection still in use after the test: %w", err), db.Close())
	}
	return errors.Join(conn.Close(), db.Close())
}
