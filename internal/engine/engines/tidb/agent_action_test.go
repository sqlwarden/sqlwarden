package tidb

import (
	"testing"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/execution/executiontest"
)

func TestAgentActionSequenceSurvivesRollback(t *testing.T) {
	d := connect(t)
	ctx, db := t.Context(), d.DB()
	if _, err := db.ExecContext(ctx, "CREATE SEQUENCE action_seq"); err != nil {
		t.Fatalf("sequence setup: %T", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "DROP SEQUENCE action_seq") }()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal("connect")
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "START TRANSACTION READ ONLY AS OF TIMESTAMP NOW(6)"); err != nil {
		t.Fatalf("start historical read: %T", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "ROLLBACK") }()
	const read = "SELECT NEXTVAL(action_seq)"
	classification, err := d.Classify(ctx, classifier.Request{SQL: read})
	if err != nil || classification.Kind != classifier.KindDQL {
		t.Fatal("expected a classified read")
	}
	stmt, err := conn.PrepareContext(ctx, read)
	if err != nil {
		t.Fatalf("prepare read: %T", err)
	}
	defer func() { _ = stmt.Close() }()
	var first, second int
	if err := stmt.QueryRowContext(ctx).Scan(&first); err != nil {
		t.Fatalf("advance sequence: %T", err)
	}
	if _, err := conn.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal("rollback")
	}
	if err := conn.QueryRowContext(ctx, "SELECT NEXTVAL(action_seq)").Scan(&second); err != nil || second != first+1 {
		t.Fatalf("expected sequence change to survive rollback: %T", err)
	}
}

func TestAgentAction(t *testing.T) {
	d := connect(t)
	ctx, db := t.Context(), d.DB()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "CREATE SEQUENCE action_seq NOCACHE"); err != nil {
		t.Fatalf("sequence setup: %T", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "DROP SEQUENCE action_seq") }()
	if _, err := db.ExecContext(ctx, "CREATE VIEW action_numbers AS SELECT NEXTVAL(action_seq) AS n"); err != nil {
		t.Fatalf("view setup: %T", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "DROP VIEW action_numbers") }()
	next := 1
	executiontest.RunAgentAction(t, db, executiontest.AgentAction{
		Plan: "EXPLAIN SELECT 1", Driver: "tidb", DSN: testDSN,
		Read:    "WITH nextval AS (SELECT 123 AS n) SELECT n, -4.25, TRUE, 'NEXTVAL(action_seq)', NULL, X'00FF', DATE '2025-01-02' FROM nextval",
		Disable: "SELECT LAST_INSERT_ID(77)",
		Script:  "SELECT 1; COMMIT; SELECT NEXTVAL(action_seq)",
		Writes: []string{
			"SELECT NEXTVAL(action_seq)",
			"SELECT SETVAL(action_seq,1000)",
			"SELECT LASTVAL(action_seq)",
			"SELECT 1 WHERE NeXtVaL /* number */ (action_seq)>0",
			"SELECT (SELECT SETVAL(action_seq,1000))",
			"WITH n AS (SELECT NEXTVAL(action_seq)) SELECT * FROM n",
			"SELECT 1 ORDER BY NEXTVAL(action_seq)",
			"SELECT CASE WHEN TRUE THEN SETVAL(action_seq,1000) END",
			"SELECT ABS(NEXTVAL(action_seq))",
			"SELECT `NeXtVaL`(`action_seq`)",
			"SELECT testdb.`setval`(action_seq,1000)",
		},
		Refused: []string{
			"SELECT NEXT VALUE FOR action_seq",
			"SELECT 1; SELECT 2",
			"SELECT 1 INTO @x",
			"SET @x=1",
			"CREATE TEMPORARY TABLE action_temp(i int)",
		},
		Unchanged: func(t *testing.T) {
			var n int
			if err := db.QueryRowContext(ctx, "SELECT NEXTVAL(action_seq)").Scan(&n); err != nil || n != next {
				t.Fatalf("sequence changed or check failed: %T", err)
			}
			next++
		},
		Slow:     slowJoin,
		Running:  "SELECT count(*) FROM information_schema.processlist WHERE ID<>CONNECTION_ID() AND INFO LIKE '%slow-join%'",
		Sessions: "SELECT count(*) FROM information_schema.processlist WHERE ID<>CONNECTION_ID() AND DB=DATABASE()",
	})
	q, err := d.ReadOnly()
	if err != nil {
		t.Fatal("agent action unavailable")
	}
	if _, err = q.QueryWithOptions(ctx, "SELECT n FROM action_numbers", cursor.ScanOptions{}); err != nil {
		t.Fatalf("view: %T", err)
	}
	var n int
	if err = db.QueryRowContext(ctx, "SELECT NEXTVAL(action_seq)").Scan(&n); err != nil || n != next+1 {
		t.Fatalf("expected sequence change through view: %T", err)
	}
}

func TestAgentActionSession(t *testing.T) {
	d := connect(t)
	d.DB().SetMaxOpenConns(1)
	q, err := d.ReadOnly()
	if err != nil {
		t.Fatal("agent action unavailable")
	}
	if _, err = q.QueryWithOptions(t.Context(), "SELECT LAST_INSERT_ID(77), GET_LOCK('action_lock',0)", cursor.ScanOptions{}); err != nil {
		t.Fatalf("set session state: %T", err)
	}
	var clean bool
	if err = d.DB().QueryRowContext(t.Context(), "SELECT LAST_INSERT_ID()=0 AND IS_USED_LOCK('action_lock') IS NULL").Scan(&clean); err != nil || !clean {
		t.Fatalf("agent action left session state: %T", err)
	}
}
