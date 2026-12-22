package database

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/assert"
	"github.com/uptrace/bun/driver/sqliteshim"
)

func openSQLite(t *testing.T, dsn string) *DB {
	t.Helper()
	db, err := New("sqlite", dsn, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { assert.Close(t, db) })
	return db
}

func queryInt(t *testing.T, db *DB, query string) int {
	t.Helper()
	var value int
	if err := db.QueryRowContext(context.Background(), query).Scan(&value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value
}

func assertSQLiteSettings(t *testing.T, db *DB, wantBusyTimeout int) {
	t.Helper()
	assert.Equal(t, queryInt(t, db, "PRAGMA foreign_keys"), 1)
	assert.Equal(t, queryInt(t, db, "PRAGMA busy_timeout"), wantBusyTimeout)
}

func waitForPool(t *testing.T, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the pool did not close its connection")
		}
	}
}

func TestSQLiteSettingsSurviveConnectionReplacement(t *testing.T) {
	tests := map[string]func(t *testing.T, db *DB){
		"cancelled query": func(t *testing.T, db *DB) {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			var n int
			err := db.QueryRowContext(ctx, `
				WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c)
				SELECT COUNT(*) FROM c`).Scan(&n)
			if err == nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatalf("endless query: err = %v, context = %v, want it cancelled", err, ctx.Err())
			}
		},
		"idle limit": func(t *testing.T, db *DB) {
			db.SetConnMaxIdleTime(time.Millisecond)
			waitForPool(t, func() bool { return db.DB.Stats().MaxIdleTimeClosed > 0 })
			db.SetConnMaxIdleTime(0)
		},
		"lifetime limit": func(t *testing.T, db *DB) {
			db.SetConnMaxLifetime(time.Millisecond)
			waitForPool(t, func() bool { return db.DB.Stats().MaxLifetimeClosed > 0 })
			db.SetConnMaxLifetime(0)
		},
	}
	for name, replace := range tests {
		t.Run(name, func(t *testing.T) {
			db := openSQLite(t, filepath.Join(t.TempDir(), "settings.db"))
			ctx := context.Background()
			// A temporary table lives as long as its connection, so its absence
			// afterwards proves that the connection was replaced.
			if _, err := db.ExecContext(ctx, `
				CREATE TABLE parent (id INTEGER PRIMARY KEY);
				CREATE TABLE child (parent_id INTEGER REFERENCES parent(id));
				CREATE TEMP TABLE marker (id INTEGER);`); err != nil {
				t.Fatal(err)
			}
			assertSQLiteSettings(t, db, 5000)

			replace(t, db)

			// The Cgo driver keeps its connection after a cancelled query.
			if name != "cancelled query" || sqliteshim.DriverName() == "sqlite" {
				assert.Equal(t, queryInt(t, db, "SELECT COUNT(*) FROM sqlite_temp_master WHERE name = 'marker'"), 0)
			}
			assertSQLiteSettings(t, db, 5000)
			if _, err := db.ExecContext(ctx, "INSERT INTO child (parent_id) VALUES (1)"); err == nil {
				t.Fatal("a row without its parent was accepted")
			}
		})
	}
}

func TestSQLiteSettingsRespectDSN(t *testing.T) {
	file := filepath.Join(t.TempDir(), "dsn.db")
	tests := map[string]struct {
		dsn             string
		wantBusyTimeout int
	}{
		"unrelated parameters":  {file + "?_txlock=immediate", 5000},
		"file URI":              {"file:" + file + "?mode=rwc", 5000},
		"foreign keys disabled": {file + "?_pragma=foreign_keys(0)", 5000},
		"in-memory":             {":memory:", 5000},
		"shared in-memory":      {"file:settings?mode=memory&cache=shared", 5000},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assertSQLiteSettings(t, openSQLite(t, tc.dsn), tc.wantBusyTimeout)
		})
	}
}

// The two drivers behind sqliteshim read different parameters; each ignores the
// parameter of the other.
func TestSQLiteKeepsConfiguredBusyTimeout(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "dsn.db") + "?_pragma=busy_timeout(1234)&_busy_timeout=1234"
	assertSQLiteSettings(t, openSQLite(t, dsn), 1234)
}

func TestSQLiteMigrationDSN(t *testing.T) {
	tests := map[string]struct {
		dsn  string
		want []string
	}{
		"plain path":          {"app.db", []string{"foreign_keys(0)", "busy_timeout(5000)"}},
		"foreign keys on":     {"app.db?_pragma=foreign_keys(1)", []string{"foreign_keys(0)", "busy_timeout(5000)"}},
		"own busy timeout":    {"app.db?_pragma=busy_timeout(9)", []string{"foreign_keys(0)", "busy_timeout(9)"}},
		"own journal setting": {"app.db?_pragma=journal_mode(WAL)", []string{"foreign_keys(0)", "journal_mode(WAL)", "busy_timeout(5000)"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			path, rawQuery, _ := strings.Cut(sqliteMigrationDSN(tc.dsn), "?")
			query, err := url.ParseQuery(rawQuery)
			if err != nil {
				t.Fatal(err)
			}
			assert.Equal(t, path, "app.db")
			if !slices.Equal(query["_pragma"], tc.want) {
				t.Fatalf("pragmas = %v, want %v", query["_pragma"], tc.want)
			}
		})
	}
}

func TestForeignKeyViolationsCountsRowsByTable(t *testing.T) {
	ctx := context.Background()
	db := openSQLite(t, ":memory:")
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE parent (id INTEGER PRIMARY KEY);
		CREATE TABLE valid (parent_id INTEGER REFERENCES parent(id));
		CREATE TABLE two_keys (a INTEGER REFERENCES parent(id), b INTEGER REFERENCES parent(id));
		CREATE TABLE keyed (id TEXT PRIMARY KEY, parent_id INTEGER REFERENCES parent(id)) WITHOUT ROWID;
		INSERT INTO parent VALUES (1);
		INSERT INTO valid VALUES (1), (NULL);
		PRAGMA foreign_keys = OFF;
		INSERT INTO two_keys VALUES (1, 1), (8, 9), (1, 9);
		INSERT INTO keyed VALUES ('a', 8), ('b', 9), ('c', 1);
		PRAGMA foreign_keys = ON;`); err != nil {
		t.Fatal(err)
	}
	got, err := db.ForeignKeyViolations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []ForeignKeyViolations{{Table: "keyed", Rows: 2}, {Table: "two_keys", Rows: 2}}
	if !slices.Equal(got, want) {
		t.Fatalf("violations = %v, want %v", got, want)
	}
}

func TestForeignKeyViolationsNoneAfterMigrations(t *testing.T) {
	for _, driver := range testDrivers() {
		t.Run(driver, func(t *testing.T) {
			got, err := newTestDB(t, driver).ForeignKeyViolations(context.Background())
			if err != nil || len(got) != 0 {
				t.Fatalf("violations = %v, error = %v, want none", got, err)
			}
		})
	}
}
