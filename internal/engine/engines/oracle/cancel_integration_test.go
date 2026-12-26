//go:build integration

package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/enginetest"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/engine/metadata"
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
// then waits some seconds for the last one. A break does not end that wait.
const slowFetchQuery = "SELECT LEVEL AS n FROM DUAL CONNECT BY LEVEL <= 60 UNION ALL SELECT warden_sleep(4) FROM DUAL"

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

func (s cancelSession) requireOpen(t *testing.T, want bool) {
	t.Helper()
	if status, err := s.rt.Status(context.Background(), cancelTestScope, s.id); err != nil || status.Open != want {
		t.Fatalf("Status() = %+v, %v, want an open transaction = %v", status, err, want)
	}
}

// Oracle does not notice a break while a statement waits. The user gets the
// session back after answerTimeout, but not the transaction.
func TestOracleCancelledWaitLosesTheConnection(t *testing.T) {
	ctx := context.Background()
	s := newCancelSession(t)
	done := make(chan error, 1)
	go func() {
		_, err := s.rt.Query(ctx, cancelTestScope, execution.QueryRequest{SessionID: s.id, SQL: "SELECT warden_sleep(8) FROM DUAL"})
		done <- err
	}()
	time.Sleep(500 * time.Millisecond)
	start := time.Now()
	if err := s.rt.Cancel(ctx, cancelTestScope, s.id); err != nil {
		t.Fatal(err)
	}
	err := <-done
	if elapsed := time.Since(start); elapsed < answerTimeout || elapsed > answerTimeout+time.Second {
		t.Errorf("the cancel took %s, want about %s", elapsed, answerTimeout)
	}
	interrupted := new(execution.InterruptedError)
	if !errors.Is(err, execution.ErrStopUnconfirmed) || !errors.As(err, &interrupted) || !interrupted.TransactionRolledBack || interrupted.SessionClosed {
		t.Fatalf("Query() = %#v, want an unconfirmed stop that ended only the transaction", err)
	}
	s.requireOpen(t, false)
	s.insert(t)
	s.commit(t)
	s.requireCommitted(t, 1)

	// The abandoned statement keeps the locks of its transaction until its wait
	// ends.
	sys, err := sql.Open("oracle", testSysDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sys.Close() })
	for deadline := time.Now().Add(10 * time.Second); runningStatements(t, sys, oracleITSchema) > 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the abandoned statement still runs on the server")
		}
	}
}

// A stop that SQLWarden decides itself must not cost the transaction.
func TestOracleStoppedCursorKeepsTheTransactionWhileItWaits(t *testing.T) {
	ctx := context.Background()
	s := newCancelSession(t)
	query, err := s.rt.Query(ctx, cancelTestScope, execution.QueryRequest{
		SessionID: s.id, UseCursor: true, PageSize: 1,
		SQL: "SELECT LEVEL AS n FROM DUAL CONNECT BY LEVEL <= 60 UNION ALL SELECT warden_sleep(8) FROM DUAL",
	})
	if err != nil {
		t.Fatal(err)
	}
	fetched := make(chan error, 1)
	go func() {
		_, err := s.rt.Fetch(ctx, cancelTestScope, execution.FetchRequest{SessionID: s.id, CursorID: query.CursorID, PageSize: 100})
		fetched <- err
	}()
	time.Sleep(500 * time.Millisecond)
	start := time.Now()
	if err := s.rt.CloseCursor(ctx, cancelTestScope, s.id, query.CursorID); err != nil {
		t.Fatalf("CloseCursor() = %v, want a confirmed stop", err)
	}
	if elapsed := time.Since(start); elapsed < answerTimeout {
		t.Fatalf("the close took %s, so the server did not wait", elapsed)
	}
	if err := <-fetched; !errors.Is(err, context.Canceled) {
		t.Fatalf("Fetch() = %v, want context.Canceled", err)
	}
	s.requireOpen(t, true)
	s.commit(t)
	s.requireCommitted(t, 1)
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
	stopped := new(execution.CursorStoppedError)
	if err := <-fetched; !errors.As(err, &stopped) || stopped.Reason != execution.StoppedByCommit {
		t.Fatalf("Fetch() = %v, want it stopped by the commit", err)
	}
	s.commit(t)
	s.requireCommitted(t, 1)
}

