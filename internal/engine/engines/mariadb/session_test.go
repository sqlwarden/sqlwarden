package mariadb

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
	stmtCtx, release := d.StatementContext(ctx)
	rs, err := q.QueryWithOptions(stmtCtx, query, cursor.ScanOptions{})
	return rs, release(), err
}

// pinnedSession returns a pinned driver, the server id of its connection, and an
// observer on a connection of its own.
func pinnedSession(t *testing.T) (d *driver, id int64, observer *sql.Conn) {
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

func sessionID(t *testing.T, d *driver) int64 {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	rs, _, err := sessionRead(ctx, d, "SELECT CONNECTION_ID()")
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	return rs.Rows[0][0].Integer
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

func TestReadOnlySessionOnly(t *testing.T) {
	var d any = &driver{}
	if _, ok := d.(transaction.ReadOnlySession); !ok {
		t.Error("MariaDB must support protected read-only sessions")
	}
	if _, ok := d.(transaction.Interactive); ok {
		t.Error("MariaDB must not support writable sessions")
	}
	if _, ok := d.(transaction.AtomicBatch); ok {
		t.Error("MariaDB must not support atomic batches")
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
		{"CREATE TABLE other (i int)", false, false},
		{"SELECT i FROM edits FOR UPDATE", false, false},
		{"SELECT i FROM edits LOCK IN SHARE MODE", false, false},
		{"SELECT 1 INTO @x", false, false},
		{"SELECT 1 /*! , 2 */", false, false},
		{"SELECT 1 /*M! , 2 */", false, false},
		{"SELECT NEXT VALUE FOR action_seq", false, false},
		{"EXPLAIN SELECT 1", false, false},
		{"ANALYZE SELECT 1", false, false},
		{"SHOW TABLES", false, false},
		{"VALUES (1)", false, false},
		{"SET STATEMENT max_statement_time=1 FOR SELECT 1", false, false},
		{"EXECUTE IMMEDIATE 'SELECT 1'", false, false},
		{"BEGIN NOT ATOMIC SELECT 1; END", false, false},
		{"CALL refresh()", false, false},
		{"SET @x=1", false, false},
		{"START TRANSACTION", false, false},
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
		"CREATE TABLE session_edits (i int) ENGINE=InnoDB",
		"CREATE TABLE session_side (i int) ENGINE=MyISAM",
		"INSERT INTO session_edits VALUES (1)",
		"CREATE FUNCTION session_write() RETURNS int MODIFIES SQL DATA BEGIN SET SESSION tx_read_only=OFF; INSERT INTO session_edits VALUES (9); RETURN 1; END",
		"CREATE FUNCTION session_side_write() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO session_side VALUES (9); RETURN 1; END",
		"CREATE FUNCTION session_settings() RETURNS int BEGIN SET SESSION tx_read_only=OFF; SET SESSION completion_type=1; RETURN 1; END")
	t.Cleanup(func() {
		_, _ = connect(t).DB().ExecContext(context.Background(), "DROP TABLE session_edits, session_side")
		for _, name := range []string{"session_write", "session_side_write", "session_settings"} {
			_, _ = connect(t).DB().ExecContext(context.Background(), "DROP FUNCTION "+name)
		}
	})
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	for want := int64(1); want <= 3; want++ {
		rs, _, err := sessionRead(ctx, d, "SELECT @@in_transaction, COUNT(*), GET_LOCK('session_a',0)+GET_LOCK('session_b',0) FROM session_edits")
		if err != nil || rs.Rows[0][0].Integer != 1 || rs.Rows[0][1].Integer != want || rs.Rows[0][2].Integer != 2 {
			t.Fatalf("read %d: transaction, committed rows or locks missing: %v", want, err)
		}
		for _, write := range []string{"SELECT session_write()", "SELECT session_side_write()"} {
			if _, _, err := sessionRead(ctx, d, write); !errors.Is(err, engine.ErrReadOnlyViolation) {
				t.Fatalf("read %d: %s = %v, want a violation", want, write, err)
			}
		}
		if _, _, err := sessionRead(ctx, d, "SELECT session_settings()"); err != nil {
			t.Fatalf("settings: %v", err)
		}
		if err := d.ReleaseLocks(ctx); err != nil {
			t.Fatalf("release: %v", err)
		}
		if rs, err := d.Query(ctx, "SELECT @@in_transaction"); err != nil || rs.Rows[0][0].Text != "0" {
			t.Fatalf("read %d left a transaction open: %v", want, err)
		}
		if observe(t, observer, "SELECT IS_USED_LOCK('session_a') IS NOT NULL OR IS_USED_LOCK('session_b') IS NOT NULL") != 0 {
			t.Fatalf("read %d left a named lock", want)
		}
		if got := sessionID(t, d); got != id {
			t.Fatalf("read %d moved from connection %d to %d", want, id, got)
		}
		// An idle session must hold no metadata lock and no snapshot.
		change(t, observer, "SET SESSION lock_wait_timeout=1", "ALTER TABLE session_edits FORCE", "INSERT INTO session_edits VALUES (1)")
	}
	if observe(t, observer, "SELECT (SELECT COUNT(*) FROM session_edits WHERE i=9) + (SELECT COUNT(*) FROM session_side)") != 0 {
		t.Fatal("a refused write changed a table")
	}
	if err := d.Close(); err != nil {
		t.Fatal("close")
	}
	awaitObserved(t, observer, 0, "SELECT COUNT(*) FROM information_schema.processlist WHERE ID=?", id)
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

func TestReadOnlySessionCancel(t *testing.T) {
	d, id, observer := pinnedSession(t)
	if observe(t, observer, "SELECT GET_LOCK('session_gate',0)") != 1 {
		t.Fatal("take gate")
	}
	// A killed wait returns NULL. The second row makes the server report the
	// interrupt.
	const wait = "SELECT GET_LOCK('session_gate',600) FROM (SELECT 1 UNION ALL SELECT 2) AS two"
	for range 5 {
		ctx, stop := context.WithCancel(t.Context())
		type outcome struct {
			stopped bool
			err     error
		}
		done := make(chan outcome, 1)
		go func() {
			_, stopped, err := sessionRead(ctx, d, wait)
			done <- outcome{stopped, err}
		}()
		awaitObserved(t, observer, 1, "SELECT COUNT(*) FROM information_schema.processlist WHERE ID=? AND STATE='User lock'", id)
		stop()
		if out := <-done; out.err == nil || !out.stopped {
			t.Fatalf("interrupted read: stopped=%t, %v", out.stopped, out.err)
		}
		if err := d.ReleaseLocks(t.Context()); err != nil {
			t.Fatalf("release after an interrupt: %v", err)
		}
		if observe(t, observer, "SELECT COUNT(*) FROM information_schema.processlist WHERE ID=? AND COMMAND<>'Sleep'", id) != 0 {
			t.Fatal("the target still runs the interrupted read")
		}
		if got := sessionID(t, d); got != id {
			t.Fatalf("interrupt cost connection %d, now %d", id, got)
		}
	}
	// An interrupt that finds no statement must not hit a later one.
	change(t, observer, fmt.Sprintf("KILL QUERY %d", id))
	if err := d.ReleaseLocks(t.Context()); err != nil {
		t.Fatalf("release after a late interrupt: %v", err)
	}
	if got := sessionID(t, d); got != id {
		t.Fatal("late interrupt cost the connection")
	}
}

func TestReadOnlySessionFailsClosed(t *testing.T) {
	t.Run("killed", func(t *testing.T) {
		d, id, observer := pinnedSession(t)
		change(t, observer, fmt.Sprintf("KILL CONNECTION %d", id))
		requireEnded(t, d, id, observer)
	})
	t.Run("released by rollback", func(t *testing.T) {
		d, id, observer := pinnedSession(t)
		change(t, observer, "CREATE FUNCTION session_end() RETURNS int BEGIN SET SESSION completion_type=2; RETURN 1; END")
		defer change(t, observer, "DROP FUNCTION session_end")
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		_, _, _ = sessionRead(ctx, d, "SELECT session_end()")
		requireEnded(t, d, id, observer)
	})
}

// requireEnded checks that a session whose connection id is gone cannot go on.
func requireEnded(t *testing.T, d *driver, id int64, observer *sql.Conn) {
	t.Helper()
	awaitObserved(t, observer, 0, "SELECT COUNT(*) FROM information_schema.processlist WHERE ID=?", id)
	if err := d.ReleaseLocks(t.Context()); err == nil {
		t.Fatal("released a lost connection")
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	if _, _, err := sessionRead(ctx, d, "SELECT 1"); err == nil {
		t.Fatal("read moved to another connection")
	}
}
