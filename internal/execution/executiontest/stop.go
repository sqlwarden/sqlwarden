package executiontest

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/execution"
)

const laterInsert = "INSERT INTO widgets(name) VALUES ('later')"

// cursorStopper is something the user does in an open transaction that stops
// the half-read result in it.
type cursorStopper struct {
	name   string
	reason execution.StopReason
	run    func(ctx context.Context, s cancelSession) error
	// inserts is the number of widgets it adds.
	inserts int
}

func cursorStoppers() []cursorStopper {
	return []cursorStopper{
		{"another write", execution.StoppedByStatement, func(ctx context.Context, s cancelSession) error {
			_, err := s.rt.Execute(ctx, s.scope, execution.ExecuteRequest{SessionID: s.id, SQL: laterInsert})
			return err
		}, 1},
		{"another cursor", execution.StoppedByStatement, func(ctx context.Context, s cancelSession) error {
			_, err := s.rt.Query(ctx, s.scope, execution.QueryRequest{SessionID: s.id, SQL: "SELECT 1", UseCursor: true})
			return err
		}, 0},
		{"an explain", execution.StoppedByStatement, func(ctx context.Context, s cancelSession) error {
			_, err := s.rt.Execute(ctx, s.scope, execution.ExecuteRequest{SessionID: s.id, Explain: &explain.Plan{Statement: "EXPLAIN SELECT 1"}})
			return err
		}, 0},
		{"a commit", execution.StoppedByCommit, func(ctx context.Context, s cancelSession) error {
			_, err := s.rt.Commit(ctx, s.scope, s.id)
			return err
		}, 0},
	}
}

// testTransactionStopsCursors checks that work in an open transaction stops the
// half-read result in it instead of reading the rest, says so, and keeps
// everything else in the transaction.
func testTransactionStopsCursors(t *testing.T, rt execution.Runtime, fx Fixture) {
	for _, stopper := range cursorStoppers() {
		t.Run(stopper.name, func(t *testing.T) {
			s := newCancelSession(t, rt, fx, execution.TxModeManual, "stop-"+stopper.name)
			cursorID := s.openCursor(t, fx.manyRows())
			s.stop(t, stopper)
			s.requireNothingRunning(t)
			s.requireStoppedCursor(t, cursorID, stopper.reason)
			s.requireCommitted(t, 1+stopper.inserts)
		})
		t.Run(stopper.name+"/during a fetch", func(t *testing.T) {
			s := newCancelSession(t, rt, fx, execution.TxModeManual, "stop-reading-"+stopper.name)
			fetch := s.openPaged(t, fx)
			fetched := s.start(context.Background(), t, func(ctx context.Context) error {
				_, err := rt.Fetch(ctx, s.scope, fetch)
				return err
			})
			s.stop(t, stopper)
			requireStopReason(t, awaitStopped(t, fetched), stopper.reason)
			s.requireNothingRunning(t)
			s.requireCommitted(t, 1+stopper.inserts)
		})
		if fx.ReturningInsert == "" {
			continue
		}
		t.Run(stopper.name+"/keeps a write that returns rows", func(t *testing.T) {
			s := newCancelSession(t, rt, fx, execution.TxModeManual, "stop-write-"+stopper.name)
			s.openCursor(t, fx.ReturningInsert)
			s.stop(t, stopper)
			s.requireCommitted(t, 1+stopper.inserts+ReturningInsertRows)
		})
	}
	t.Run("a commit without a transaction leaves a cursor open", func(t *testing.T) {
		s := newCancelSession(t, rt, fx, execution.TxModeAuto, "stop-none")
		cursorID := s.openCursor(t, fx.manyRows())
		if _, err := rt.Commit(context.Background(), s.scope, s.id); !errors.Is(err, execution.ErrNoOpenTransaction) {
			t.Fatalf("Commit() = %v, want ErrNoOpenTransaction", err)
		}
		if _, err := rt.Fetch(context.Background(), s.scope, execution.FetchRequest{SessionID: s.id, CursorID: cursorID, PageSize: 1}); err != nil {
			t.Fatalf("Fetch() = %v, want the cursor still open", err)
		}
	})
}

func (s cancelSession) stop(t *testing.T, stopper cursorStopper) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- stopper.run(context.Background(), s) }()
	if err := awaitStopped(t, done); err != nil {
		t.Fatalf("%s with a half-read result = %v", stopper.name, err)
	}
}

// requireStoppedCursor checks that both the transaction status and a later
// fetch say why the cursor ended.
func (s cancelSession) requireStoppedCursor(t *testing.T, id execution.CursorID, reason execution.StopReason) {
	t.Helper()
	status, err := s.rt.Status(context.Background(), s.scope, s.id)
	if want := (execution.StoppedCursor{ID: id, Reason: reason}); err != nil || !slices.Contains(status.StoppedCursors, want) {
		t.Fatalf("Status() = %+v, %v, want the stopped cursor %+v", status, err, want)
	}
	_, err = s.rt.Fetch(context.Background(), s.scope, execution.FetchRequest{SessionID: s.id, CursorID: id})
	requireStopReason(t, err, reason)
}

func requireStopReason(t *testing.T, err error, want execution.StopReason) {
	t.Helper()
	requireCode(t, err, execution.FailureCursorLost)
	var stopped *execution.CursorStoppedError
	if !errors.As(err, &stopped) || stopped.Reason != want {
		t.Fatalf("Fetch() of a stopped cursor = %v, want the reason %q", err, want)
	}
}

// requireCommitted commits the transaction, if it is still open, and checks the
// number of widgets in it.
func (s cancelSession) requireCommitted(t *testing.T, want int) {
	t.Helper()
	ctx := context.Background()
	status, err := s.rt.Status(ctx, s.scope, s.id)
	if err != nil {
		t.Fatal(err)
	}
	if status.Open {
		if status, err = s.rt.Commit(ctx, s.scope, s.id); err != nil || status.Open {
			t.Fatalf("Commit() = %+v, %v", status, err)
		}
	}
	// A rollback now would undo rows that were not really committed.
	if n := rowCount(t, s.rt, s.scope, s.id); n != want {
		t.Fatalf("rows in the transaction = %d, want %d", n, want)
	}
	if _, err := s.rt.Rollback(ctx, s.scope, s.id); err != nil {
		t.Fatal(err)
	}
	if n := rowCount(t, s.rt, s.scope, s.id); n != want {
		t.Fatalf("committed rows = %d, want %d", n, want)
	}
}
