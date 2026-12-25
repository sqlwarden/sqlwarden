package execution

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/connection"
)

// newHeldSession opens a session in manual commit mode with one change, whose
// driver ignores a cancel until release is called.
func newHeldSession(t *testing.T) (s txSession, release func()) {
	t.Helper()
	s = openTxSession(t, "tx-no-cancel", TxModeManual, "UPDATE a")
	hold := make(chan struct{})
	s.d.hold = hold
	released := false
	release = func() {
		if !released {
			released = true
			close(hold)
		}
	}
	// Before the shutdown of the runtime, which waits for the session.
	t.Cleanup(release)
	return s, release
}

func soon(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !condition(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func finished(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	case <-time.After(20 * time.Millisecond):
		return false
	}
}

func inBackground(fn func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	return done
}

func TestCancelDoesNotWaitForADriverThatIgnoresIt(t *testing.T) {
	ctx := context.Background()
	runs := map[string]func(t *testing.T, s txSession) func(context.Context) error{
		"query": func(_ *testing.T, s txSession) func(context.Context) error {
			return func(ctx context.Context) error {
				res, err := s.r.Query(ctx, baseScope, QueryRequest{SessionID: s.id, SQL: slowSQL})
				if res.Result != nil {
					t.Error("an abandoned query returned a result")
				}
				return err
			}
		},
		"execute": func(_ *testing.T, s txSession) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := s.r.Execute(ctx, baseScope, ExecuteRequest{SessionID: s.id, SQL: slowSQL})
				return err
			}
		},
		"fetch": func(t *testing.T, s txSession) func(context.Context) error {
			page, err := s.r.Query(ctx, baseScope, QueryRequest{SessionID: s.id, SQL: "SELECT pages", UseCursor: true, PageSize: 1})
			if err != nil {
				t.Fatal(err)
			}
			return func(ctx context.Context) error {
				_, err := s.r.Fetch(ctx, baseScope, FetchRequest{SessionID: s.id, CursorID: page.CursorID})
				return err
			}
		},
	}
	for name, prepare := range runs {
		for how, byRequest := range map[string]bool{"cancel": false, "end of the request": true} {
			t.Run(name+"/"+how, func(t *testing.T) {
				s, release := newHeldSession(t)
				err := s.interrupt(t, byRequest, prepare(t, s))
				if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrStopUnconfirmed) {
					t.Fatalf("err = %v, want an unconfirmed stop", err)
				}
				if errors.Is(err, ErrOutcomeUnknown) != (name == "execute") {
					t.Fatalf("err = %v, want an unknown outcome only for a write", err)
				}
				if got := interruptionOf(err); got != (interruption{true, true}) {
					t.Fatalf("interruption = %+v, want the session and the transaction ended", got)
				}
				if _, err := s.r.Status(ctx, baseScope, s.id); !errors.Is(err, ErrSessionNotFound) {
					t.Fatalf("Status() = %v, want the session gone", err)
				}
				if s.d.closed.Load() || s.d.active.Load() != 1 {
					t.Fatal("the driver must still be busy")
				}

				shutdown := inBackground(s.r.Shutdown)
				if finished(shutdown) {
					t.Fatal("Shutdown did not wait for the session")
				}
				release()
				<-shutdown
				if !s.d.closed.Load() || s.d.closedWhile.Load() != 0 {
					t.Fatalf("closed = %v while %d calls ran, want it closed after the last one", s.d.closed.Load(), s.d.closedWhile.Load())
				}
			})
		}
	}
}

func cancelHeldQuery(t *testing.T, s txSession) {
	t.Helper()
	err := s.interrupt(t, false, func(ctx context.Context) error {
		_, err := s.r.Query(ctx, baseScope, QueryRequest{SessionID: s.id, SQL: slowSQL})
		return err
	})
	if !errors.Is(err, ErrStopUnconfirmed) {
		t.Fatalf("err = %v, want an unconfirmed stop", err)
	}
}

func TestRevocationWaitsForASessionThatClosesInTheBackground(t *testing.T) {
	s, release := newHeldSession(t)
	cancelHeldQuery(t, s)

	ctx, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if _, err := s.r.RevokeConnection(ctx, baseScope.ConnectionID); !errors.Is(err, ErrStillClosing) {
		t.Fatalf("RevokeConnection() = %v, want ErrStillClosing", err)
	}
	release()
	if _, err := s.r.RevokeConnection(context.Background(), baseScope.ConnectionID); err != nil {
		t.Fatal(err)
	}
	if !s.d.closed.Load() {
		t.Fatal("the revocation returned before the session had ended")
	}
}

func TestDisconnectWaitsButReleasesTheQuery(t *testing.T) {
	s, release := newHeldSession(t)
	queried := make(chan error, 1)
	go func() {
		_, err := s.r.Query(context.Background(), baseScope, QueryRequest{SessionID: s.id, SQL: slowSQL})
		queried <- err
	}()
	<-s.started
	closed := inBackground(func() { _ = s.r.Close(context.Background(), baseScope, s.id) })
	if err := <-queried; !errors.Is(err, ErrStopUnconfirmed) {
		t.Fatalf("Query() = %v, want an unconfirmed stop", err)
	}
	if finished(closed) {
		t.Fatal("Close did not wait for the session to end")
	}
	release()
	<-closed
}

