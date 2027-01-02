package mariadb

import (
	"testing"

	"github.com/sqlwarden/internal/execution/executiontest"
)

func TestAgentAction(t *testing.T) {
	db := connect(t).DB()
	db.SetMaxOpenConns(1)
	for i, q := range []string{
		`CREATE TABLE action_edits(i int)`,
		`CREATE SEQUENCE action_seq`,
		`CREATE FUNCTION action_disable() RETURNS int BEGIN SET SESSION tx_read_only=OFF; RETURN 1; END`,
		`CREATE FUNCTION action_write() RETURNS int MODIFIES SQL DATA BEGIN SET SESSION tx_read_only=OFF; INSERT INTO action_edits VALUES(1); RETURN 1; END`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("setup %d: %T", i, err)
		}
	}
	defer func() { _, _ = db.ExecContext(t.Context(), "DROP TABLE action_edits") }()
	defer func() { _, _ = db.ExecContext(t.Context(), "DROP SEQUENCE action_seq") }()
	defer func() { _, _ = db.ExecContext(t.Context(), "DROP FUNCTION action_write") }()
	defer func() { _, _ = db.ExecContext(t.Context(), "DROP FUNCTION action_disable") }()
	executiontest.RunAgentAction(t, db, executiontest.AgentAction{
		Plan: "EXPLAIN SELECT 1", Driver: "mariadb", DSN: testDSN,
		Read:    `SELECT 123, -4.25, TRUE, 'text', NULL, X'00FF', DATE '2025-01-02', TIMESTAMP '2025-01-02 12:34:56'`,
		Disable: `SELECT action_disable()`,
		Script:  "SELECT 1; COMMIT; INSERT INTO action_edits VALUES(2)",
		Writes:  []string{"SELECT action_write()", "SELECT NEXTVAL(action_seq)", "SELECT SETVAL(action_seq,100)"},
		Refused: []string{
			"SELECT NEXT VALUE FOR action_seq",
			"SELECT i FROM action_edits FOR UPDATE",
			"SELECT 1 INTO @x",
		},
		Unchanged: func(t *testing.T) {
			var n int
			if err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM action_edits) + next_not_cached_value - 1 FROM action_seq`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("target changed or check failed: %T", err)
			}
		},
		Slow:     "SELECT SLEEP(60) AS slow_action",
		Running:  "SELECT count(*) FROM information_schema.processlist WHERE ID<>CONNECTION_ID() AND INFO LIKE '%slow_action%'",
		Sessions: "SELECT count(*) FROM information_schema.processlist WHERE ID<>CONNECTION_ID() AND DB=DATABASE()",
	})
}
