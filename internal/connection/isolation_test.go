package connection

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine"
)

// patience bounds a wait that only a broken build reaches.
const patience = 10 * time.Second

// probeDriver calls onClose while the session is being closed.
type probeDriver struct {
	mockDriver
	onClose func()
}

func (d *probeDriver) Close() error {
	if d.onClose != nil {
		d.onClose()
	}
	return d.mockDriver.Close()
}

func (d *probeDriver) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

func openerOf(d engine.Driver, teardown func()) func() (engine.Driver, func(), error) {
	return func() (engine.Driver, func(), error) { return d, teardown, nil }
}

func waitFor(t *testing.T, what string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(patience):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// eventually polls a condition that another goroutine is about to make true.
func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(100 * time.Microsecond)
	}
}

// inBackground runs fn and returns a channel that is closed when it is done.
func inBackground(fn func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	return done
}

// probeManager reports whether the manager still serves other users. It must be
// called from inside the work that has to run without the manager lock.
func probeManager(t *testing.T, m *Manager, during string) {
	t.Helper()
	select {
	case <-inBackground(func() { m.Get("unknown") }):
	case <-time.After(patience):
		t.Errorf("Manager.mu is held during %s", during)
	}
}

var probeMetadata = SessionMetadata{OrgID: "org", WorkspaceID: "ws", Driver: "mock"}

// sessionEndings is every way the manager ends the session that
// openProbeSession opened.
var sessionEndings = map[string]func(m *Manager, sess *Session){
	"Remove":       func(m *Manager, s *Session) { m.Remove(s.ID) },
	"RemoveWithin": func(m *Manager, s *Session) { _ = m.RemoveWithin(context.Background(), s.ID) },
	"RemoveInBackground": func(m *Manager, s *Session) {
		m.RemoveInBackground(s.ID)
		// The other removals wait for a session that is already closing.
		_, _ = m.RemoveForConnection(context.Background(), s.ConnectionID)
	},
	"RemoveForConnection": func(m *Manager, s *Session) { _, _ = m.RemoveForConnection(context.Background(), s.ConnectionID) },
	"RemoveForAccount":    func(m *Manager, s *Session) { _, _ = m.RemoveForAccount(context.Background(), s.AccountID) },
	"RemoveForWorkspaceAccount": func(m *Manager, s *Session) {
		_, _ = m.RemoveForWorkspaceAccount(context.Background(), s.WorkspaceID, s.AccountID)
	},
	"RemoveForOrgAccount": func(m *Manager, s *Session) { _, _ = m.RemoveForOrgAccount(context.Background(), s.OrgID, s.AccountID) },
	"RemoveAgents":        func(m *Manager, s *Session) { _, _ = m.RemoveAgents(context.Background(), s.OrgID, false) },
	"RemoveNativeAgents":  func(m *Manager, s *Session) { _, _ = m.RemoveNativeAgents(context.Background(), s.OrgID) },
	"RemoveForGrant": func(m *Manager, s *Session) {
		_, _ = m.RemoveForGrant(context.Background(), "grant")
	},
	"reapIdle": func(m *Manager, s *Session) { s.lastUsed.Store(0); m.reapIdle() },
	"Close":    func(m *Manager, _ *Session) { m.Close() },
}

func TestEveryRemoveMethodIsCheckedForTheManagerLock(t *testing.T) {
	manager := reflect.TypeOf(&Manager{})
	for i := range manager.NumMethod() {
		name := manager.Method(i).Name
		if _, ok := sessionEndings[name]; strings.HasPrefix(name, "Remove") && !ok {
			t.Errorf("add %s to sessionEndings, so that the tests check what it does while it holds Manager.mu", name)
		}
	}
}

