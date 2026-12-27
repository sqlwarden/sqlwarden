package sqlite

import (
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/execution/executiontest"
)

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
