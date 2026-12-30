package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution/executiontest"
	"modernc.org/sqlite"
)

// endlessRead signals endlessStarted from inside the running statement, so a
// test can interrupt it without guessing how long it takes to start.
const endlessRead = "WITH RECURSIVE c(x) AS (SELECT endless_started() UNION ALL SELECT x + 1 FROM c) SELECT count(*) FROM c"

var endlessStarted = make(chan struct{}, 1)

func init() {
	sqlite.MustRegisterScalarFunction("endless_started", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		endlessStarted <- struct{}{}
		return int64(1), nil
	})
}

func TestAgentAction(t *testing.T) {
	t.Run("file", func(t *testing.T) { checkAgentAction(t, t.TempDir()+"/action.db") })
	t.Run("memory", func(t *testing.T) { checkAgentAction(t, "file:action?mode=memory&cache=shared") })
}

func checkAgentAction(t *testing.T, dsn string) {
	d := &sqliteDriver{}
	if err := d.Connect(t.Context(), engine.ConnectionConfig{DSN: dsn}); err != nil {
		t.Fatal("connect")
	}
	defer func() { _ = d.Close() }()
	db := d.db
	for i, q := range []string{
		`CREATE TABLE action_edits(i INTEGER)`,
		`CREATE INDEX action_i ON action_edits(i)`,
		`INSERT INTO action_edits VALUES(1)`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("setup %d: %T", i, err)
		}
	}

	// The table-valued form of PRAGMA optimize can run ANALYZE from a SELECT.
	// 0x10002 includes tables the current connection has not queried.
	executiontest.RunAgentAction(t, db, executiontest.AgentAction{
		Plan: "EXPLAIN SELECT 1", Driver: "sqlite", DSN: dsn,
		Read:    `SELECT 123, -4.25, TRUE, 'text', NULL, X'00FF', date('2025-01-02')`,
		Disable: `SELECT * FROM pragma_query_only`,
		Script:  "SELECT 1; PRAGMA query_only=OFF; INSERT INTO action_edits VALUES(2)",
		Writes:  []string{"SELECT * FROM pragma_optimize(65538)"},
		Refused: []string{
			"SELECT * FROM pragma_query_only(0)",
			"SELECT * FROM pragma_query_only('OFF')",
		},
		Unchanged: func(t *testing.T) {
			var n int
			if err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM action_edits) - 1 + count(*) FROM sqlite_master WHERE name='sqlite_stat1'`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("target changed or check failed: %T", err)
			}
		},
	})
	if _, err := db.ExecContext(t.Context(), "SELECT * FROM pragma_optimize(65538)"); err != nil {
		t.Fatal("unprotected optimize")
	}
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_stat1").Scan(&n); err != nil || n == 0 {
		t.Fatal("unprotected optimize did not write statistics")
	}
}

func TestAgentActionQueryOnly(t *testing.T) {
	ctx := t.Context()
	d := &sqliteDriver{}
	if err := d.Connect(ctx, engine.ConnectionConfig{DSN: ":memory:"}); err != nil {
		t.Fatal("connect")
	}
	defer func() { _ = d.Close() }()
	d.db.SetMaxOpenConns(1)
	if _, err := d.db.ExecContext(ctx, "CREATE TABLE edits(i int)"); err != nil {
		t.Fatal("create table")
	}
	q, err := d.ReadOnly()
	if err != nil {
		t.Fatal("read-only mode unavailable")
	}
	for i, statement := range []string{
		"PRAGMA query_only=OFF",
		"ATTACH ':memory:' AS other",
		"VACUUM INTO ':memory:'",
		"SELECT load_extension('absent')",
		"SELECT writefile('" + t.TempDir() + "/blocked','')",
		"SELECT 1; PRAGMA query_only=OFF; INSERT INTO edits VALUES(1)",
	} {
		if _, err := q.QueryWithOptions(ctx, statement, cursor.ScanOptions{}); err == nil {
			t.Fatalf("accepted statement %d", i)
		}
		if d.db.Stats().InUse != 0 {
			t.Fatal("connection still held after refusal")
		}
	}
	rs, err := q.QueryWithOptions(ctx, "SELECT * FROM pragma_query_only", cursor.ScanOptions{})
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].Integer != 1 {
		t.Fatal("query_only not set during read")
	}
	c, err := q.StartQuery(ctx, cursor.QueryRequest{SQL: "SELECT * FROM pragma_query_only"})
	if err != nil {
		t.Fatalf("open cursor: %T", err)
	}
	if err := c.Close(); err != nil || d.db.Stats().InUse != 0 {
		t.Fatal("cursor did not release connection")
	}
	if _, err := d.db.ExecContext(ctx, "INSERT INTO edits VALUES(1)"); err != nil {
		t.Fatal("connection not restored after close")
	}
}

// sessionRead runs one protected read the way a reusable database session does.
func sessionRead(ctx context.Context, d *sqliteDriver, query string) (*result.ResultSet, bool, error) {
	q, err := d.ReadOnly()
	if err != nil {
		return nil, false, err
	}
	stmtCtx, release := d.StatementContext(ctx)
	rs, err := q.QueryWithOptions(stmtCtx, query, cursor.ScanOptions{})
	return rs, release(), err
}

func pinnedSession(t *testing.T) (d *sqliteDriver, admin *sql.DB, path string) {
	t.Helper()
	path = t.TempDir() + "/session.db"
	d = &sqliteDriver{}
	if err := d.Connect(t.Context(), engine.ConnectionConfig{DSN: path}); err != nil {
		t.Fatal("connect")
	}
	t.Cleanup(func() { _ = d.Close() })
	admin, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal("open observer")
	}
	t.Cleanup(func() { _ = admin.Close() })
	if _, err := admin.ExecContext(t.Context(), "CREATE TABLE edits(i INTEGER); CREATE INDEX edits_i ON edits(i); INSERT INTO edits VALUES(1)"); err != nil {
		t.Fatal("create table")
	}
	if err := d.PinAgent(t.Context()); err != nil {
		t.Fatal("pin")
	}
	return d, admin, path
}

func TestReadOnlySessionOnly(t *testing.T) {
	var d any = &sqliteDriver{}
	if _, ok := d.(transaction.ReadOnlySession); !ok {
		t.Error("SQLite must support protected read-only sessions")
	}
	if _, ok := d.(transaction.Interactive); ok {
		t.Error("SQLite must not support writable sessions")
	}
	for _, tc := range []struct {
		sql    string
		manual bool
		read   bool
	}{
		{"SELECT 1", false, true},
		{"SELECT 1;", false, true},
		{"SELECT 1", true, false},
		{"INSERT INTO edits VALUES(1)", false, false},
		{"CREATE TABLE other(i INTEGER)", false, false},
		{"EXPLAIN SELECT 1", false, false},
		{"PRAGMA user_version", false, false},
		{"BEGIN", false, false},
		{"SELECT 1; SELECT 2", false, false},
		{"not a statement", false, false},
	} {
		cl, err := (&sqliteDriver{}).ClassifySession(t.Context(), tc.sql, tc.manual)
		if read := err == nil && cl.Kind == classifier.KindDQL && cl.StatementCount == 1; read != tc.read {
			t.Errorf("%q manual=%t: read = %t, want %t (%v)", tc.sql, tc.manual, read, tc.read, err)
		}
	}
}

func TestReadOnlySessionProtection(t *testing.T) {
	d, admin, path := pinnedSession(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	handle := connHandle(d.pinned)
	for want := int64(1); want <= 3; want++ {
		rs, _, err := sessionRead(ctx, d, "SELECT query_only, (SELECT count(*) FROM edits) FROM pragma_query_only")
		if err != nil || rs.Rows[0][0].Integer != 1 || rs.Rows[0][1].Integer != want {
			t.Fatalf("read %d: protection or committed rows missing: %v", want, err)
		}
		if _, _, err := sessionRead(ctx, d, "SELECT * FROM pragma_optimize(65538)"); !errors.Is(err, engine.ErrReadOnlyViolation) {
			t.Fatalf("read %d: write = %v, want a violation", want, err)
		}
		if err := d.ReleaseLocks(ctx); err != nil {
			t.Fatal("release")
		}
		if stats := d.db.Stats(); connHandle(d.pinned) != handle || stats.OpenConnections != 1 || stats.InUse != 1 {
			t.Fatalf("read %d left the pinned connection: %+v", want, stats)
		}
		// An idle session must hold neither a snapshot nor a lock.
		var busy, log, done int
		if err := admin.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &done); err != nil || busy != 0 {
			t.Fatalf("idle session blocks a checkpoint: busy=%d %v", busy, err)
		}
		if _, err := admin.ExecContext(ctx, "INSERT INTO edits VALUES(1)"); err != nil {
			t.Fatal("idle session blocks a writer")
		}
	}
	var statistics int
	if err := admin.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE name='sqlite_stat1'").Scan(&statistics); err != nil || statistics != 0 {
		t.Fatal("a refused write changed the file")
	}
	if err := errors.Join(admin.Close(), d.Close()); err != nil {
		t.Fatal(err)
	}
	// SQLite removes the write-ahead log when the last connection closes.
	if _, err := os.Stat(path + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("closed session still holds the file")
	}
}

func TestReadOnlySessionCancel(t *testing.T) {
	d, _, _ := pinnedSession(t)
	handle := connHandle(d.pinned)
	for range 3 {
		ctx, stop := context.WithCancel(t.Context())
		go func() { <-endlessStarted; stop() }()
		if _, stopped, err := sessionRead(ctx, d, endlessRead); err == nil || !stopped {
			t.Fatalf("interrupted read: stopped=%t, %v", stopped, err)
		}
		if err := d.ReleaseLocks(t.Context()); err != nil || connHandle(d.pinned) != handle {
			t.Fatalf("interrupt cost the connection: %v", err)
		}
		next, end := context.WithCancel(t.Context())
		rs, _, err := sessionRead(next, d, "SELECT * FROM pragma_query_only")
		end()
		if err != nil || rs.Rows[0][0].Integer != 1 {
			t.Fatalf("read after an interrupt: %v", err)
		}
	}
}

func TestReadOnlySessionFailsClosed(t *testing.T) {
	d, _, _ := pinnedSession(t)
	_ = d.pinned.Raw(func(any) error { return driver.ErrBadConn })
	if err := d.ReleaseLocks(t.Context()); err == nil {
		t.Fatal("released a lost connection")
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	if _, _, err := sessionRead(ctx, d, "SELECT 1"); err == nil {
		t.Fatal("read moved to another connection")
	}
	if d.db.Stats().OpenConnections != 0 {
		t.Fatal("opened a replacement connection")
	}
}
