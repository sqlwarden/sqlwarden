package cockroachdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

// sessionRead runs one protected read the way a reusable database session does.
func sessionRead(ctx context.Context, d *driver, query string) (*result.ResultSet, bool, error) {
	q, err := d.ReadOnly()
	if err != nil {
		return nil, false, err
	}
	return runProtected(ctx, d, q, query)
}

func runProtected(ctx context.Context, d *driver, q engine.ReadOnlyQueries, query string) (*result.ResultSet, bool, error) {
	stmtCtx, release := d.StatementContext(ctx)
	rs, err := q.QueryWithOptions(stmtCtx, query, cursor.ScanOptions{})
	return rs, release(), err
}

// admitAll stands in for the statement check, so that only the target can refuse.
type admitAll struct{}

func (admitAll) Classify(context.Context, classifier.Request) (classifier.Result, error) {
	return classifier.Result{Kind: classifier.KindDQL, StatementCount: 1}, nil
}

func targetOnly(t *testing.T, d *driver) engine.ReadOnlyQueries {
	t.Helper()
	q, err := d.ReadOnly()
	if err != nil {
		t.Fatal(err)
	}
	native := q.(engine.SQLReadOnly)
	native.Classifier = admitAll{}
	return native
}

// pinnedSession returns a pinned driver, the target's id of its session, and an
// observer on a connection of its own.
func pinnedSession(t *testing.T) (d *driver, id string, observer *sql.Conn) {
	t.Helper()
	observer, err := connect(t).DB().Conn(t.Context())
	if err != nil {
		t.Fatal("open observer")
	}
	t.Cleanup(func() { _ = observer.Close() })
	d = connect(t)
	if err := d.PinAgent(t.Context()); err != nil {
		t.Fatalf("pin: %v", err)
	}
	return d, sessionID(t, d), observer
}

func sessionID(t *testing.T, d *driver) string {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	rs, _, err := sessionRead(ctx, d, "SELECT current_setting('session_id')")
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	return rs.Rows[0][0].Text
}

func observe(t *testing.T, observer *sql.Conn, query string, args ...any) int {
	t.Helper()
	var n int
	if err := observer.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatalf("observe: %v", err)
	}
	return n
}

func change(t *testing.T, observer *sql.Conn, statements ...string) {
	t.Helper()
	for i, statement := range statements {
		if _, err := observer.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("change %d: %v", i, err)
		}
	}
}