// A statement that waits behind another has done nothing on the target.
func TestQueuedStatementReturnsWithoutHavingRun(t *testing.T) {
	setup := func(t *testing.T) (s txSession, release func(), first <-chan struct{}, queue func(context.Context) <-chan error) {
		s, release = newHeldSession(t)
		first = inBackground(func() {
			_, _ = s.r.Query(context.Background(), baseScope, QueryRequest{SessionID: s.id, SQL: slowSQL})
		})
		<-s.started
		return s, release, first, func(ctx context.Context) <-chan error {
			done := make(chan error, 1)
			go func() {
				_, err := s.r.Execute(ctx, baseScope, ExecuteRequest{SessionID: s.id, SQL: "UPDATE b"})
				done <- err
			}()
			return done
		}
	}
	t.Run("the session is cancelled", func(t *testing.T) {
		s, _, first, queue := setup(t)
		queued := queue(context.Background())
		time.Sleep(10 * time.Millisecond)
		if err := s.r.Cancel(context.Background(), baseScope, s.id); err != nil {
			t.Fatal(err)
		}
		if err := <-queued; !errors.Is(err, ErrSessionNotFound) {
			t.Fatalf("Execute() = %v, want the session gone", err)
		}
		<-first
	})
	t.Run("its request ends", func(t *testing.T) {
		s, release, first, queue := setup(t)
		ctx, cancelRequest := context.WithCancel(context.Background())
		queued := queue(ctx)
		time.Sleep(10 * time.Millisecond)
		cancelRequest()
		if err := <-queued; !errors.Is(err, ErrNotStarted) || interruptionOf(err) != (interruption{}) {
			t.Fatalf("Execute() = %v, want ErrNotStarted", err)
		}
		release()
		<-first
		if status, err := s.r.Status(context.Background(), baseScope, s.id); err != nil || !status.Open {
			t.Fatalf("Status() = %+v, %v, want the session kept", status, err)
		}
	})
}

func TestReconnectIsRefusedWhileTooManySessionsClose(t *testing.T) {
	ctx := context.Background()
	s, release := newHeldSession(t)
	held := []func(){release}
	for i := 1; ; i++ {
		cancelHeldQuery(t, s)
		info, err := s.r.Open(ctx, OpenRequest{Scope: baseScope})
		if i == connection.MaxClosingSessions {
			if !errors.Is(err, ErrTooManyClosing) {
				t.Fatalf("Open() after %d cancels = %+v, %v, want ErrTooManyClosing", i, info, err)
			}
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		sess, err := s.r.session(baseScope, info.ID)
		if err != nil {
			t.Fatal(err)
		}
		hold := make(chan struct{})
		s.id, s.d = info.ID, sess.Conn.(*txDriver)
		s.d.hold, s.started = hold, s.d.started
		held = append(held, func() { close(hold) })
	}
	granted := baseScope
	granted.GrantID = "g"
	for kind, req := range map[string]OpenRequest{"an export": {Scope: baseScope, Ephemeral: true}, "a grant": {Scope: granted, AgentLimits: AgentSessionLimits{PerGrant: 2, PerAccount: 4, PerConnection: 20}}} {
		if _, err := s.r.Open(ctx, req); err != nil {
			t.Errorf("Open() for %s = %v while editor sessions close", kind, err)
		}
	}
	if _, err := s.r.Open(ctx, OpenRequest{Scope: scopeOf("o1", "w1", "another account", "c1")}); err != nil {
		t.Fatalf("Open() for another account = %v", err)
	}
	for _, release := range held {
		release()
	}
	soon(t, "the account can connect again", func() bool {
		_, err := s.r.Open(ctx, OpenRequest{Scope: baseScope})
		return err == nil
	})
}

func TestPanicOfADriverReachesTheCaller(t *testing.T) {
	s := openTxSession(t, "tx-no-cancel", TxModeAuto)
	defer func() {
		if v := recover(); v == nil || !strings.Contains(v.(string), "driver bug") {
			t.Fatalf("recovered %v, want the panic of the driver", v)
		}
	}()
	_, _ = s.r.Query(context.Background(), baseScope, QueryRequest{SessionID: s.id, SQL: "SELECT panic"})
}

// An engine that can cancel a statement confirms the stop, so its caller waits.
func TestCancelWaitsForAnEngineWithTheCapability(t *testing.T) {
	s := openTxSession(t, "tx-keeping", TxModeManual, "UPDATE a")
	hold := make(chan struct{})
	s.d.hold = hold
	done := inBackground(func() {
		_, _ = s.r.Query(context.Background(), baseScope, QueryRequest{SessionID: s.id, SQL: slowSQL})
	})
	<-s.started
	if err := s.r.Cancel(context.Background(), baseScope, s.id); err != nil {
		t.Fatal(err)
	}
	if finished(done) {
		t.Fatal("the query returned before the driver confirmed the stop")
	}
	close(hold)
	<-done
}
