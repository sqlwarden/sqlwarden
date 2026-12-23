//go:build integration

package oracle

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/execution"
)

type cancelTestProvider struct{}

func (cancelTestProvider) Resolve(context.Context, credentials.ConnectionRef) (credentials.Credentials, error) {
	return credentials.Credentials{Driver: "oracle", DSN: testDSN}, nil
}

type cancelTestPolicy struct{}

func (cancelTestPolicy) Check(context.Context, string, string) error { return nil }

// createSleepFunction creates warden_sleep(seconds), which returns its argument.
func createSleepFunction(t *testing.T) *oracleDriver {
	t.Helper()
	d := newConnectedDriver(t)
	// Not through Execute, which strips the last semicolon.
	if _, err := d.db.Exec(`CREATE OR REPLACE FUNCTION warden_sleep(seconds NUMBER) RETURN NUMBER IS
		BEGIN DBMS_SESSION.SLEEP(seconds); RETURN seconds; END;`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dropQuietly(d, "DROP FUNCTION warden_sleep") })
	return d
}

// slowFetchQuery returns more rows than go-ora reads while it opens a query, and
// then takes some seconds for the last one.
const slowFetchQuery = "SELECT LEVEL AS n FROM DUAL CONNECT BY LEVEL <= 60 UNION ALL SELECT warden_sleep(4) FROM DUAL"

// The engine has no cancel.StatementCanceler because go-ora does not pass a
// context to a fetch: a slow query whose first rows were read cannot be
// stopped without closing its connection. When this test fails after an upgrade
// of go-ora, the capability can be reconsidered.
func TestOracleFetchIgnoresACancel(t *testing.T) {
	if _, ok := engine.Driver(&oracleDriver{}).(cancel.StatementCanceler); ok {
		t.Fatal("the Oracle engine cancels statements, so this test is obsolete")
	}
	d := createSleepFunction(t)
	ctx, cancelStatement := context.WithCancel(context.Background())
	defer cancelStatement()
	c, err := d.StartQuery(ctx, cursor.QueryRequest{SQL: slowFetchQuery})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, _, err := c.Fetch(ctx, cursor.ScanOptions{MaxRows: 1}); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(300*time.Millisecond, cancelStatement)
	start := time.Now()
	_, _, _ = c.Fetch(ctx, cursor.ScanOptions{MaxRows: 100})
	if elapsed := time.Since(start); elapsed < 2*time.Second {
		t.Fatalf("the cancelled fetch ended after %s, want go-ora to wait for the server", elapsed)
	}
}

var cancelTestScope = execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: "c1"}

// cancelSession is a session in manual commit mode whose open transaction holds
// one insert.
type cancelSession struct {
	rt execution.Runtime
	d  *oracleDriver // outside the session, sees only committed rows
	id execution.SessionID
}

func newCancelSession(t *testing.T) cancelSession {
	t.Helper()
	ctx := context.Background()
	s := cancelSession{d: createSleepFunction(t)}
	mustExec(t, s.d, "CREATE TABLE cancel_widgets (id NUMBER)")
	t.Cleanup(func() { dropQuietly(s.d, "DROP TABLE cancel_widgets") })
	rt := execution.NewLocal(execution.LocalConfig{Credentials: cancelTestProvider{}, Policy: cancelTestPolicy{}, IdleTimeout: time.Hour})
	t.Cleanup(rt.Shutdown)
	s.rt = rt
	info, err := rt.Open(ctx, execution.OpenRequest{Scope: cancelTestScope})
	if err != nil {
		t.Fatal(err)
	}
	s.id = info.ID
	if _, err := rt.SetMode(ctx, cancelTestScope, s.id, execution.TxModeManual); err != nil {
		t.Fatal(err)
	}
	s.insert(t)
	return s
}

func (s cancelSession) insert(t *testing.T) {
	t.Helper()
	if _, err := s.rt.Execute(context.Background(), cancelTestScope, execution.ExecuteRequest{SessionID: s.id, SQL: "INSERT INTO cancel_widgets VALUES (1)"}); err != nil {
		t.Fatal(err)
	}
}

func (s cancelSession) openCursor(t *testing.T) execution.CursorID {
	t.Helper()
	query, err := s.rt.Query(context.Background(), cancelTestScope, execution.QueryRequest{SessionID: s.id, SQL: slowFetchQuery, UseCursor: true, PageSize: 1})
	if err != nil || query.CursorID == "" {
		t.Fatalf("Query() = %+v, %v, want an open cursor", query, err)
	}
	return query.CursorID
}

func (s cancelSession) commit(t *testing.T) {
	t.Helper()
	if _, err := s.rt.Commit(context.Background(), cancelTestScope, s.id); err != nil {
		t.Fatal(err)
	}
}

func (s cancelSession) requireCommitted(t *testing.T, want int) {
	t.Helper()
	var got int
	if err := s.d.db.QueryRow("SELECT COUNT(*) FROM cancel_widgets").Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("committed rows = %d, want %d", got, want)
	}
}