func TestManagerLockIsFreeWhileASessionOpens(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	_, _, err := m.GetOrCreate("alice", "conn", func() (engine.Driver, func(), error) {
		probeManager(t, m, "open")
		return &mockDriver{}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestManagerLockIsFreeWhileASessionCloses(t *testing.T) {
	for name, end := range sessionEndings {
		t.Run(name, func(t *testing.T) {
			m := New(time.Hour)
			defer m.Close()
			m.SetOnConnectionEmpty(func(string) { probeManager(t, m, "the connection empty hook") })
			driver := &probeDriver{onClose: func() { probeManager(t, m, "the driver's Close") }}
			sess := probeSession(t, m, name, driver, func() { probeManager(t, m, "the tunnel teardown") })
			end(m, sess)
			if !driver.isClosed() {
				t.Fatal("the session was not closed")
			}
		})
	}
}

// A statement that the driver cannot interrupt holds the session lock until it
// ends.
func TestManagerLockIsFreeWhileARemovalWaitsForTheSessionLock(t *testing.T) {
	for name, end := range sessionEndings {
		t.Run(name, func(t *testing.T) {
			m := New(time.Hour)
			defer m.Close()
			sess := probeSession(t, m, name, &mockDriver{}, nil)
			sess.mu.Lock()
			ended := inBackground(func() { end(m, sess) })
			unlinked := inBackground(func() {
				eventually(t, "the session is unlinked", func() bool {
					// Get would mark the session as used and keep reapIdle from ending it.
					m.mu.RLock()
					defer m.mu.RUnlock()
					return len(m.byID) == 0
				})
			})
			select {
			case <-unlinked:
			case <-time.After(patience):
				t.Error("Manager.mu is held while waiting for the session lock")
			}
			select {
			case <-ended:
				t.Error("the removal reported the session as ended while its statement was running")
			default:
			}
			sess.mu.Unlock()
			waitFor(t, "the removal", ended)
		})
	}
}

// gatedOpen is an open that ignores its context and ends when it is released.
type gatedOpen struct {
	driver   *probeDriver
	started  chan struct{}
	release  chan struct{}
	canceled chan struct{} // closed when the context of the open is done
	tornDown chan struct{}
	calls    atomic.Int32
	err      error
}

func newGatedOpen() *gatedOpen {
	return &gatedOpen{
		driver:   &probeDriver{},
		started:  make(chan struct{}),
		release:  make(chan struct{}),
		canceled: make(chan struct{}),
		tornDown: make(chan struct{}),
	}
}

func (g *gatedOpen) open(ctx context.Context) (Target, error) {
	g.calls.Add(1)
	context.AfterFunc(ctx, func() { close(g.canceled) })
	close(g.started)
	<-g.release
	if g.err != nil {
		return Target{}, g.err
	}
	return Target{Driver: g.driver, Teardown: func() { close(g.tornDown) }}, nil
}

type openResult struct {
	sess    *Session
	created bool
	err     error
}

var probeOwner = Owner{AccountID: "alice", ConnectionID: "conn", OrgID: "org", WorkspaceID: "ws"}

var agentOwner = Owner{AccountID: "alice", ConnectionID: "conn", OrgID: "org", WorkspaceID: "ws", GrantID: "grant", AgentLimits: AgentSessionLimits{2, 4, 20}}

func probeSession(t *testing.T, m *Manager, name string, driver engine.Driver, teardown func()) *Session {
	t.Helper()
	owner := probeOwner
	if name == "RemoveForGrant" || name == "RemoveAgents" || name == "RemoveNativeAgents" {
		owner = agentOwner
		owner.AgentNative = name == "RemoveNativeAgents"
	}
	r := resultOf(t, openInBackground(t.Context(), m, owner, func(context.Context) (Target, error) { return Target{Driver: driver, Teardown: teardown}, nil }))
	if r.err != nil {
		t.Fatal(r.err)
	}
	return r.sess
}

func openInBackground(ctx context.Context, m *Manager, owner Owner, open func(context.Context) (Target, error)) <-chan openResult {
	result := make(chan openResult, 1)
	go func() {
		opening := m.Begin(owner)
		sess, created, err := opening.Session(ctx, "mock", open)
		opening.End()
		result <- openResult{sess, created, err}
	}()
	return result
}

func resultOf(t *testing.T, result <-chan openResult) openResult {
	t.Helper()
	select {
	case r := <-result:
		return r
	case <-time.After(patience):
		t.Fatal("timed out waiting for an open to return")
		return openResult{}
	}
}

func waitForWaiters(t *testing.T, m *Manager, owner Owner, n int) {
	t.Helper()
	eventually(t, "the callers wait for the same attempt", func() bool {
		m.mu.RLock()
		defer m.mu.RUnlock()
		a := m.attemptByKey[owner.key()]
		return a != nil && a.waiters == n
	})
}

func mustSession(t *testing.T, m *Manager, account, conn string, driver engine.Driver) *Session {
	t.Helper()
	meta := probeMetadata
	sess, created, err := m.GetOrCreateWithMetadata(account, conn, meta, openerOf(driver, nil))
	if err != nil || !created {
		t.Fatalf("open for %s on %s: created=%v err=%v", account, conn, created, err)
	}
	return sess
}

func TestSimultaneousConnectsOfOneAccountShareOneSession(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	gate := newGatedOpen()
	first := openInBackground(context.Background(), m, probeOwner, gate.open)
	second := openInBackground(context.Background(), m, probeOwner, gate.open)
	waitForWaiters(t, m, probeOwner, 2)

	// Another account on the same connection does not wait.
	mustSession(t, m, "bob", "conn", &mockDriver{})

	close(gate.release)
	a, b := resultOf(t, first), resultOf(t, second)
	if a.err != nil || b.err != nil || a.sess != b.sess {
		t.Fatalf("results = %+v and %+v, want one session", a, b)
	}
	if a.created == b.created {
		t.Fatalf("created = %v and %v, want exactly one", a.created, b.created)
	}
	if n := gate.calls.Load(); n != 1 {
		t.Fatalf("open ran %d times, want 1", n)
	}
}

func TestSharedOpenSurvivesTheCallerThatStartedIt(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	gate := newGatedOpen()
	ctx, cancel := context.WithCancel(context.Background())
	first := openInBackground(ctx, m, probeOwner, gate.open)
	waitFor(t, "the open", gate.started)
	second := openInBackground(context.Background(), m, probeOwner, gate.open)
	waitForWaiters(t, m, probeOwner, 2)

	cancel()
	if r := resultOf(t, first); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("first caller got %+v, want its own cancellation", r)
	}
	select {
	case <-gate.canceled:
		t.Fatal("the open was canceled while a caller still waited for it")
	default:
	}
	close(gate.release)
	if r := resultOf(t, second); r.err != nil || !r.created {
		t.Fatalf("second caller got %+v, want the new session", r)
	}
}

func TestOpenEndsWithItsLastCaller(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	gate := newGatedOpen()
	ctx, cancel := context.WithCancel(context.Background())
	abandoned := openInBackground(ctx, m, probeOwner, gate.open)
	waitFor(t, "the open", gate.started)
	cancel()
	if r := resultOf(t, abandoned); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("caller got %+v, want its cancellation", r)
	}
	waitFor(t, "the cancellation of the open", gate.canceled)

	// The driver ignores the cancellation. A new connect must not join it.
	next := mustSession(t, m, "alice", "conn", &mockDriver{})
	close(gate.release)
	waitFor(t, "the teardown of the abandoned connect", gate.tornDown)
	if !gate.driver.isClosed() {
		t.Fatal("the abandoned connect was not closed")
	}
	if got, ok := m.Get(next.ID); !ok || got != next {
		t.Fatal("the abandoned connect displaced the new session")
	}
}

func TestFailedOpenReachesEveryCallerAndIsNotRemembered(t *testing.T) {
	refused := errors.New("connection refused")
	for name, tc := range map[string]struct {
		open func(context.Context) (Target, error)
		want string
	}{
		"error": {func(context.Context) (Target, error) { return Target{}, refused }, refused.Error()},
		"panic": {func(context.Context) (Target, error) { panic("driver bug") }, "driver bug"},
		"exit":  {func(context.Context) (Target, error) { runtime.Goexit(); return Target{}, nil }, errOpenAborted.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			m := New(time.Hour)
			defer m.Close()
			release := make(chan struct{})
			open := func(ctx context.Context) (Target, error) {
				<-release
				return tc.open(ctx)
			}
			first := openInBackground(context.Background(), m, probeOwner, open)
			second := openInBackground(context.Background(), m, probeOwner, open)
			waitForWaiters(t, m, probeOwner, 2)
			close(release)
			for _, result := range []<-chan openResult{first, second} {
				if r := resultOf(t, result); r.err == nil || !strings.Contains(r.err.Error(), tc.want) {
					t.Fatalf("result = %+v, want an error with %q", r, tc.want)
				}
			}
			if n := m.CountForConnection("conn"); n != 0 {
				t.Fatalf("CountForConnection = %d after a failed open", n)
			}
			mustSession(t, m, "alice", "conn", &mockDriver{})
		})
	}
}

