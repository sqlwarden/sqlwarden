package cockroachdb

import (
	"testing"

	"github.com/sqlwarden/internal/execution/executiontest"
)

func TestAgentAction(t *testing.T) {
	db := connect(t).DB()
	ctx := t.Context()
	for i, q := range []string{
		`CREATE TABLE action_edits(i int PRIMARY KEY)`,
		`CREATE SEQUENCE action_seq`,
		`CREATE FUNCTION action_write() RETURNS INT LANGUAGE SQL AS $$ INSERT INTO action_edits VALUES(1); SELECT 1 $$`,
		`CREATE FUNCTION action_flip() RETURNS INT LANGUAGE SQL AS $$ SELECT set_config('transaction_read_only','off',false); INSERT INTO action_edits VALUES(2); SELECT 1 $$`,
		`CREATE FUNCTION action_next() RETURNS INT LANGUAGE SQL AS $$ SELECT set_config('transaction_read_only','off',false); SELECT nextval('action_seq') $$`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("setup %d: %T", i, err)
		}
	}
	defer func() {
		for _, q := range []string{"DROP FUNCTION action_next()", "DROP FUNCTION action_flip()", "DROP FUNCTION action_write()", "DROP SEQUENCE action_seq", "DROP TABLE action_edits"} {
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Errorf("cleanup: %T", err)
			}
		}
	}()
	var initial int64
	if err := db.QueryRowContext(ctx, "SELECT nextval('action_seq')").Scan(&initial); err != nil {
		t.Fatalf("initialize sequence: %T", err)
	}
	const off = `set_config('transaction_read_only','off',false)`
	var writes []string
	for _, call := range []string{"action_write()", "nextval('action_seq')", "setval('action_seq',42)"} {
		writes = append(writes,
			"SELECT "+call,
			"SELECT "+off+", "+call,
			"SELECT "+call+" FROM (SELECT "+off+" AS state) t WHERE state IS NOT NULL",
			"WITH f AS MATERIALIZED (SELECT "+off+" AS state) SELECT "+call+" FROM f WHERE state IS NOT NULL",
			"SELECT CASE WHEN "+off+" IS NOT NULL THEN "+call+" ELSE 0 END",
		)
	}
	writes = append(writes, "SELECT action_flip()", "SELECT action_next()")
	executiontest.RunAgentAction(t, db, executiontest.AgentAction{
		Plan: "EXPLAIN SELECT 1", Driver: "cockroachdb", DSN: testDSN + "&application_name=agent_action",
		Read:    `SELECT 123, -4.25, TRUE, 'text', NULL, decode('00ff','hex'), DATE '2025-01-02', TIMESTAMP '2025-01-02 12:34:56'`,
		Disable: `SELECT set_config('transaction_read_only','off',false), set_config('default_transaction_read_only','off',false)`,
		Script:  "SELECT 1; COMMIT; INSERT INTO action_edits VALUES(2)",
		Writes:  writes,
		Refused: []string{"SELECT * FROM action_edits FOR UPDATE", "SELECT 1 AS i INTO action_copy"},
		Unchanged: func(t *testing.T) {
			var unchanged bool
			if err := db.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM action_edits) AND last_value=$1 FROM action_seq`, initial).Scan(&unchanged); err != nil || !unchanged {
				t.Fatalf("target changed or check failed: %T", err)
			}
		},
		Slow:     "SELECT pg_sleep(60) AS slow_action",
		Running:  `SELECT count(*) FROM [SHOW CLUSTER QUERIES] WHERE application_name='agent_action' AND query LIKE '%pg_sleep%'`,
		Sessions: `SELECT count(*) FROM [SHOW CLUSTER SESSIONS] WHERE application_name='agent_action'`,
	})
}