// openedDriver returns a driver that is connected over a transport of the
// runtime contract.
func openedDriver(t *testing.T, transport string) *oracleDriver {
	t.Helper()
	dsn, err := url.Parse(testDSN)
	if err != nil {
		t.Fatal(err)
	}
	config := engine.ConnectionConfig{Driver: "oracle"}
	switch transport {
	case "SSH":
		tunnel, err := connection.OpenTunnel(context.Background(), *startSSHServer(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tunnel.Close() })
		config.SSHDialer = tunnel.DialContext
	case "TLS":
		dsn.Host = net.JoinHostPort(dsn.Hostname(), testTLSPort)
		config.TLS = &engine.TLSConfig{Mode: engine.TLSModeRequire}
	}
	config.DSN = dsn.String()
	d := &oracleDriver{}
	if err := d.Connect(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// wireUnder returns the network connection of the statement that runs under
// stmtCtx.
func wireUnder(stmtCtx context.Context, t *testing.T, d *oracleDriver) *wire {
	t.Helper()
	c := d.txConn
	if c == nil {
		c = stmtCtx.Value(pinnedConnKey{}).(*sql.Conn)
	}
	w, err := wireOf(c)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// A break that is sent when its statement has just finished must not reach the
// next one.
func TestOracleLateBreakHitsNoOtherStatement(t *testing.T) {
	for _, transport := range []string{"TCP", "SSH", "TLS"} {
		for _, manual := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/manual=%t", transport, manual), func(t *testing.T) {
				d := openedDriver(t, transport)
				d.db.SetMaxOpenConns(1)
				if manual {
					if err := d.BeginTx(context.Background()); err != nil {
						t.Fatal(err)
					}
				}
				testLateBreaks(t, d)
			})
		}
	}
}

func testLateBreaks(t *testing.T, d *oracleDriver) {
	const rounds = 300
	bg := context.Background()
	duration := time.Hour
	for range 20 {
		start := time.Now()
		if _, err := d.Query(bg, "SELECT 7 FROM DUAL"); err != nil {
			t.Fatal(err)
		}
		duration = min(duration, time.Since(start))
	}
	sent, stopped := 0, 0
	for round := range rounds {
		ctx, cancelStatement := context.WithCancel(bg)
		stmtCtx, release := d.StatementContext(ctx)
		w := wireUnder(stmtCtx, t, d)
		timer := time.AfterFunc(2*duration*time.Duration(round)/rounds, cancelStatement)
		_, err := d.Query(stmtCtx, "SELECT 7 FROM DUAL")
		if err != nil {
			stopped++
		}
		w.mu.Lock()
		if w.unsettled {
			sent++
		}
		w.mu.Unlock()
		if !release() {
			t.Fatalf("round %d: the stop is not confirmed", round)
		}
		timer.Stop()
		cancelStatement()
		var got int
		if err := scanOne(d, "SELECT 8 FROM DUAL", &got); err != nil || got != 8 {
			t.Fatalf("round %d: the next statement = %d, %v", round, got, err)
		}
	}
	t.Logf("%d breaks sent, %d of %d statements stopped", sent, stopped, rounds)
	if sent == 0 {
		t.Fatal("no break was sent, so the test shows nothing")
	}
}

// scanOne runs query like a statement of the editor.
func scanOne(d *oracleDriver, query string, dest any) error {
	rows, err := d.conn(context.Background()).QueryContext(context.Background(), query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := rows.Scan(dest); err != nil {
			return err
		}
	}
	return rows.Err()
}

// The next upgrade of go-ora can hide its session from sessionOf. A cancel must
// then give up the connection at once instead of claiming a stop.
func TestOracleCancelWithoutBreaksClosesTheConnection(t *testing.T) {
	d := newConnectedDriver(t)
	d.db.SetMaxOpenConns(1)
	ctx, cancelStatement := context.WithCancel(context.Background())
	stmtCtx, release := d.StatementContext(ctx)
	wireUnder(stmtCtx, t, d).session = nil
	release()
	stmtCtx, release = d.StatementContext(ctx)
	time.AfterFunc(300*time.Millisecond, cancelStatement)
	start := time.Now()
	if _, err := d.Query(stmtCtx, busyQuery); err == nil {
		t.Fatal("the cancelled query returned no error")
	}
	if release() {
		t.Fatal("the stop must not be confirmed")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the cancel took %s", elapsed)
	}
	mustExec(t, d, "SELECT 1 FROM DUAL") // on a new connection
}

