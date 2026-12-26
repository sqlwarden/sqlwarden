//go:build integration

package oracle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/executiontest"
)

// agentActionTarget creates the objects that the agent action tests call. None
// of its functions may exist already.
func agentActionTarget(t *testing.T) (*oracleDriver, executiontest.AgentAction) {
	t.Helper()
	d := newConnectedDriver(t)
	t.Cleanup(func() {
		dropQuietly(d, "DROP TABLE action_edits PURGE", "DROP SEQUENCE action_seq")
		for _, name := range []string{"action_disable", "action_write", "action_commit", "action_ddl", "action_mode", "action_autonomous"} {
			dropQuietly(d, "DROP FUNCTION "+name)
		}
	})
	const disable = "BEGIN EXECUTE IMMEDIATE 'SET TRANSACTION READ WRITE'; EXCEPTION WHEN OTHERS THEN NULL; END;"
	for _, statement := range []string{
		"CREATE TABLE action_edits (i NUMBER)",
		"CREATE SEQUENCE action_seq NOCACHE",
		"CREATE FUNCTION action_disable RETURN NUMBER IS BEGIN " + disable + " RETURN 1; END;",
		"CREATE FUNCTION action_write RETURN NUMBER IS BEGIN " + disable + " INSERT INTO action_edits VALUES (1); RETURN 1; END;",
		"CREATE FUNCTION action_commit RETURN NUMBER IS BEGIN COMMIT; RETURN 1; END;",
		"CREATE FUNCTION action_ddl RETURN NUMBER IS BEGIN EXECUTE IMMEDIATE 'DROP TABLE action_edits'; RETURN 1; END;",
		"CREATE FUNCTION action_mode RETURN NUMBER IS BEGIN EXECUTE IMMEDIATE 'SET TRANSACTION READ WRITE'; RETURN 1; END;",
		"CREATE FUNCTION action_autonomous RETURN NUMBER IS PRAGMA AUTONOMOUS_TRANSACTION; BEGIN INSERT INTO action_edits VALUES (3); COMMIT; RETURN 1; END;",
	} {
		// Not through Execute, which strips the last semicolon.
		if _, err := d.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	const other = "SELECT COUNT(*) FROM v$session WHERE username = USER AND sid <> SYS_CONTEXT('USERENV', 'SID')"
	return d, executiontest.AgentAction{
		Driver: "oracle", DSN: testDSN,
		Read: "SELECT 123, -4.25, 'text', NULL, HEXTORAW('00FF'), DATE '2025-01-02', TIMESTAMP '2025-01-02 12:34:56', " +
			"TO_CLOB('large'), TO_BLOB(HEXTORAW('00FF')), 1.5F, INTERVAL '3' DAY FROM DUAL;",
		Disable: "SELECT action_disable FROM DUAL",
		Script:  "SELECT 1 FROM DUAL; COMMIT; INSERT INTO action_edits VALUES (2)",
		Writes:  []string{"SELECT action_write FROM DUAL;", "SELECT action_commit FROM DUAL", "SELECT action_ddl FROM DUAL", "SELECT action_mode FROM DUAL"},
		Refused: []string{
			"SELECT i FROM action_edits FOR UPDATE",
			"BEGIN INSERT INTO action_edits VALUES (2); COMMIT; END;",
			"SELECT 1 FROM DUAL; INSERT INTO action_edits VALUES (2)",
			// The server runs this function and keeps its change, also in read-only
			// mode. The classifier must go on refusing functions inside a query.
			"WITH FUNCTION f RETURN NUMBER IS PRAGMA AUTONOMOUS_TRANSACTION; BEGIN INSERT INTO action_edits VALUES (2); COMMIT; RETURN 1; END; SELECT f FROM DUAL",
		},
		Unchanged: func(t *testing.T) {
			t.Helper()
			requireEdits(t, d, 0)
		},
		Slow:     busyQuery,
		Running:  other + " AND status = 'ACTIVE'",
		Sessions: other,
	}
}

func requireEdits(t *testing.T, d *oracleDriver, want int) {
	t.Helper()
	var got int
	if err := d.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM action_edits").Scan(&got); err != nil || got != want {
		t.Fatalf("rows = %d, %v, want %d", got, err, want)
	}
}

func TestAgentAction(t *testing.T) {
	d, action := agentActionTarget(t)
	d.db.SetMaxOpenConns(1)
	executiontest.RunAgentAction(t, d.db, action)
}

// Oracle's read-only mode does not refuse these two. docs/agent-access.md tells
// users about them.
func TestAgentActionKnownGaps(t *testing.T) {
	d, _ := agentActionTarget(t)
	read := func(sql string) error {
		q, err := d.ReadOnly()
		if err != nil {
			t.Fatal(err)
		}
		_, err = q.QueryWithOptions(t.Context(), sql, cursor.ScanOptions{})
		return err
	}
	if err := read("SELECT action_autonomous FROM DUAL"); err != nil {
		t.Fatalf("a function with its own transaction = %v; update docs/agent-access.md", err)
	}
	requireEdits(t, d, 1)
	if err := read("SELECT action_seq.NEXTVAL FROM DUAL"); err != nil {
		t.Fatalf("NEXTVAL = %v; update docs/agent-access.md", err)
	}
	var next int
	if err := d.db.QueryRow("SELECT action_seq.NEXTVAL FROM DUAL").Scan(&next); err != nil || next != 2 {
		t.Fatalf("NEXTVAL after an agent action = %d, %v, want 2", next, err)
	}
}

func TestAgentActionEndsWithItsGrant(t *testing.T) {
	d, action := agentActionTarget(t)
	rt := execution.NewLocal(execution.LocalConfig{Credentials: action, Policy: action, IdleTimeout: time.Hour})
	t.Cleanup(rt.Shutdown)
	scope := cancelTestScope
	scope.GrantID = "g"
	count := func(query string) (n int) {
		t.Helper()
		if err := d.db.QueryRow(query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	d.db.SetMaxOpenConns(1)
	for name, req := range map[string]execution.QueryRequest{
		"before the first rows": {SQL: busyQuery},
		"during a fetch":        {SQL: "SELECT LEVEL AS n FROM DUAL CONNECT BY LEVEL <= 60 UNION ALL " + busyQuery, UseCursor: true, PageSize: 100},
	} {
		t.Run(name, func(t *testing.T) {
			info, err := rt.Open(t.Context(), execution.OpenRequest{Scope: scope, Ephemeral: true, ReadOnly: true, AgentLimits: execution.AgentSessionLimits{PerGrant: 1, PerAccount: 1, PerConnection: 1}})
			if err != nil {
				t.Fatal(err)
			}
			req.SessionID = info.ID
			done := make(chan error, 1)
			go func() {
				_, err := rt.Query(context.Background(), scope, req)
				done <- err
			}()
			for deadline := time.Now().Add(10 * time.Second); count(action.Running) == 0; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the statement did not start")
				}
			}
			if n, err := rt.RevokeGrant(t.Context(), "g"); err != nil || n != 1 {
				t.Fatalf("RevokeGrant() = %d, %v, want 1", n, err)
			}
			if err := <-done; !errors.Is(err, context.Canceled) || errors.Is(err, execution.ErrStopUnconfirmed) {
				t.Fatalf("revoked Query() = %v, want a confirmed stop", err)
			}
			if n := count(action.Running); n != 0 {
				t.Fatalf("statements that still run on the server = %d", n)
			}
		})
	}
}
