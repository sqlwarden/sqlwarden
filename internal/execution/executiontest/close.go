package executiontest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/execution"
)

// testCloseStopsStatements checks that closing a cursor with unread rows stops
// its statement on the target and leaves the session, and a manual
// transaction, usable.
func testCloseStopsStatements(t *testing.T, rt execution.Runtime, fx Fixture) {
	results := []struct {
		name string
		slug string
		sql  string
	}{
		{"many unread rows", "many", fx.manyRows()},
		{"slow unread rows", "slow", fx.slowPages()},
	}
	for _, mode := range []execution.TxMode{execution.TxModeAuto, execution.TxModeManual} {
		for _, result := range results {
			t.Run(string(mode)+"/"+result.name, func(t *testing.T) {
				s := newCancelSession(t, rt, fx, mode, "close-"+result.slug)
				cursorID := s.openCursor(t, result.sql)
				s.closeCursor(t, cursorID)
				s.requireNothingRunning(t)
				s.closeCursor(t, cursorID)
				_, err := rt.Fetch(context.Background(), s.scope, execution.FetchRequest{SessionID: s.id, CursorID: cursorID})
				requireCode(t, err, execution.FailureCursorLost)
				s.requireKept(t)
			})
		}
		t.Run(string(mode)+"/during a fetch", func(t *testing.T) {
			s := newCancelSession(t, rt, fx, mode, "close-reading")
			fetch := s.openPaged(t, fx)
			done := s.start(context.Background(), t, func(ctx context.Context) error {
				_, err := rt.Fetch(ctx, s.scope, fetch)
				return err
			})
			s.closeCursor(t, fetch.CursorID)
			if err := awaitStopped(t, done); !errors.Is(err, context.Canceled) {
				t.Fatalf("Fetch() of a cursor closed meanwhile = %v, want context.Canceled", err)
			}
			s.requireNothingRunning(t)
			s.requireKept(t)
		})
		t.Run(string(mode)+"/an exhausted cursor", func(t *testing.T) {
			s := newCancelSession(t, rt, fx, mode, "close-read")
			exec(t, rt, s.scope, s.id, "DELETE FROM widgets")
			exec(t, rt, s.scope, s.id, "INSERT INTO widgets(name) VALUES ('a'), ('b')")
			cursorID := s.openCursor(t, "SELECT id FROM widgets")
			page, err := rt.Fetch(context.Background(), s.scope, execution.FetchRequest{SessionID: s.id, CursorID: cursorID, PageSize: 10})
			if err != nil || !page.Exhausted {
				t.Fatalf("Fetch() = %+v, %v, want the end of the result", page, err)
			}
			s.closeCursor(t, cursorID)
			if n := rowCount(t, rt, s.scope, s.id); n != 2 {
				t.Fatalf("rows after closing an exhausted cursor = %d, want 2", n)
			}
		})
	}
	t.Run("auto/while another statement runs", func(t *testing.T) {
		s := newCancelSession(t, rt, fx, execution.TxModeAuto, "close-busy")
		cursorID := s.openCursor(t, fx.manyRows())
		done := s.start(context.Background(), t, func(ctx context.Context) error {
			_, err := rt.Query(ctx, s.scope, execution.QueryRequest{SessionID: s.id, SQL: fx.slowQuery()})
			return err
		})
		s.closeCursor(t, cursorID)
		select {
		case err := <-done:
			t.Fatalf("closing a cursor ended another statement: %v", err)
		case <-time.After(200 * time.Millisecond):
		}
		if err := rt.Cancel(context.Background(), s.scope, s.id); err != nil {
			t.Fatal(err)
		}
		if err := awaitStopped(t, done); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled Query() = %v, want context.Canceled", err)
		}
		s.requireNothingRunning(t)
	})
	if fx.ReturningInsert != "" {
		testCloseKeepsWrites(t, rt, fx)
	}
}

// testCloseKeepsWrites checks that a statement that changes data and returns
// rows is never undone because its rows were not all read.
func testCloseKeepsWrites(t *testing.T, rt execution.Runtime, fx Fixture) {
	for _, mode := range []execution.TxMode{execution.TxModeAuto, execution.TxModeManual} {
		t.Run(string(mode)+"/a write that returns rows is kept", func(t *testing.T) {
			s := newCancelSession(t, rt, fx, mode, "close-write")
			s.closeCursor(t, s.openCursor(t, fx.ReturningInsert))
			if s.manual {
				if status, err := rt.Commit(context.Background(), s.scope, s.id); err != nil || status.Open {
					t.Fatalf("Commit() = %+v, %v", status, err)
				}
			}
			if n := rowCount(t, rt, s.scope, s.id); n != ReturningInsertRows+1 {
				t.Fatalf("rows = %d, want the %d returned by the write and the one before it", n, ReturningInsertRows)
			}
		})
	}
}

// openCursor opens a cursor on sql and reads only its first row.
func (s cancelSession) openCursor(t *testing.T, sql string) execution.CursorID {
	t.Helper()
	query, err := s.rt.Query(context.Background(), s.scope, execution.QueryRequest{
		SessionID: s.id, SQL: sql, UseCursor: true, PageSize: 1,
	})
	if err != nil || query.CursorID == "" {
		t.Fatalf("Query() = %+v, %v, want an open cursor", query, err)
	}
	return query.CursorID
}

func (s cancelSession) closeCursor(t *testing.T, id execution.CursorID) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.rt.CloseCursor(context.Background(), s.scope, s.id, id) }()
	if err := awaitStopped(t, done); err != nil {
		t.Fatalf("CloseCursor() = %v", err)
	}
}

// requireKept checks that the session is usable and that a manual transaction
// is still the one that holds the insert made before the cursor was opened.
func (s cancelSession) requireKept(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if s.manual {
		status, err := s.rt.Status(ctx, s.scope, s.id)
		if err != nil || !status.Open || len(status.Statements) == 0 || status.Statements[0] != keptInsert {
			t.Fatalf("Status() = %+v, %v, want the transaction open with %q pending", status, err, keptInsert)
		}
	}
	s.requireUsable(t)
	if s.manual {
		if status, err := s.rt.Commit(ctx, s.scope, s.id); err != nil || status.Open {
			t.Fatalf("Commit() = %+v, %v", status, err)
		}
		s.requireUsable(t)
	}
}
