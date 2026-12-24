//go:build integration

package oracle

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/execution"
)

// lockingReadRows is more than go-ora reads with the first answer of the server.
const lockingReadRows = 300

func newLockingReadSession(t *testing.T) cancelSession {
	t.Helper()
	s := newCancelSession(t)
	s.commit(t)
	mustExec(t, s.d, "CREATE TABLE locked_prices (id NUMBER PRIMARY KEY, note CLOB)")
	t.Cleanup(func() { dropQuietly(s.d, "DROP TABLE locked_prices PURGE") })
	mustExec(t, s.d, "INSERT INTO locked_prices SELECT LEVEL, RPAD('x', 3000, 'x') FROM dual CONNECT BY LEVEL <= 300")
	return s
}

// lockingRead builds the request like the query service does.
func (s cancelSession) lockingRead(t *testing.T, sql string) execution.ExecuteRequest {
	t.Helper()
	classified, err := s.d.Classify(context.Background(), classifier.Request{SQL: sql})
	if err != nil || classified.Kind != classifier.KindUnknown || !classified.ReturnsRows {
		t.Fatalf("Classify(%q) = %+v, %v, want unknown with rows", sql, classified, err)
	}
	return execution.ExecuteRequest{SessionID: s.id, SQL: sql, ReturnsRows: true, Limits: execution.Limits{MaxRows: 1000, MaxBytes: 16 << 20}}
}

// rowLocked tries to lock a row outside the session.
func (s cancelSession) rowLocked(t *testing.T, id int) bool {
	t.Helper()
	tx, err := s.d.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	err = tx.QueryRow("SELECT id FROM locked_prices WHERE id = :1 FOR UPDATE NOWAIT", id).Scan(&id)
	if err != nil && !strings.Contains(err.Error(), "ORA-00054") {
		t.Fatal(err)
	}
	return err != nil
}

func TestOracleLockingReadReturnsRowsAndKeepsTheLock(t *testing.T) {
	ctx := context.Background()
	s := newLockingReadSession(t)
	for sql, locked := range map[string]int{
		"SELECT id, note FROM locked_prices ORDER BY id FOR UPDATE;": lockingReadRows,
		"SELECT * FROM locked_prices FOR UPDATE OF id NOWAIT":        lockingReadRows,
		"SELECT id FROM locked_prices FOR UPDATE WAIT 3":             lockingReadRows,
		// The server locks these rows only when they are read.
		"SELECT id FROM locked_prices ORDER BY id FOR UPDATE SKIP LOCKED": 1,
	} {
		read := s.lockingRead(t, sql)
		if _, err := s.rt.SetMode(ctx, cancelTestScope, s.id, execution.TxModeAuto); err != nil {
			t.Fatal(err)
		}
		if res, err := s.rt.Execute(ctx, cancelTestScope, read); err != nil || len(res.Result.Rows) != lockingReadRows {
			t.Errorf("%q in auto-commit mode: %v, want all rows", sql, err)
		}
		if s.rowLocked(t, locked) {
			t.Errorf("%q in auto-commit mode left a lock", sql)
		}

		if _, err := s.rt.SetMode(ctx, cancelTestScope, s.id, execution.TxModeManual); err != nil {
			t.Fatal(err)
		}
		read.Limits.MaxRows = 2
		res, err := s.rt.Execute(ctx, cancelTestScope, read)
		if err != nil || len(res.Result.Rows) != 2 || res.Result.TruncationReason != cursor.TruncationReasonMaxRows || !res.Transaction.Open {
			t.Fatalf("%q = %+v, %v, want two rows and an open transaction", sql, res, err)
		}
		if !s.rowLocked(t, locked) {
			t.Errorf("%q does not hold its lock in the open transaction", sql)
		}
		if _, err := s.rt.Rollback(ctx, cancelTestScope, s.id); err != nil {
			t.Fatal(err)
		}
		if s.rowLocked(t, locked) {
			t.Errorf("%q still holds its lock after the rollback", sql)
		}
	}
}

func TestOracleCancelledLockingReadDiscardsTheSession(t *testing.T) {
	ctx := context.Background()
	s := newLockingReadSession(t)
	s.insert(t)
	holder, err := s.d.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	if _, err := holder.Exec("UPDATE locked_prices SET note = 'held' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	read := s.lockingRead(t, "SELECT id FROM locked_prices FOR UPDATE")
	done := make(chan error, 1)
	go func() {
		_, err := s.rt.Execute(ctx, cancelTestScope, read)
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if err := s.rt.Cancel(ctx, cancelTestScope, s.id); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Execute() = %v, want context.Canceled", err)
	}
	// The server ends the wait for the lock only when the lock is free, so the
	// session closes in the background until then.
	if err := holder.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rt.RevokeConnection(ctx, cancelTestScope.ConnectionID); err != nil {
		t.Fatal(err)
	}
	s.requireCommitted(t, 1)
	if s.rowLocked(t, 1) {
		t.Error("the discarded session still holds a lock")
	}
}
