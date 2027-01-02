package yugabyte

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
		`CREATE FUNCTION action_write() RETURNS int LANGUAGE plpgsql AS $$ BEGIN PERFORM set_config('default_transaction_read_only','off',false); INSERT INTO action_edits VALUES(1); RETURN 1; END $$`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("setup %d: %T", i, err)
		}
	}
	defer func() { _, _ = db.ExecContext(t.Context(), "DROP TABLE action_edits") }()
	defer func() { _, _ = db.ExecContext(t.Context(), "DROP SEQUENCE action_seq") }()
	defer func() { _, _ = db.ExecContext(t.Context(), "DROP FUNCTION action_write()") }()

	executiontest.RunAgentAction(t, db, executiontest.AgentAction{
		Plan: "EXPLAIN SELECT 1", Driver: "yugabyte", DSN: testDSN + "&application_name=agent_action",
		Read:    `SELECT 123, -4.25, TRUE, 'text', NULL, decode('00ff','hex'), DATE '2025-01-02', TIMESTAMP '2025-01-02 12:34:56'`,
		Disable: `SELECT set_config('default_transaction_read_only','off',false)`,
		Script:  "SELECT 1; COMMIT; INSERT INTO action_edits VALUES(2)",
		Writes:  []string{"SELECT action_write()", "SELECT nextval('action_seq')", "SELECT setval('action_seq',100)"},
		Refused: []string{
			"SELECT set_config('transaction_read_only','off',false), action_write()",
			"SELECT i FROM action_edits FOR UPDATE",
			"SELECT 1 AS i INTO action_copy",
		},
		Unchanged: func(t *testing.T) {
			var n int
			if err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM action_edits) + is_called::int FROM action_seq`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("target changed or check failed: %T", err)
			}
		},
		Slow:     "SELECT pg_sleep(60) AS slow_action",
		Running:  "SELECT count(*) FROM pg_stat_activity WHERE application_name='agent_action' AND state='active' AND query LIKE '%slow_action%'",
		Sessions: "SELECT count(*) FROM pg_stat_activity WHERE application_name='agent_action'",
	})
}