func TestOracleMetadataLoadsOnThePinnedConnection(t *testing.T) {
	d := newConnectedDriver(t)
	mustExec(t, d, "CREATE TABLE pinned_t (id NUMBER PRIMARY KEY, label NUMBER)")
	mustExec(t, d, "CREATE INDEX pinned_ix ON pinned_t (label)")
	mustExec(t, d, "CREATE VIEW pinned_v AS SELECT id FROM pinned_t")
	mustExec(t, d, "CREATE MATERIALIZED VIEW pinned_mv AS SELECT id FROM pinned_t")
	mustExec(t, d, "CREATE SEQUENCE pinned_s")
	if _, err := d.db.Exec("CREATE FUNCTION pinned_f RETURN NUMBER IS BEGIN RETURN 1; END;"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dropQuietly(d, "DROP MATERIALIZED VIEW pinned_mv", "DROP VIEW pinned_v", "DROP TABLE pinned_t PURGE", "DROP SEQUENCE pinned_s", "DROP FUNCTION pinned_f")
	})
	var refs []metadata.ObjectRef
	for kind, name := range map[string]string{
		"table": "PINNED_T", "index": "PINNED_IX", "view": "PINNED_V", "materialized_view": "PINNED_MV", "sequence": "PINNED_S", "function": "PINNED_F",
	} {
		refs = append(refs, metadata.ObjectRef{Scope: itScope(), Kind: kind, Name: name})
	}
	parents := []metadata.ScopePath{"", itScope(), navRelation("table", "PINNED_T"), navRelation("view", "PINNED_V"), navRelation("materialized_view", "PINNED_MV")}
	enginetest.RunPinnedMetadataContract(t, pinningDriver{d}, parents, refs)

	// The definition fallback may return no source and no error after an interrupt.
	session := &connection.Session{Conn: d}
	request, cancelRequest := context.WithCancel(t.Context())
	defer cancelRequest()
	err := session.LoadMetadata(request, func(ctx context.Context) error {
		cancelRequest()
		_, err := d.InspectDefinition(ctx, metadata.ObjectRef{Scope: itScope(), Kind: "table", Name: "MISSING"})
		return err
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled definition = %v, want context.Canceled", err)
	}

	ctx, cancelLoad := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelLoad()
	stmtCtx, release := d.StatementContext(ctx)
	q, err := d.Querier(stmtCtx, "")
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(stmtCtx, busyQuery).Scan(&n); !hasOracleCode(err, oraUserCanceled) || !release() {
		t.Fatalf("cancelled catalog query = %v, want a confirmed stop", err)
	}
}

type pinningDriver struct{ *oracleDriver }

func (d pinningDriver) DB() *sql.DB { return d.db }

func (s cancelSession) cancelAnalyze(t *testing.T, query string) (time.Duration, error) {
	t.Helper()
	plan, err := s.d.Explain(query, explain.ModeAnalyze)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sql.Open("oracle", testSysDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.rt.Query(ctx, cancelTestScope, execution.QueryRequest{SessionID: s.id, Explain: &plan})
		done <- err
	}()
	time.Sleep(500 * time.Millisecond)
	if runningStatements(t, admin, oracleITSchema) == 0 {
		t.Fatal("expected EXPLAIN ANALYZE to be running on the server")
	}
	start := time.Now()
	abort := time.AfterFunc(8*time.Second, cancel)
	defer abort.Stop()
	if err := s.rt.Cancel(t.Context(), cancelTestScope, s.id); err != nil {
		t.Fatal(err)
	}
	err = <-done
	elapsed := time.Since(start)
	t.Logf("cancel took %s", elapsed)
	if !errors.Is(err, execution.ErrStopUnconfirmed) && runningStatements(t, admin, oracleITSchema) != 0 {
		t.Error("statement still running after a confirmed stop")
	}
	return elapsed, err
}