func awaitObserved(t *testing.T, observer *sql.Conn, want int, query string, args ...any) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for observe(t, observer, query, args...) != want {
		if time.Now().After(deadline) {
			t.Fatalf("%s: want %d", query, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestReadOnlySessionOnly(t *testing.T) {
	var d any = &driver{}
	if _, ok := d.(transaction.ReadOnlySession); !ok {
		t.Error("CockroachDB must support protected read-only sessions")
	}
	if _, ok := d.(transaction.Interactive); ok {
		t.Error("CockroachDB must not support writable sessions")
	}
	if _, ok := d.(transaction.AtomicBatch); ok {
		t.Error("CockroachDB must not support atomic batches")
	}
	for _, tc := range []struct {
		sql    string
		manual bool
		read   bool
	}{
		{"SELECT 1", false, true},
		{"SELECT 1;", false, true},
		{"WITH c AS (SELECT 1 AS i) SELECT i FROM c", false, true},
		{"SELECT 1", true, false},
		{"INSERT INTO edits VALUES (1)", false, false},
		{"UPSERT INTO edits VALUES (1)", false, false},
		{"CREATE TABLE other (i int)", false, false},
		{"SELECT i FROM edits FOR UPDATE", false, false},
		{"SELECT i FROM edits FOR SHARE", false, false},
		{"SELECT i INTO other FROM edits", false, false},
		{"WITH c AS (DELETE FROM edits RETURNING i) SELECT i FROM c", false, false},
		{"EXPLAIN SELECT 1", false, false},
		{"EXPLAIN ANALYZE SELECT 1", false, false},
		{"SHOW TABLES", false, false},
		{"SHOW TRANSACTION STATUS", false, false},
		{"SELECT * FROM [SHOW TABLES]", false, false},
		{"CALL refresh()", false, false},
		{"SET autocommit_before_ddl = on", false, false},
		{"BEGIN", false, false},
		{"COMMIT", false, false},
		{"SELECT 1; SELECT 2", false, false},
		{"not a statement", false, false},
	} {
		cl, err := (&driver{}).ClassifySession(t.Context(), tc.sql, tc.manual)
		if read := err == nil && cl.Kind == classifier.KindDQL && cl.StatementCount == 1 && !cl.ReturnsRows; read != tc.read {
			t.Errorf("%q manual=%t: read = %t, want %t (%v)", tc.sql, tc.manual, read, tc.read, err)
		}
	}
}

func TestReadOnlySessionProtection(t *testing.T) {
	d, id, observer := pinnedSession(t)
	change(t, observer,
		"CREATE TABLE session_edits (i int)",
		"INSERT INTO session_edits VALUES (1)",
		"CREATE SEQUENCE session_seq",
		"CREATE FUNCTION session_write() RETURNS INT LANGUAGE SQL AS $$ INSERT INTO session_edits VALUES (9); SELECT 1 $$")
	t.Cleanup(func() {
		for _, drop := range []string{"DROP FUNCTION session_write", "DROP SEQUENCE session_seq", "DROP TABLE session_edits"} {
			_, _ = connect(t).DB().ExecContext(context.Background(), drop)
		}
	})
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	for want := int64(1); want <= 3; want++ {
		rs, _, err := sessionRead(ctx, d, "SELECT current_setting('transaction_read_only'), current_setting('default_transaction_read_only'), count(*) FROM session_edits")
		if err != nil || rs.Rows[0][0].Text != "on" || rs.Rows[0][1].Text != "off" || rs.Rows[0][2].Integer != want {
			t.Fatalf("read %d: read-only transaction or committed rows missing: %v", want, err)
		}
		// The target itself refuses, also schema changes.
		for _, write := range []string{
			"INSERT INTO session_edits VALUES (9)", "SELECT session_write()", "SELECT nextval('session_seq')",
			"SELECT i FROM session_edits FOR UPDATE", "CREATE TABLE session_other (i int)", "ALTER TABLE session_edits ADD COLUMN extra int",
		} {
			if _, _, err := runProtected(ctx, d, targetOnly(t, d), write); !errors.Is(err, engine.ErrReadOnlyViolation) {
				t.Fatalf("read %d: %s = %v, want a violation", want, write, err)
			}
		}
		if err := d.ReleaseLocks(ctx); err != nil {
			t.Fatalf("release: %v", err)
		}
		if got := sessionID(t, d); got != id {
			t.Fatalf("read %d moved from session %s to %s", want, id, got)
		}
		if observe(t, observer, "SELECT count(*) FROM [SHOW CLUSTER SESSIONS] WHERE session_id = $1 AND status = 'IDLE' AND active_queries = ''", id) != 1 {
			t.Fatalf("read %d left work on the target", want)
		}
		// An idle session must block no schema change and keep no snapshot.
		change(t, observer, "SET statement_timeout = '10s'", fmt.Sprintf("ALTER TABLE session_edits ADD COLUMN c%d int", want), "INSERT INTO session_edits (i) VALUES (1)")
	}
	if observe(t, observer, "SELECT (SELECT count(*) FROM session_edits WHERE i = 9) + (SELECT count(*) FROM [SHOW TABLES] WHERE table_name = 'session_other')") != 0 {
		t.Fatal("a refused write changed the target")
	}
	if err := d.Close(); err != nil {
		t.Fatal("close")
	}
	awaitObserved(t, observer, 0, "SELECT count(*) FROM [SHOW CLUSTER SESSIONS] WHERE session_id = $1", id)
}

// ReleaseLocks releases no advisory lock, because CockroachDB has none. A
// release that adds them must fail here.
func TestAdvisoryLocksExcludeNobody(t *testing.T) {
	d, _, observer := pinnedSession(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	rs, _, err := sessionRead(ctx, d, "SELECT pg_try_advisory_lock(383)::INT8")
	if err != nil || rs.Rows[0][0].Integer != 1 {
		t.Fatalf("first lock: %v", err)
	}
	if observe(t, observer, "SELECT pg_try_advisory_lock(383)::INT8") != 1 {
		t.Fatal("an advisory lock excluded another session, so ReleaseLocks must release it")
	}
	if n := observe(t, observer, `SELECT count(*) FROM pg_catalog.pg_proc WHERE proname LIKE '%advisory%'
		AND proname NOT IN ('pg_try_advisory_lock', 'pg_advisory_unlock', 'pg_advisory_unlock_shared', 'pg_advisory_unlock_all')`); n != 0 {
		t.Fatalf("%d new advisory lock functions; check whether they lock", n)
	}
}

func TestReadOnlySessionCancel(t *testing.T) {
	d, id, observer := pinnedSession(t)
	const running = "SELECT count(*) FROM [SHOW CLUSTER SESSIONS] WHERE session_id = $1 AND active_queries LIKE '%pg_sleep%'"
	for range 5 {
		ctx, stop := context.WithCancel(t.Context())
		type outcome struct {
			stopped bool
			err     error
		}
		done := make(chan outcome, 1)
		go func() {
			_, stopped, err := sessionRead(ctx, d, "SELECT pg_sleep(600)")
			done <- outcome{stopped, err}
		}()
		awaitObserved(t, observer, 1, running, id)
		stop()
		if out := <-done; out.err == nil || !out.stopped {
			t.Fatalf("interrupted read: stopped=%t, %v", out.stopped, out.err)
		}
		if err := d.ReleaseLocks(t.Context()); err != nil {
			t.Fatalf("release after an interrupt: %v", err)
		}
		if observe(t, observer, running, id) != 0 {
			t.Fatal("the target still runs the interrupted read")
		}
		if got := sessionID(t, d); got != id {
			t.Fatalf("interrupt cost session %s, now %s", id, got)
		}
	}
}

func TestReadOnlySessionFailsClosed(t *testing.T) {
	t.Run("ended", func(t *testing.T) {
		d, id, observer := pinnedSession(t)
		change(t, observer, fmt.Sprintf("CANCEL SESSION '%s'", id))
		awaitObserved(t, observer, 0, "SELECT count(*) FROM [SHOW CLUSTER SESSIONS] WHERE session_id = $1", id)
		if err := d.ReleaseLocks(t.Context()); err == nil {
			t.Fatal("released a lost session")
		}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		if _, _, err := sessionRead(ctx, d, "SELECT 1"); err == nil {
			t.Fatal("read moved to another session")
		}
	})
	t.Run("transaction left open", func(t *testing.T) {
		d, _, _ := pinnedSession(t)
		if err := d.BeginTx(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := d.ReleaseLocks(t.Context()); err == nil {
			t.Fatal("released a session with an open transaction")
		}
		if err := d.Rollback(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := d.ReleaseLocks(t.Context()); err != nil {
			t.Fatalf("release after the transaction ended: %v", err)
		}
	})
}
