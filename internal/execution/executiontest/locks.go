package executiontest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/execution"
)

// testLockingReads runs every locking read like the query service does. It
// checks that the rows are returned within the limits, and that all rows stay
// locked until the transaction ends.
func testLockingReads(t *testing.T, rt execution.Runtime, fx Fixture, scope execution.Scope) {
	ctx := context.Background()
	limits := execution.Limits{MaxRows: 2, MaxBytes: 1 << 20}
	reader, err := rt.Open(ctx, execution.OpenRequest{Scope: scope, Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	exec(t, rt, scope, reader.ID, fx.widgetsDDL())
	for range 3 {
		exec(t, rt, scope, reader.ID, keptInsert)
	}
	writerScope := intruderOf(scope)
	writer := open(t, rt, writerScope).ID
	writeLast := func(sql string, patience time.Duration) error {
		waiting, stop := context.WithTimeout(ctx, patience)
		defer stop()
		_, err := rt.Execute(waiting, writerScope, execution.ExecuteRequest{SessionID: writer, SQL: sql + " WHERE id = 3"})
		return err
	}
	for _, sql := range fx.LockingReads {
		read := lockingRead(t, reader, sql)
		read.Limits = limits
		if res, err := rt.Execute(ctx, scope, read); err != nil || len(res.Result.Rows) != 2 || !res.Result.Truncated {
			t.Fatalf("%q in auto-commit mode = %+v, %v, want two of three rows", sql, res.Result, err)
		}
		if err := writeLast("UPDATE widgets SET name = 'free'", stopTimeout); err != nil {
			t.Fatalf("a write after %q in auto-commit mode = %v, want no lock", sql, err)
		}
		if _, err := rt.SetMode(ctx, scope, reader.ID, execution.TxModeManual); err != nil {
			t.Fatal(err)
		}
		res, err := rt.Execute(ctx, scope, read)
		if err != nil || len(res.Result.Rows) != 2 || !res.Result.Truncated || res.Result.QueryCursorID != "" || !res.Transaction.Open {
			t.Fatalf("%q = %+v, %+v, %v, want two of three rows, an open transaction and no cursor", sql, res.Result, res.Transaction, err)
		}
		if err := writeLast("DELETE FROM widgets", 300*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a write to a row read by %q = %v, want it to wait for the lock", sql, err)
		}
		if _, err := rt.Rollback(ctx, scope, reader.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := rt.SetMode(ctx, scope, reader.ID, execution.TxModeAuto); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeLast("DELETE FROM widgets", stopTimeout); err != nil {
		t.Fatalf("a write after the rollback = %v, want the lock released", err)
	}
}

// testCancelLockingRead interrupts a locking read that waits for the lock of
// another session. The first of Fixture.LockingReads excludes itself.
func testCancelLockingRead(t *testing.T, rt execution.Runtime, fx Fixture) {
	ctx := context.Background()
	s := newCancelSession(t, rt, fx, execution.TxModeAuto, "lock")
	holderScope := intruderOf(s.scope)
	holder := open(t, rt, holderScope)
	for scope, id := range map[execution.Scope]execution.SessionID{s.scope: s.id, holderScope: holder.ID} {
		if _, err := rt.SetMode(ctx, scope, id, execution.TxModeManual); err != nil {
			t.Fatal(err)
		}
	}
	s.manual = true
	read := lockingRead(t, holder, fx.LockingReads[0])
	if _, err := rt.Execute(ctx, holderScope, read); err != nil {
		t.Fatal(err)
	}
	s.requireUsable(t)
	read.SessionID = s.id
	s.requireStops(t, func(ctx context.Context) error {
		_, err := rt.Execute(ctx, s.scope, read)
		return err
	})
	if _, err := rt.Rollback(ctx, holderScope, holder.ID); err != nil {
		t.Fatal(err)
	}
	if res, err := rt.Execute(ctx, s.scope, read); err != nil || len(res.Result.Rows) != 1 {
		t.Fatalf("locking read after the lock was released = %+v, %v, want one row", res.Result, err)
	}
}

// lockingRead builds the request for sql from the classification of the
// session's engine.
func lockingRead(t *testing.T, session execution.SessionInfo, sql string) execution.ExecuteRequest {
	t.Helper()
	driver, err := engine.New(session.Driver)
	if err != nil {
		t.Fatal(err)
	}
	classified, err := driver.(classifier.Classifier).Classify(context.Background(), classifier.Request{SQL: sql})
	if err != nil || classified.Kind != classifier.KindUnknown {
		t.Fatalf("Classify(%q) = %+v, %v, want unknown", sql, classified, err)
	}
	return execution.ExecuteRequest{
		SessionID: session.ID, SQL: sql, ReturnsRows: classified.ReturnsRows,
		Limits: execution.Limits{MaxRows: 10, MaxBytes: 1 << 20},
	}
}