func TestOracleCancelBusyExplainAnalyze(t *testing.T) {
	s := newCancelSession(t)
	elapsed, err := s.cancelAnalyze(t, "INSERT INTO cancel_widgets "+busyQuery)
	if !errors.Is(err, context.Canceled) || errors.Is(err, execution.ErrStopUnconfirmed) || elapsed > 2*time.Second {
		t.Fatal("expected a prompt, confirmed stop")
	}
	s.requireOpen(t, true)
	res, err := s.rt.Query(t.Context(), cancelTestScope, execution.QueryRequest{
		SessionID: s.id, SQL: "SELECT UPPER(value) FROM v$parameter WHERE name = 'statistics_level'",
	})
	if err != nil || len(res.Result.Rows) != 1 || res.Result.Rows[0][0].Text != "TYPICAL" {
		t.Fatal("expected STATISTICS_LEVEL to be restored on the same connection")
	}
	s.commit(t)
	s.requireCommitted(t, 1)
}

func TestOracleCancelWaitingExplainAnalyze(t *testing.T) {
	for _, mode := range []execution.TxMode{execution.TxModeManual, execution.TxModeAuto} {
		t.Run(string(mode), func(t *testing.T) {
			s := newCancelSession(t)
			if mode == execution.TxModeAuto {
				s.commit(t)
				if _, err := s.rt.SetMode(t.Context(), cancelTestScope, s.id, mode); err != nil {
					t.Fatal(err)
				}
			}
			mustExec(t, s.d, "INSERT INTO cancel_widgets VALUES (2)")
			tx, err := s.d.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.Exec("UPDATE cancel_widgets SET id = 3 WHERE id = 2"); err != nil {
				t.Fatal(err)
			}
			elapsed, err := s.cancelAnalyze(t, "UPDATE cancel_widgets SET id = 4 WHERE id = 2")
			if elapsed < answerTimeout || elapsed > answerTimeout+time.Second || !errors.Is(err, execution.ErrStopUnconfirmed) {
				t.Fatal("expected an unconfirmed stop after the answer timeout")
			}
			var interrupted *execution.InterruptedError
			if errors.As(err, &interrupted) && interrupted.SessionClosed {
				t.Fatal("cancel closed the database session")
			}
			if lost := interrupted != nil && interrupted.TransactionRolledBack; lost != (mode == execution.TxModeManual) {
				t.Fatal("expected to lose only a previously open transaction")
			}
			s.requireOpen(t, false)
			s.insert(t)
		})
	}
}

// A cancel must keep the transaction and hit nothing that follows.
func TestOracleCancelledExplainAnalyzeKeepsTheTransaction(t *testing.T) {
	s := newCancelSession(t)
	if status, err := s.rt.Status(context.Background(), cancelTestScope, s.id); err != nil || !status.CancelDiscardsChanges {
		t.Fatalf("Status() error = %v, want a warning before cancelling", err)
	}
	plan, err := (&oracleDriver{}).Explain("INSERT INTO cancel_widgets "+busyQuery, explain.ModeAnalyze)
	if err != nil {
		t.Fatal(err)
	}
	for round := range 30 {
		ctx, cancelRequest := context.WithTimeout(context.Background(), time.Duration(round)*300*time.Microsecond)
		_, err := s.rt.Execute(ctx, cancelTestScope, execution.ExecuteRequest{SessionID: s.id, Explain: &plan})
		cancelRequest()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("round %d: Execute() = %v, want context.DeadlineExceeded", round, err)
		}
		s.requireOpen(t, true)
		s.insert(t)
	}
	s.commit(t)
	s.requireCommitted(t, 31)
}

// The editor loads the schema tree beside its statements, on the same pool.
func TestOracleCancelledCatalogQueryHitsNoOtherStatement(t *testing.T) {
	d := newConnectedDriver(t)
	d.db.SetMaxOpenConns(1)
	for round := range 60 {
		ctx, cancelRequest := context.WithTimeout(context.Background(), time.Duration(round)*20*time.Microsecond)
		_, _ = d.CurrentScope(ctx)
		cancelRequest()
		var got int
		if err := scanOne(d, "SELECT 8 FROM DUAL", &got); err != nil || got != 8 {
			t.Fatalf("round %d: the next statement = %d, %v", round, got, err)
		}
	}
	ctx, cancelRequest := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelRequest()
	start := time.Now()
	if err := d.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.db.QueryRowContext(ctx, busyQuery).Scan(new(int)); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("cancelled query = %v after %s", err, time.Since(start))
	}
}