// openingEndings is every way to withdraw a session from the caller that is
// opening it.
var openingEndings = map[string]struct {
	end  func(m *Manager) error
	want error
}{
	"RemoveForConnection": {func(m *Manager) error {
		_, err := m.RemoveForConnection(context.Background(), probeOwner.ConnectionID)
		return err
	}, ErrOpeningRevoked},
	"RemoveForAccount": {func(m *Manager) error {
		_, err := m.RemoveForAccount(context.Background(), probeOwner.AccountID)
		return err
	}, ErrOpeningRevoked},
	"RemoveForWorkspaceAccount": {func(m *Manager) error {
		_, err := m.RemoveForWorkspaceAccount(context.Background(), probeOwner.WorkspaceID, probeOwner.AccountID)
		return err
	}, ErrOpeningRevoked},
	"RemoveForOrgAccount": {func(m *Manager) error {
		_, err := m.RemoveForOrgAccount(context.Background(), probeOwner.OrgID, probeOwner.AccountID)
		return err
	}, ErrOpeningRevoked},
	"RemoveForGrant": {func(m *Manager) error {
		_, err := m.RemoveForGrant(context.Background(), agentOwner.GrantID)
		return err
	}, ErrOpeningRevoked},
}

func TestRevocationEndsASessionThatIsBeingOpened(t *testing.T) {
	for name, tc := range openingEndings {
		for _, private := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s private=%v", name, private), func(t *testing.T) {
				m := New(time.Hour)
				defer m.Close()
				owner := probeOwner
				if name == "RemoveForGrant" {
					owner = agentOwner
				}
				owner.Private = private
				gate := newGatedOpen()
				result := openInBackground(context.Background(), m, owner, gate.open)
				waitFor(t, "the open", gate.started)

				// Both return although the driver does not react.
				var err error
				waitFor(t, "the revocation", inBackground(func() { err = tc.end(m) }))
				if err != nil {
					t.Fatal(err)
				}
				if r := resultOf(t, result); !errors.Is(r.err, tc.want) || r.sess != nil {
					t.Fatalf("caller got %+v, want %v", r, tc.want)
				}
				waitFor(t, "the cancellation of the open", gate.canceled)

				next := mustSession(t, m, "alice", "conn", &mockDriver{})
				close(gate.release)
				waitFor(t, "the teardown of the revoked connect", gate.tornDown)
				if refs := m.AllForAccount("alice"); !gate.driver.isClosed() || len(refs) != 1 || refs[0].SessionID != next.ID {
					t.Fatalf("sessions = %+v, want only the one opened after the revocation", refs)
				}
			})
		}
	}
}

