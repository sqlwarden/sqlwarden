package executiontest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/execution"
)

// stopTimeout bounds how long a cancelled statement may take to disappear
// from the target.
const stopTimeout = 5 * time.Second

func testCancelStopsStatements(t *testing.T, rt execution.Runtime, fx Fixture) {
	reads := []struct {
		name string
		slug string
		req  execution.QueryRequest
	}{
		{"a buffered query", "buffered", execution.QueryRequest{SQL: fx.slowQuery()}},
		{"a buffered query after its first row", "buffered-rows", execution.QueryRequest{SQL: fx.slowPages()}},
		{"a cursor before its first row", "cursor-open", execution.QueryRequest{SQL: fx.slowQuery(), UseCursor: true, PageSize: 10}},
		{"a cursor inside its first page", "cursor-page", execution.QueryRequest{SQL: fx.slowPages(), UseCursor: true, PageSize: 10}},
	}
	for _, mode := range []execution.TxMode{execution.TxModeAuto, execution.TxModeManual} {
		for _, read := range reads {
			t.Run(string(mode)+"/"+read.name, func(t *testing.T) {
				s := newCancelSession(t, rt, fx, mode, read.slug)
				req := read.req
				req.SessionID = s.id
				s.requireStops(t, func(ctx context.Context) error {
					_, err := rt.Query(ctx, s.scope, req)
					return err
				})
			})
		}
		t.Run(string(mode)+"/a cursor fetch", func(t *testing.T) {
			s := newCancelSession(t, rt, fx, mode, "fetch")
			s.requireStops(t, func(ctx context.Context) error {
				_, err := rt.Fetch(ctx, s.scope, s.openPaged(t, fx))
				return err
			})
		})
		t.Run(string(mode)+"/a cancelled cursor is lost", func(t *testing.T) {
			s := newCancelSession(t, rt, fx, mode, "lost")
			fetch := s.openPaged(t, fx)
			err := s.interruptByRequest(t, func(ctx context.Context) error {
				_, err := rt.Fetch(ctx, s.scope, fetch)
				return err
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("interrupted Fetch() = %v, want context.Canceled", err)
			}
			_, err = rt.Fetch(context.Background(), s.scope, fetch)
			requireCode(t, err, execution.FailureCursorLost)
			s.requireUsable(t)
		})
		t.Run(string(mode)+"/an idle cursor survives a cancel", func(t *testing.T) {
			s := newCancelSession(t, rt, fx, mode, "idle")
			testIdleCursorSurvives(t, s, fx)
		})
		t.Run(string(mode)+"/closing the session stops a fetch", func(t *testing.T) {
			s := newCancelSession(t, rt, fx, mode, "close-fetch")
			fetch := s.openPaged(t, fx)
			done := s.start(context.Background(), t, func(ctx context.Context) error {
				_, err := rt.Fetch(ctx, s.scope, fetch)
				return err
			})
			if err := rt.Close(context.Background(), s.scope, s.id); err != nil {
				t.Fatal(err)
			}
			if err := awaitStopped(t, done); err == nil {
				t.Fatal("Fetch() on a closed session returned no error")
			}
			s.requireNothingRunning(t)
		})
		t.Run(string(mode)+"/revoking the session stops an idle cursor", func(t *testing.T) {
			s := newCancelSession(t, rt, fx, mode, "revoke-idle")
			s.openPaged(t, fx)
			done := make(chan error, 1)
			go func() {
				_, err := rt.RevokeConnection(context.Background(), s.scope.ConnectionID)
				done <- err
			}()
			if err := awaitStopped(t, done); err != nil {
				t.Fatal(err)
			}
			s.requireNothingRunning(t)
		})
	}
}

// testIdleCursorSurvives checks that neither the end of the request that
// opened a cursor nor a cancel that finds nothing running ends the cursor.
func testIdleCursorSurvives(t *testing.T, s cancelSession, fx Fixture) {
	opening, endRequest := context.WithCancel(context.Background())
	query, err := s.rt.Query(opening, s.scope, execution.QueryRequest{
		SessionID: s.id, SQL: fx.slowPages(), UseCursor: true, PageSize: 1,
	})
	endRequest()
	if err != nil || query.CursorID == "" {
		t.Fatalf("Query() = %+v, %v, want an open cursor", query, err)
	}
	if err := s.rt.Cancel(context.Background(), s.scope, s.id); err != nil {
		t.Fatal(err)
	}
	fetch := execution.FetchRequest{SessionID: s.id, CursorID: query.CursorID, PageSize: 1}

	ended, end := context.WithCancel(context.Background())
	end()
	if _, err := s.rt.Fetch(ended, s.scope, fetch); !errors.Is(err, context.Canceled) {
		t.Fatalf("Fetch() for a request that already ended = %v, want context.Canceled", err)
	}

	page, err := s.rt.Fetch(context.Background(), s.scope, fetch)
	if err != nil || page.Result == nil || len(page.Result.Rows) != 1 {
		t.Fatalf("Fetch() after the opening request ended = %+v, %v, want the second row", page, err)
	}
}

// cancelSession is a session whose statements a test interrupts. In manual
// commit mode it holds an open transaction with one insert.
type cancelSession struct {
	rt     execution.Runtime
	fx     Fixture
	scope  execution.Scope
	id     execution.SessionID
	manual bool
}

const keptInsert = "INSERT INTO widgets(name) VALUES ('kept')"

func newCancelSession(t *testing.T, rt execution.Runtime, fx Fixture, mode execution.TxMode, slug string) cancelSession {
	t.Helper()
	scope := fx.isolated("stop-" + string(mode) + "-" + slug)
	s := cancelSession{rt: rt, fx: fx, scope: scope, id: open(t, rt, scope).ID, manual: mode == execution.TxModeManual}
	// The sessions of the whole suite would exceed the server's connections.
	t.Cleanup(func() { _ = rt.Close(context.Background(), scope, s.id) })
	exec(t, rt, scope, s.id, fx.widgetsDDL())
	if s.manual {
		if _, err := rt.SetMode(context.Background(), scope, s.id, mode); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, rt, scope, s.id, keptInsert)
	return s
}

// openPaged opens a cursor on the paged query and returns the request for a
// page that does not fill until the target is interrupted.
func (s cancelSession) openPaged(t *testing.T, fx Fixture) execution.FetchRequest {
	t.Helper()
	query, err := s.rt.Query(context.Background(), s.scope, execution.QueryRequest{
		SessionID: s.id, SQL: fx.slowPages(), UseCursor: true, PageSize: 1,
	})
	if err != nil || query.CursorID == "" {
		t.Fatalf("Query() = %+v, %v, want an open cursor", query, err)
	}
	return execution.FetchRequest{SessionID: s.id, CursorID: query.CursorID, PageSize: 10}
}

// requireStops interrupts run once through its request and once through
// Cancel, and checks each time that the target stopped and that the session,
// and a manual transaction, stay usable.
func (s cancelSession) requireStops(t *testing.T, run func(ctx context.Context) error) {
	t.Helper()
	for _, how := range []struct {
		name      string
		interrupt func(*testing.T, func(context.Context) error) error
	}{
		{"cancelled request", s.interruptByRequest},
		{"Cancel", s.interruptByCancel},
	} {
		err := how.interrupt(t, run)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("statement interrupted by a %s = %v, want context.Canceled", how.name, err)
		}
		if errors.Is(err, execution.ErrStopUnconfirmed) {
			t.Fatalf("statement interrupted by a %s = %v, want a confirmed stop", how.name, err)
		}
		s.requireNothingRunning(t)
		s.requireUsable(t)
	}
	if s.manual {
		if status, err := s.rt.Commit(context.Background(), s.scope, s.id); err != nil || status.Open {
			t.Fatalf("Commit() after interrupted statements = %+v, %v", status, err)
		}
		s.requireUsable(t)
	}
}

