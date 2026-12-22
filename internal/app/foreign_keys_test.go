package app

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/database"
)

// serveAfter migrates a new database, runs statements on it with foreign keys
// off, and returns the log of a serving start and the database after it.
func serveAfter(t *testing.T, cfg config.Config, statements string) (string, *database.DB) {
	t.Helper()
	migrated, err := buildOnce(t, cfg, CommandMigrate)
	if err != nil {
		t.Fatal(err)
	}
	_ = migrated.Close(context.Background())
	db, err := database.New(cfg.DB.Driver, cfg.DB.DSN, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(context.Background(), "PRAGMA foreign_keys = OFF;"+statements+";PRAGMA foreign_keys = ON;"); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	built, err := Build(context.Background(), Options{
		Config: cfg, Logger: slog.New(slog.NewTextHandler(&logs, nil)), Command: CommandServe, Edition: testEdition(),
	})
	if err != nil {
		t.Fatalf("the foreign key report must not stop startup: %v", err)
	}
	_ = built.Close(context.Background())
	return logs.String(), db
}

func TestStartupReportsForeignKeyViolationsWithoutChangingThem(t *testing.T) {
	const orphans = `
		INSERT INTO org_members (org_id, account_id, joined_at) VALUES (901, 902, '2026-01-01'), (901, 903, '2026-01-01');
		INSERT INTO teams (org_id, slug, name) VALUES (901, 'private', 'PRIVATE-TEAM-NAME')`
	out, db := serveAfter(t, testConfig(t), orphans)

	const message = "metadata rows reference missing records"
	if strings.Count(out, message) != 1 || strings.Count(out, "level=WARN") != 1 {
		t.Fatalf("want exactly one warning: %s", out)
	}
	for _, want := range []string{"rows=3", "rows_by_table.org_members=2", "rows_by_table.teams=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q: %s", want, out)
		}
	}
	if strings.Contains(out, "PRIVATE-TEAM-NAME") {
		t.Error("log contains row contents")
	}
	left, err := db.ForeignKeyViolations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 2 || left[0].Rows != 2 || left[1].Rows != 1 {
		t.Fatalf("violations after startup = %v, want them unchanged", left)
	}
}

func TestStartupContinuesWhenForeignKeyCheckFails(t *testing.T) {
	// SQLite cannot check a reference to a column without a unique index.
	out, _ := serveAfter(t, testConfig(t), `
		CREATE TABLE bad_parent (id INTEGER);
		CREATE TABLE bad_child (parent_id INTEGER REFERENCES bad_parent(id));
		INSERT INTO bad_child VALUES (1)`)
	if !strings.Contains(out, "metadata foreign key check failed") {
		t.Fatalf("the failed check was not logged: %s", out)
	}
}

func TestStartupIsQuietWithoutForeignKeyViolations(t *testing.T) {
	out, _ := serveAfter(t, testConfig(t), "SELECT 1")
	if strings.Contains(out, "level=WARN") {
		t.Fatalf("clean database logged a warning: %s", out)
	}
}
