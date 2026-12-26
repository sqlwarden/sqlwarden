package mysql

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/enginetest"
	"github.com/sqlwarden/internal/engine/metadata"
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

// delayedKill lets MySQL acknowledge the interrupt without stopping the
// statement until the gate opens. The packet length must not change.
type delayedKill struct {
	net.Conn
	gate <-chan struct{}
}

func (c delayedKill) Write(p []byte) (int, error) {
	if i := bytes.Index(p, []byte("KILL QUERY ")); i >= 0 {
		select {
		case <-c.gate:
		default:
			p = bytes.Clone(p)
			copy(p[i:], bytes.Repeat([]byte(" "), len(p)-i))
			copy(p[i:], "DO 0")
		}
	}
	return c.Conn.Write(p)
}

func TestSlowStopKeepsTransaction(t *testing.T) {
	gate := make(chan struct{})
	d := &Driver{}
	ctx := t.Context()
	err := d.Connect(ctx, engine.ConnectionConfig{DSN: testDSN, SSHDialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		return delayedKill{conn, gate}, err
	}})
	if err != nil {
		t.Fatalf("connect: %T", err)
	}
	defer func() { _ = d.Close() }()
	if err := d.BeginTx(ctx); err != nil {
		t.Fatalf("begin: %T", err)
	}
	defer func() { _ = d.Rollback(ctx) }()
	if _, err := d.Execute(ctx, "CREATE TEMPORARY TABLE slow_stop (id INT)"); err != nil {
		t.Fatalf("create temporary table: %T", err)
	}
	if _, err := d.Execute(ctx, "INSERT INTO slow_stop VALUES (1)"); err != nil {
		t.Fatalf("insert: %T", err)
	}
	request, stop := context.WithCancel(ctx)
	stmtCtx, release := d.StatementContext(request)
	stop()
	// The first interrupts reach an idle connection before the query starts.
	time.Sleep(2 * time.Second)
	timer := time.AfterFunc(7*time.Second, func() { close(gate) })
	defer timer.Stop()
	_, err = d.Query(stmtCtx, slowStatement)
	if !release() || err == nil {
		t.Fatal("expected a confirmed interruption")
	}
	select {
	case <-gate:
	default:
		t.Fatal("gave up while the server was working")
	}
	rs, err := d.Query(ctx, "SELECT id FROM slow_stop")
	if err != nil || len(rs.Rows) != 1 {
		t.Fatal("lost the transaction during a slow stop")
	}
}

func TestGentleCancelWaitsForPermissionOnIdleConnection(t *testing.T) {
	d := newConnectedDriver(t)
	until, abandon := context.WithCancel(t.Context())
	defer abandon()
	ctx, stop := context.WithCancelCause(t.Context())
	stmtCtx, release := d.StatementContext(ctx)
	stop(cancel.Gently(until, context.Canceled))
	select {
	case <-stmtCtx.Done():
		release()
		t.Fatal("gave up before the gentle cancel ended")
	case <-time.After(7 * time.Second):
	}
	abandon()
	select {
	case <-stmtCtx.Done():
	case <-time.After(8 * time.Second):
		release()
		t.Fatal("still waiting after permission to give up")
	}
	if release() {
		t.Fatal("missing answer was reported as a confirmed stop")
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

func TestMetadataLoadsOnThePinnedConnection(t *testing.T) {
	d := newConnectedDriver(t)
	mustExecMySQL(t, d, "CREATE TABLE pinned_t (id INT PRIMARY KEY, label INT, INDEX pinned_ix (label))")
	mustExecMySQL(t, d, "CREATE TRIGGER pinned_tr BEFORE INSERT ON pinned_t FOR EACH ROW SET NEW.label = 1")
	mustExecMySQL(t, d, "CREATE PROCEDURE pinned_p() SELECT 1")
	mustExecMySQL(t, d, "CREATE EVENT pinned_e ON SCHEDULE EVERY 1 DAY DO SELECT 1")
	t.Cleanup(func() {
		dropQuietlyMySQL(t, d, "DROP TABLE pinned_t", "DROP PROCEDURE pinned_p", "DROP EVENT pinned_e")
	})
	scope := mysqlTestScope()
	var refs []metadata.ObjectRef
	for kind, name := range map[string]string{"table": "pinned_t", "trigger": "pinned_tr", "procedure": "pinned_p", "event": "pinned_e", "index": "pinned_ix", "constraint": "PRIMARY"} {
		refs = append(refs, metadata.ObjectRef{Scope: scope, Kind: kind, Name: name})
	}
	table := metadata.ObjectRef{Scope: scope, Kind: "table", Name: "pinned_t"}
	enginetest.RunPinnedMetadataContract(t, d, []metadata.ScopePath{"", scope, table.Path()}, refs)
}