func (s cancelSession) interruptByRequest(t *testing.T, run func(context.Context) error) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := s.start(ctx, t, run)
	cancel()
	return awaitStopped(t, done)
}

func (s cancelSession) interruptByCancel(t *testing.T, run func(context.Context) error) error {
	t.Helper()
	done := s.start(context.Background(), t, run)
	if err := s.rt.Cancel(context.Background(), s.scope, s.id); err != nil {
		t.Fatal(err)
	}
	return awaitStopped(t, done)
}

// start runs the statement and returns once it has been running for a while.
func (s cancelSession) start(ctx context.Context, t *testing.T, run func(context.Context) error) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	select {
	case err := <-done:
		t.Fatalf("statement ended before it was interrupted: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if s.fx.RunningStatements != nil && s.fx.RunningStatements(t, s.scope) == 0 {
		t.Fatal("the target does not report the statement as running")
	}
	return done
}

func awaitStopped(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(stopTimeout):
		t.Fatal("the statement was not interrupted")
		return nil
	}
}

func (s cancelSession) requireNothingRunning(t *testing.T) {
	t.Helper()
	if s.fx.RunningStatements == nil {
		return
	}
	deadline := time.Now().Add(stopTimeout)
	for s.fx.RunningStatements(t, s.scope) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the interrupted statement is still running on the target")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s cancelSession) requireUsable(t *testing.T) {
	t.Helper()
	if n := rowCount(t, s.rt, s.scope, s.id); n != 1 {
		t.Fatalf("rows after an interrupted statement = %d, want the one insert made before it", n)
	}
}