// Without the capability a cancel gives up the session.
func TestOracleCancelDiscardsTheSession(t *testing.T) {
	ctx := context.Background()
	s := newCancelSession(t)
	sys, err := sql.Open("oracle", testSysDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sys.Close() })
	running := func() (n int) {
		t.Helper()
		if err := sys.QueryRow(`SELECT COUNT(*) FROM v$session WHERE username = :1 AND status = 'ACTIVE'`, oracleITSchema).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if status, err := s.rt.Status(ctx, cancelTestScope, s.id); err != nil || !status.CancelDiscardsChanges {
		t.Fatalf("Status() = %+v, %v, want it to say that a cancel discards the insert", status, err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.rt.Query(ctx, cancelTestScope, execution.QueryRequest{SessionID: s.id, SQL: "SELECT COUNT(*) FROM all_objects a, all_objects b, all_objects c, all_objects d"})
		done <- err
	}()
	for deadline := time.Now().Add(10 * time.Second); running() == 0; {
		if time.Now().After(deadline) {
			t.Fatal("the statement did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := s.rt.Cancel(ctx, cancelTestScope, s.id); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) || !errors.Is(err, execution.ErrStopUnconfirmed) {
		t.Fatalf("cancelled Query() = %v, want an unconfirmed stop", err)
	} else if interrupted := new(execution.InterruptedError); !errors.As(err, &interrupted) || !interrupted.SessionClosed || !interrupted.TransactionRolledBack {
		t.Fatalf("cancelled Query() = %#v, want it to say that the session and the transaction ended", err)
	}
	if _, err := s.rt.Get(ctx, cancelTestScope, s.id); err == nil {
		t.Fatal("the session was kept")
	}
	// The session closes in the background.
	if _, err := s.rt.RevokeConnection(ctx, cancelTestScope.ConnectionID); err != nil {
		t.Fatal(err)
	}
	if n := running(); n != 0 {
		t.Fatalf("statements that still run on the server = %d", n)
	}
	s.requireCommitted(t, 0)
}

// go-ora waits for the rows of a running fetch. The user must not.
func TestOracleCancelDuringAFetchReturnsAtOnce(t *testing.T) {
	ctx := context.Background()
	s := newCancelSession(t)
	cursorID := s.openCursor(t)
	fetched := make(chan error, 1)
	go func() {
		_, err := s.rt.Fetch(ctx, cancelTestScope, execution.FetchRequest{SessionID: s.id, CursorID: cursorID, PageSize: 100})
		fetched <- err
	}()
	time.Sleep(500 * time.Millisecond)
	start := time.Now()
	if err := s.rt.Cancel(ctx, cancelTestScope, s.id); err != nil {
		t.Fatal(err)
	}
	err := <-fetched
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("the cancel took %s", elapsed)
	}
	interrupted := new(execution.InterruptedError)
	if !errors.Is(err, execution.ErrStopUnconfirmed) || !errors.As(err, &interrupted) || !interrupted.TransactionRolledBack {
		t.Fatalf("Fetch() = %v, want an unconfirmed stop that ended the transaction", err)
	}

	// The account can go on in a new session, and a revocation still waits for
	// the old one.
	if _, err := s.rt.Open(ctx, execution.OpenRequest{Scope: cancelTestScope}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rt.RevokeConnection(ctx, cancelTestScope.ConnectionID); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 2*time.Second {
		t.Fatalf("the revocation returned after %s, want it to wait for the fetch", elapsed)
	}
	s.requireCommitted(t, 0)
}

// Oracle produces rows only while a fetch runs, so a half-read result needs no
// stop.
func TestOracleStatementEndsAHalfReadResult(t *testing.T) {
	s := newCancelSession(t)
	s.openCursor(t)
	start := time.Now()
	s.insert(t)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the statement waited %s for the half-read result", elapsed)
	}
	s.commit(t)
	s.requireCommitted(t, 2)
}

// The question before a cancel depends on this: DDL commits the changes before
// it, and a failed statement leaves none.
func TestOracleStatusSaysWhetherACancelDiscardsChanges(t *testing.T) {
	ctx := context.Background()
	s := newCancelSession(t)
	run := func(sql string, want bool) {
		t.Helper()
		_, err := s.rt.Execute(ctx, cancelTestScope, execution.ExecuteRequest{SessionID: s.id, SQL: sql})
		status, statusErr := s.rt.Status(ctx, cancelTestScope, s.id)
		if statusErr != nil || status.CancelDiscardsChanges != want {
			t.Fatalf("after %q (%v): Status() = %+v, %v, want CancelDiscardsChanges = %v", sql, err, status, statusErr, want)
		}
	}
	run("ALTER TABLE cancel_widgets ADD (name VARCHAR2(10))", false)
	s.requireCommitted(t, 1)
	run("SELECT COUNT(*) FROM cancel_widgets", false)
	run("INSERT INTO cancel_widgets VALUES ('not a number', 'x')", false)
	run("UPDATE cancel_widgets SET name = 'x'", true)
	run("SELECT COUNT(*) FROM cancel_widgets", true)
}

func TestOracleCancelledWaitForAFetchKeepsTheTransaction(t *testing.T) {
	ctx := context.Background()
	s := newCancelSession(t)
	cursorID := s.openCursor(t)
	fetched := make(chan error, 1)
	go func() {
		_, err := s.rt.Fetch(ctx, cancelTestScope, execution.FetchRequest{SessionID: s.id, CursorID: cursorID, PageSize: 100})
		fetched <- err
	}()
	time.Sleep(500 * time.Millisecond)
	waiting := make(chan error, 1)
	go func() {
		_, err := s.rt.Commit(ctx, cancelTestScope, s.id)
		waiting <- err
	}()
	time.Sleep(500 * time.Millisecond)
	if err := s.rt.Cancel(ctx, cancelTestScope, s.id); err != nil {
		t.Fatal(err)
	}
	if err := <-waiting; !errors.Is(err, context.Canceled) {
		t.Fatalf("Commit() = %v, want it cancelled", err)
	}
	if status, err := s.rt.Status(ctx, cancelTestScope, s.id); err != nil || !status.Open {
		t.Fatalf("Status() = %+v, %v, want the transaction open", status, err)
	}
	if err := <-fetched; err != nil {
		t.Fatalf("Fetch() = %v, want it to end by itself", err)
	}
	s.commit(t)
	s.requireCommitted(t, 1)
}