func TestRevocationStopsAnOpeningThatHasNotConnectedYet(t *testing.T) {
	for name, tc := range openingEndings {
		t.Run(name, func(t *testing.T) {
			m := New(time.Hour)
			defer m.Close()
			opening := m.Begin(agentOwner)
			defer opening.End()
			before := m.Removals()
			if err := tc.end(m); err != nil {
				t.Fatal(err)
			}
			if m.Removals() == before {
				t.Error("Removals did not change")
			}
			_, _, err := opening.Session(context.Background(), "mock", func(context.Context) (Target, error) {
				t.Error("connected with settings from before the revocation")
				return Target{Driver: &mockDriver{}}, nil
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRevocationLeavesOtherOpeningsAlone(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	gate := newGatedOpen()
	result := openInBackground(context.Background(), m, probeOwner, gate.open)
	waitFor(t, "the open", gate.started)
	for _, end := range []func() (int, error){
		func() (int, error) { return m.RemoveForConnection(context.Background(), "other") },
		func() (int, error) { return m.RemoveForAccount(context.Background(), "bob") },
		func() (int, error) { return m.RemoveForWorkspaceAccount(context.Background(), "other", "alice") },
		func() (int, error) { return m.RemoveForOrgAccount(context.Background(), "other", "alice") },
		func() (int, error) { return m.RemoveForGrant(context.Background(), "other") },
	} {
		if n, err := end(); n != 0 || err != nil {
			t.Fatalf("removal = %d, %v", n, err)
		}
	}
	close(gate.release)
	if r := resultOf(t, result); r.err != nil {
		t.Fatal(r.err)
	}
}

func TestCloseDuringAnOpen(t *testing.T) {
	m := New(time.Hour)
	gate := newGatedOpen()
	result := openInBackground(context.Background(), m, probeOwner, gate.open)
	waitFor(t, "the open", gate.started)
	closed := inBackground(m.Close)
	if r := resultOf(t, result); !errors.Is(r.err, ErrManagerClosed) {
		t.Fatalf("caller got %+v, want ErrManagerClosed", r)
	}
	select {
	case <-closed:
		t.Fatal("Close returned while a connect was running")
	default:
	}
	close(gate.release)
	waitFor(t, "Close", closed)
	if !gate.driver.isClosed() {
		t.Fatal("the connect was not closed")
	}
	if _, _, err := m.GetOrCreate("alice", "conn", openerOf(&mockDriver{}, nil)); !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("open after Close = %v, want ErrManagerClosed", err)
	}
}

func TestCountForConnectionIncludesSessionsBeingOpened(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	count := func(want int, when string) {
		t.Helper()
		if n := m.CountForConnection("conn"); n != want {
			t.Fatalf("CountForConnection = %d %s, want %d", n, when, want)
		}
	}
	private := probeOwner
	private.Private = true
	hidden := m.Begin(private)
	count(1, "while a private session is being opened")
	hidden.End()
	count(0, "after the private opening ended")
	opening := m.Begin(probeOwner)
	count(1, "while a session is being opened")
	if _, _, err := opening.Session(context.Background(), "mock", func(context.Context) (Target, error) {
		return Target{Driver: &mockDriver{}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	count(1, "for an open session whose caller has not returned yet")
	opening.End()
	count(1, "for an open session")
}

// slowSession opens a session whose driver does not finish closing until the
// returned function is called.
func slowSession(t *testing.T, m *Manager, account, conn string) (sess *Session, release func()) {
	t.Helper()
	gate := make(chan struct{})
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	return mustSession(t, m, account, conn, &probeDriver{onClose: func() { <-gate }}), release
}

func TestSlowCloseDoesNotDelayTheOthers(t *testing.T) {
	for name, end := range map[string]func(m *Manager){
		"RemoveForConnection": func(m *Manager) { _, _ = m.RemoveForConnection(context.Background(), "conn") },
		"reapIdle":            func(m *Manager) { m.reapIdle() },
		"Close":               func(m *Manager) { m.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			m := New(time.Hour)
			slow, release := slowSession(t, m, "slow", "conn")
			slow.lastUsed.Store(0)
			closed := make(chan struct{}, 5)
			for i := range cap(closed) {
				fast := &probeDriver{onClose: func() { closed <- struct{}{} }}
				mustSession(t, m, fmt.Sprint("fast", i), "conn", fast).lastUsed.Store(0)
			}
			ended := inBackground(func() { end(m) })
			for range cap(closed) {
				waitFor(t, "a fast session to close", closed)
			}
			select {
			case <-ended:
				t.Fatal("reported the end before the slow session had ended")
			default:
			}
			release()
			waitFor(t, "the end of the removal", ended)
			m.Close()
		})
	}
}

func TestRemovalWaitsForSessionsThatAreAlreadyClosing(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	sess, release := slowSession(t, m, "alice", "conn")
	disconnected := inBackground(func() { m.Remove(sess.ID) })
	eventually(t, "the session is unlinked", func() bool { return len(m.AllForAccount("alice")) == 0 })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, err := m.RemoveForAccount(ctx, "alice"); n != 0 || !errors.Is(err, ErrStillClosing) || !errors.Is(err, context.Canceled) {
		t.Fatalf("RemoveForAccount = %d, %v, want ErrStillClosing while the session has not ended", n, err)
	}
	release()
	if n, err := m.RemoveForAccount(context.Background(), "alice"); n != 0 || err != nil {
		t.Fatalf("RemoveForAccount = %d, %v after the session ended", n, err)
	}
	waitFor(t, "the disconnect", disconnected)
}

func TestReconnectWhileTheOldSessionCloses(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	var emptied atomic.Int32
	m.SetOnConnectionEmpty(func(string) { emptied.Add(1) })
	old, release := slowSession(t, m, "alice", "conn")
	removed := inBackground(func() { m.Remove(old.ID) })
	eventually(t, "the session is unlinked", func() bool { return len(m.AllForAccount("alice")) == 0 })
	if _, ok := m.Get(old.ID); ok {
		t.Fatal("a closing session can still be found")
	}
	if n := m.CountForConnection("conn"); n != 0 {
		t.Fatalf("CountForConnection = %d for a closing session", n)
	}

	next := mustSession(t, m, "alice", "conn", &mockDriver{})
	release()
	waitFor(t, "the removal", removed)
	if _, ok := m.Get(next.ID); !ok || emptied.Load() != 0 {
		t.Fatalf("new session found = %v, hook calls = %d; want the new session kept and in use", ok, emptied.Load())
	}
	m.Remove(next.ID)
	if emptied.Load() != 1 {
		t.Fatalf("hook ran %d times, want once after the last session", emptied.Load())
	}
}

// closeSlowly opens a session for owner and starts to close it. The session does
// not finish closing until the returned function is called, which waits for it.
func closeSlowly(t *testing.T, m *Manager, owner Owner) (release func()) {
	t.Helper()
	gate := make(chan struct{})
	open := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(open)
	r := resultOf(t, openInBackground(context.Background(), m, owner, func(context.Context) (Target, error) {
		return Target{Driver: &probeDriver{onClose: func() { <-gate }}}, nil
	}))
	if r.err != nil {
		t.Fatal(r.err)
	}
	c := m.startRemoval(r.sess.ID)
	return func() {
		open()
		waitFor(t, "the slow session to end", c.done)
	}
}

func TestOpenIsRefusedWhileTooManySessionsOfTheAccountClose(t *testing.T) {
	editor := Owner{AccountID: "alice", ConnectionID: "conn", OrgID: "org", WorkspaceID: "ws"}
	export := editor
	export.Private = true
	agent := func(grant string) Owner {
		o := export
		o.GrantID = grant
		o.AgentLimits = agentOwner.AgentLimits
		return o
	}

	for name, closing := range map[string][MaxClosingSessions]Owner{
		"editor": {editor, editor, editor},
		"export": {export, export, export},
		"agent":  {agent("g1"), agent("g2"), agent("g3")},
		"mixed":  {editor, export, agent("g1")},
	} {
		for kind, owner := range map[string]Owner{"editor": editor, "export": export, "agent": agent("g4")} {
			t.Run(name+" closing/"+kind+" open", func(t *testing.T) {
				otherAccount, otherConnection := owner, owner
				otherAccount.AccountID, otherConnection.ConnectionID = "bob", "other"
				m := New(time.Hour)
				t.Cleanup(m.Close)
				var connects atomic.Int32
				open := func(owner Owner) error {
					return resultOf(t, openInBackground(context.Background(), m, owner, func(context.Context) (Target, error) {
						connects.Add(1)
						return Target{Driver: &mockDriver{}}, nil
					})).err
				}
				var releaseOne func()
				for _, o := range closing {
					releaseOne = closeSlowly(t, m, o)
				}

				if kind != name || kind == "agent" {
					if err := open(owner); err != nil || connects.Load() != 1 {
						t.Fatalf("open = %v after %d connects, want a session", err, connects.Load())
					}
					return
				}
				if err := open(owner); !errors.Is(err, ErrTooManyClosing) || connects.Load() != 0 {
					t.Fatalf("open = %v after %d connects, want ErrTooManyClosing and no connect", err, connects.Load())
				}
				for _, other := range []Owner{otherAccount, otherConnection} {
					if err := open(other); err != nil {
						t.Fatalf("open for %s on %s = %v", other.AccountID, other.ConnectionID, err)
					}
				}
				releaseOne()
				if err := open(owner); err != nil {
					t.Fatalf("open after a session ended = %v", err)
				}
			})
		}
	}
}

func TestClosingPrivateSessionsDoNotBlockReuse(t *testing.T) {
	m := New(time.Hour)
	t.Cleanup(m.Close)
	private := probeOwner
	private.Private = true
	gated := newGatedOpen()
	release := sync.OnceFunc(func() { close(gated.release) })
	t.Cleanup(release)
	first := openInBackground(context.Background(), m, probeOwner, gated.open)
	waitFor(t, "the connect", gated.started)
	for range MaxClosingSessions {
		closeSlowly(t, m, private)
	}

	second := openInBackground(context.Background(), m, probeOwner, gated.open)
	waitForWaiters(t, m, probeOwner, 2)
	release()
	opened, joined := resultOf(t, first), resultOf(t, second)
	reused := resultOf(t, openInBackground(context.Background(), m, probeOwner, gated.open))
	for _, r := range []openResult{opened, joined, reused} {
		if r.err != nil || r.sess != opened.sess {
			t.Fatalf("open = %p, %v, want the shared session %p", r.sess, r.err, opened.sess)
		}
	}
	if n := gated.calls.Load(); n != 1 {
		t.Fatalf("connected %d times, want once", n)
	}
}

// closeLate abandons an open for owner whose driver connects anyway. It returns
// while the late session is being closed. The session does not finish closing
// until release is called, which waits for every connect of m to end.
func closeLate(t *testing.T, m *Manager, owner Owner) (driver *probeDriver, release func()) {
	t.Helper()
	gate := newGatedOpen()
	connected := sync.OnceFunc(func() { close(gate.release) })
	closing, finish := make(chan struct{}), make(chan struct{})
	finished := sync.OnceFunc(func() { close(finish) })
	t.Cleanup(func() { connected(); finished() })
	var closes atomic.Int32
	gate.driver.onClose = func() {
		probeManager(t, m, "the Close of a late session")
		if closes.Add(1) > 1 {
			t.Error("the late session was closed twice")
			return
		}
		close(closing)
		<-finish
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	abandoned := openInBackground(ctx, m, owner, gate.open)
	waitFor(t, "the connect", gate.started)
	cancel()
	if r := resultOf(t, abandoned); !errors.Is(r.err, context.Canceled) || r.sess != nil {
		t.Fatalf("caller got %+v, want its cancellation", r)
	}
	connected()
	waitFor(t, "the late session to start closing", closing)
	return gate.driver, func() {
		t.Helper()
		finished()
		waitFor(t, "the late session to end", inBackground(m.opens.Wait))
	}
}

func TestOpenIsRefusedWhileALateSessionCloses(t *testing.T) {
	editor := Owner{AccountID: "alice", ConnectionID: "conn", OrgID: "org", WorkspaceID: "ws"}
	export := editor
	export.Private = true
	agent := export
	agent.GrantID = "grant"
	agent.AgentLimits = AgentSessionLimits{4, 4, 20}
	kinds := map[string]Owner{"editor": editor, "export": export, "agent": agent}

	for lateKind, late := range kinds {
		for kind, owner := range kinds {
			t.Run(lateKind+" late/"+kind+" open", func(t *testing.T) {
				otherAccount, otherConnection := owner, owner
				otherAccount.AccountID, otherConnection.ConnectionID = "bob", "other"
				m := New(time.Hour)
				t.Cleanup(m.Close)
				var connects atomic.Int32
				open := func(owner Owner) error {
					return resultOf(t, openInBackground(context.Background(), m, owner, func(context.Context) (Target, error) {
						connects.Add(1)
						return Target{Driver: &mockDriver{}}, nil
					})).err
				}
				driver, release := closeLate(t, m, late)
				for range MaxClosingSessions - 1 {
					closeSlowly(t, m, owner)
				}

				m.mu.RLock()
				linked := len(m.byID) + len(m.byKey)
				m.mu.RUnlock()
				if n := m.CountForConnection("conn"); linked != 0 || n != 0 {
					t.Fatalf("linked = %d, CountForConnection = %d; want the late session hidden", linked, n)
				}
				if kind != lateKind || kind == "agent" {
					if err := open(owner); err != nil || connects.Load() != 1 {
						t.Fatalf("open = %v after %d connects, want a session", err, connects.Load())
					}
					return
				}
				if err := open(owner); !errors.Is(err, ErrTooManyClosing) || connects.Load() != 0 {
					t.Fatalf("open = %v after %d connects, want ErrTooManyClosing and no connect", err, connects.Load())
				}
				for _, other := range []Owner{otherAccount, otherConnection} {
					if err := open(other); err != nil {
						t.Fatalf("open for %s on %s = %v", other.AccountID, other.ConnectionID, err)
					}
				}
				release()
				if !driver.isClosed() {
					t.Fatal("the late session was not closed")
				}
				if err := open(owner); err != nil {
					t.Fatalf("open after the late session ended = %v", err)
				}
			})
		}
	}
}

func TestLateSessionLeavesANewerConnectAlone(t *testing.T) {
	m := New(time.Hour)
	t.Cleanup(m.Close)
	for range MaxClosingSessions - 1 {
		closeSlowly(t, m, probeOwner)
	}
	old, newer := newGatedOpen(), newGatedOpen()
	connectOld := sync.OnceFunc(func() { close(old.release) })
	connectNewer := sync.OnceFunc(func() { close(newer.release) })
	t.Cleanup(func() { connectOld(); connectNewer() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	abandoned := openInBackground(ctx, m, probeOwner, old.open)
	waitFor(t, "the old connect", old.started)
	cancel()
	resultOf(t, abandoned)
	first := openInBackground(context.Background(), m, probeOwner, newer.open)
	waitFor(t, "the newer connect", newer.started)
	closing, finish := make(chan struct{}), make(chan struct{})
	finishOld := sync.OnceFunc(func() { close(finish) })
	t.Cleanup(finishOld)
	old.driver.onClose = func() { close(closing); <-finish }
	connectOld()
	waitFor(t, "the late session to start closing", closing)

	second := openInBackground(context.Background(), m, probeOwner, newer.open)
	waitForWaiters(t, m, probeOwner, 2)
	connectNewer()
	opened, joined := resultOf(t, first), resultOf(t, second)
	reusedAtLimit := resultOf(t, openInBackground(context.Background(), m, probeOwner, newer.open))
	finishOld()
	waitFor(t, "the late session to end", inBackground(m.opens.Wait))
	reused := resultOf(t, openInBackground(context.Background(), m, probeOwner, newer.open))
	for _, r := range []openResult{opened, joined, reusedAtLimit, reused} {
		if r.err != nil || r.sess == nil || r.sess != opened.sess || r.sess.Conn != newer.driver {
			t.Fatalf("open = %+v, want the session of the newer connect", r)
		}
	}
}

// Nobody ever had the late session, so neither the removals nor the hook speak
// of it.
func TestLateSessionDoesNotAffectRemovalsOrTheEmptyHook(t *testing.T) {
	m := New(time.Hour)
	t.Cleanup(m.Close)
	var emptied atomic.Int32
	m.SetOnConnectionEmpty(func(string) { emptied.Add(1) })
	_, release := closeLate(t, m, agentOwner)
	for name, tc := range openingEndings {
		var err error
		waitFor(t, name, inBackground(func() { err = tc.end(m) }))
		if err != nil {
			t.Fatalf("%s = %v", name, err)
		}
	}
	sess := mustSession(t, m, "bob", "conn", &mockDriver{})
	m.Remove(sess.ID)
	if n := emptied.Load(); n != 1 {
		t.Fatalf("hook ran %d times after the last session, want once", n)
	}
	release()
	if n := emptied.Load(); n != 1 {
		t.Fatalf("hook ran %d times after the late session ended, want once", n)
	}
}

func TestCloseWaitsForALateSession(t *testing.T) {
	m := New(time.Hour)
	t.Cleanup(m.Close)
	driver, release := closeLate(t, m, probeOwner)
	closed := inBackground(m.Close)
	waitFor(t, "the shutdown to start", m.stopped)
	select {
	case <-closed:
		t.Fatal("Close returned while a late session was closing")
	default:
	}
	release()
	waitFor(t, "Close", closed)
	if !driver.isClosed() || len(m.closing) != 0 {
		t.Fatalf("closed = %v, still tracked = %d; want the late session gone", driver.isClosed(), len(m.closing))
	}
}

func TestReaperKeepsASessionThatIsRunningAStatement(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	sess := mustSession(t, m, "alice", "conn", &mockDriver{})
	err := sess.Stream(context.Background(), "long statement", func(context.Context, engine.Driver) error {
		sess.lastUsed.Store(0)
		m.reapIdle()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The idle timeout starts again when the statement ends.
	m.reapIdle()
	if _, ok := m.Get(sess.ID); !ok {
		t.Fatal("the session was reaped although it was in use")
	}
}

func TestWorkThatWaitedForAClosedSessionDoesNotRun(t *testing.T) {
	ctx := context.Background()
	for name, run := range map[string]func(s *Session) error{
		"statement": func(s *Session) error { _, err := s.Execute(ctx, "DELETE FROM t"); return err },
		"pinned":    func(s *Session) error { return s.RunPinned(ctx, func(engine.Driver) error { return nil }) },
		"commit":    func(s *Session) error { return s.CommitTransaction(ctx) },
		"rollback":  func(s *Session) error { return s.RollbackTransaction(ctx) },
	} {
		t.Run(name, func(t *testing.T) {
			m := New(time.Hour)
			defer m.Close()
			driver := &mockDriver{}
			sess := mustSession(t, m, "alice", "conn", driver)
			sess.mu.Lock()
			removed := inBackground(func() { m.Remove(sess.ID) })
			eventually(t, "the session is ending", sess.ending.Load)
			var err error
			ran := inBackground(func() { err = run(sess) })
			sess.mu.Unlock()
			waitFor(t, "the waiting work", ran)
			waitFor(t, "the removal", removed)
			if !errors.Is(err, ErrSessionClosed) || driver.execs != 0 {
				t.Fatalf("err = %v, statements run = %d; want ErrSessionClosed and none", err, driver.execs)
			}
		})
	}
}

func TestPanicWhileClosingIsReportedAndContained(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	var reported atomic.Int32
	m.SetOnCloseFailure(func(_, connectionID string, err error) {
		if connectionID == "conn" && err != nil {
			reported.Add(1)
		}
	})
	tornDown := false
	driver := &probeDriver{onClose: func() { panic("driver bug") }}
	if _, _, err := m.GetOrCreate("alice", "conn", openerOf(driver, func() { tornDown = true })); err != nil {
		t.Fatal(err)
	}
	n, err := m.RemoveForAccount(context.Background(), "alice")
	if n != 1 || err == nil || !strings.Contains(err.Error(), "driver bug") {
		t.Fatalf("RemoveForAccount = %d, %v, want the panic reported", n, err)
	}
	if !tornDown || reported.Load() != 1 {
		t.Fatalf("tunnel closed = %v, reports = %d; want both", tornDown, reported.Load())
	}
}

// Each connect checks the access after Begin, like the services do. Whatever the
// interleaving, a session must not exist once the revocation has returned.
func TestNoSessionSurvivesARevocation(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	var allowed atomic.Bool
	stop := make(chan struct{})
	var connects sync.WaitGroup
	for range 4 {
		connects.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				opening := m.Begin(probeOwner)
				if allowed.Load() {
					_, _, _ = opening.Session(context.Background(), "mock", func(context.Context) (Target, error) {
						runtime.Gosched()
						return Target{Driver: &mockDriver{}}, nil
					})
				}
				opening.End()
			}
		})
	}
	for range 200 {
		allowed.Store(true)
		eventually(t, "a session is open", func() bool { return len(m.AllForAccount("alice")) == 1 })
		allowed.Store(false)
		if _, err := m.RemoveForAccount(context.Background(), "alice"); err != nil {
			t.Fatal(err)
		}
		for range 20 {
			if refs := m.AllForAccount("alice"); len(refs) != 0 {
				t.Fatalf("a session appeared after the revocation: %+v", refs)
			}
			runtime.Gosched()
		}
	}
	close(stop)
	connects.Wait()
}

func TestMixedOperationsLeaveNothingOpen(t *testing.T) {
	m := New(time.Hour)
	var opened, closed, tornDown atomic.Int64
	open := func(context.Context) (Target, error) {
		runtime.Gosched()
		if rand.IntN(10) == 0 {
			return Target{}, errors.New("refused")
		}
		opened.Add(1)
		return Target{
			Driver:   &probeDriver{onClose: func() { closed.Add(1) }},
			Teardown: func() { tornDown.Add(1) },
		}, nil
	}
	ctx := context.Background()
	operations := []func(owner Owner){
		func(o Owner) { _, _ = m.RemoveForConnection(ctx, o.ConnectionID) },
		func(o Owner) { _, _ = m.RemoveForAccount(ctx, o.AccountID) },
		func(o Owner) { _, _ = m.RemoveForWorkspaceAccount(ctx, o.WorkspaceID, o.AccountID) },
		func(o Owner) { _, _ = m.RemoveForOrgAccount(ctx, o.OrgID, o.AccountID) },
		func(Owner) { m.reapIdle() },
		func(o Owner) { m.CountForConnection(o.ConnectionID); m.AllForWorkspace(o.WorkspaceID) },
	}
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			for i := range 150 {
				owner := Owner{AccountID: fmt.Sprint("a", rand.IntN(3)), ConnectionID: fmt.Sprint("c", rand.IntN(3)), OrgID: "org", WorkspaceID: "ws", Private: rand.IntN(5) == 0}
				openCtx, cancel := context.WithCancel(ctx)
				if rand.IntN(4) == 0 {
					go cancel()
				}
				opening := m.Begin(owner)
				sess, _, err := opening.Session(openCtx, "mock", open)
				opening.End()
				if err == nil {
					_, _ = sess.Query(ctx, "SELECT 1")
					if owner.Private || rand.IntN(3) == 0 {
						m.Remove(sess.ID)
					}
				}
				cancel()
				operations[(i+rand.IntN(len(operations)))%len(operations)](owner)
			}
		})
	}
	workers.Wait()
	m.Close()
	if opened.Load() == 0 || closed.Load() != opened.Load() || tornDown.Load() != opened.Load() {
		t.Fatalf("opened %d, closed %d, torn down %d; want them equal", opened.Load(), closed.Load(), tornDown.Load())
	}
	if len(m.byID)+len(m.byKey)+len(m.openings)+len(m.attempts)+len(m.attemptByKey)+len(m.closing) != 0 {
		t.Fatalf("the manager still tracks work after Close: %+v", m)
	}
}

// gatedCursor does not finish closing until gate is closed.
type gatedCursor struct {
	mockQueryCursor
	gate   chan struct{}
	closed chan struct{}
}

func (c *gatedCursor) Close() error {
	<-c.gate
	close(c.closed)
	return nil
}

func TestSlowCursorDoesNotDelayTheReapingOfOthers(t *testing.T) {
	m := NewQueryCursorManager(time.Minute)
	defer m.Close()
	open := make(chan struct{})
	close(open)
	slow := &gatedCursor{gate: make(chan struct{}), closed: make(chan struct{})}
	m.Create(QueryCursorCreateParams{Cursor: &QueryCursorHandle{ID: "slow", Cursor: slow}})
	var fast []*gatedCursor
	for i := range 5 {
		c := &gatedCursor{gate: open, closed: make(chan struct{})}
		fast = append(fast, c)
		m.Create(QueryCursorCreateParams{Cursor: &QueryCursorHandle{ID: fmt.Sprint("fast", i), Cursor: c}})
	}
	reaped := inBackground(func() { m.ReapIdle(time.Now().Add(time.Hour)) })
	for _, c := range fast {
		waitFor(t, "a fast cursor to close", c.closed)
	}
	close(slow.gate)
	waitFor(t, "the reaping", reaped)
}
