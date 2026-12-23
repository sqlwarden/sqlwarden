package mysql

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/cursor"
)

func TestStatementCancelKeepsTransaction(t *testing.T) {
	d := newConnectedDriver(t)
	bg := context.Background()
	if err := d.BeginTx(bg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if d.InTransaction() {
			_ = d.Rollback(bg)
		}
	})
	if _, err := d.Execute(bg, "CREATE TEMPORARY TABLE cancel_probe (id INT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(bg, "INSERT INTO cancel_probe VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if err := d.Savepoint(bg, "before_sleep"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(bg, 300*time.Millisecond)
	stmtCtx, release := d.StatementContext(ctx)
	start := time.Now()
	_, _ = d.Query(stmtCtx, "SELECT SLEEP(60) FROM (SELECT 1 UNION ALL SELECT 2) AS two")
	stopped := release()
	cancel()
	if !stopped {
		t.Fatal("KILL QUERY was accepted, so the stop must be confirmed")
	}
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("statement ran for %s after its context ended", elapsed)
	}

	if err := d.RollbackToSavepoint(bg, "before_sleep"); err != nil {
		t.Fatalf("RollbackToSavepoint after cancel: %v, want the transaction usable", err)
	}
	rs, err := d.Query(bg, "SELECT id FROM cancel_probe")
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("rows in the transaction after cancel = %+v, %v, want 1", rs, err)
	}
	if err := d.Commit(bg); err != nil {
		t.Fatalf("Commit after cancel: %v", err)
	}
}

const slowStatement = "SELECT SLEEP(60) FROM (SELECT 1 UNION ALL SELECT 2) AS two"

// runningCount counts the server's active statements that contain marker.
func runningCount(t *testing.T, d *Driver, marker string) int64 {
	t.Helper()
	rs, err := d.Query(context.Background(),
		"SELECT COUNT(*) FROM information_schema.processlist WHERE COMMAND <> 'Sleep' AND ID <> CONNECTION_ID() AND INFO LIKE ?", "%"+marker+"%")
	if err != nil {
		t.Fatalf("processlist: %v", err)
	}
	return rs.Rows[0][0].Integer
}

func TestStatementCancelOutsideTransactionStopsServerStatement(t *testing.T) {
	d := newConnectedDriver(t)
	const statement = "SELECT /* autocommit-probe */ SLEEP(60) FROM (SELECT 1 UNION ALL SELECT 2) AS two"
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	stmtCtx, release := d.StatementContext(ctx)
	_, err := d.Query(stmtCtx, statement)
	if !release() || err == nil {
		t.Fatalf("cancelled statement: err = %v, want an error and a confirmed stop", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for runningCount(t, d, "autocommit-probe") > 0 {
		if time.Now().After(deadline) {
			t.Fatal("cancelled statement is still running on the server")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestStatementCancelIsUnconfirmedWhenKillCannotBeSent(t *testing.T) {
	d := newConnectedDriver(t)
	d.db.SetMaxOpenConns(1) // leaves no connection for KILL QUERY
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	stmtCtx, release := d.StatementContext(ctx)
	if _, err := d.Query(stmtCtx, slowStatement); err == nil {
		t.Fatal("statement returned no error after its connection was dropped")
	}
	if release() {
		t.Fatal("the stop must not be confirmed when KILL QUERY was not sent")
	}
}

func TestStatementContextKeepsPreviousStatementState(t *testing.T) {
	d := newConnectedDriver(t)
	run := func(sql string) int64 {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stmtCtx, release := d.StatementContext(ctx)
		defer release()
		rs, err := d.Query(stmtCtx, sql)
		if err != nil {
			t.Fatal(err)
		}
		return rs.Rows[0][0].Integer
	}
	run("SELECT 1")
	run("SELECT SQL_CALC_FOUND_ROWS n FROM (SELECT 1 AS n UNION ALL SELECT 2 UNION ALL SELECT 3) AS t LIMIT 1")
	if got := run("SELECT FOUND_ROWS()"); got != 3 {
		t.Fatalf("FOUND_ROWS() = %d, want 3 from the statement before it", got)
	}
}

// A stop that cannot be sent must not cost a transaction whose owner asked to
// keep it: the statement then runs to its end.
func TestGentleCancelKeepsTheConnectionWhenKillCannotBeSent(t *testing.T) {
	d := newConnectedDriver(t)
	d.db.SetMaxOpenConns(1) // leaves no connection for KILL QUERY
	bg := context.Background()
	if err := d.BeginTx(bg); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(bg, "CREATE TEMPORARY TABLE gentle_probe AS SELECT 1 AS id"); err != nil {
		t.Fatal(err)
	}
	ctx, cancelStatement := context.WithCancelCause(bg)
	stmtCtx, release := d.StatementContext(ctx)
	rows, err := d.StartQuery(stmtCtx, cursor.QueryRequest{
		// Longer than the time in which the KILL fails.
		SQL: "SELECT i, REPEAT('x', 20000), IF(i = 3, SLEEP(7), 0) FROM (SELECT 1 AS i UNION ALL SELECT 2 UNION ALL SELECT 3) AS n",
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelStatement(cancel.Gently(bg, errors.New("stop")))
	_ = rows.Close()
	release()
	rs, err := d.Query(bg, "SELECT id FROM gentle_probe")
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("rows in the transaction = %+v, %v, want it kept", rs, err)
	}
	if err := d.Commit(bg); err != nil {
		t.Fatal(err)
	}
}
