package connection

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/sqlwarden/internal/engine"
)

var (
	// ErrOpeningRevoked is returned to a caller whose session was ended by one of
	// the RemoveFor methods before the caller received it. The access or the
	// settings the caller started with may no longer hold.
	ErrOpeningRevoked = errors.New("connection: the database session was ended while it was being opened")

	// ErrManagerClosed is returned for a session requested after Manager.Close.
	ErrManagerClosed = errors.New("connection: the session manager is closed")

	errOpenAborted = errors.New("connection: opening a database session was aborted")
)

// Owner says for whom a session is opened and on which connection. A private
// session is never shared: it is not returned to or listed for anyone, and is
// reachable only by its ID. GrantID is empty for a session that the
// account opens for itself.
type Owner struct {
	AccountID    string
	ConnectionID string
	OrgID        string
	WorkspaceID  string
	GrantID      string
	Private      bool
	// ReadOnly requires a private session with target-enforced queries.
	ReadOnly    bool
	AgentLimits AgentSessionLimits
}

func (o Owner) key() string { return o.AccountID + ":" + o.ConnectionID }

func (s *Session) owner() Owner {
	return Owner{AccountID: s.AccountID, ConnectionID: s.ConnectionID, OrgID: s.OrgID, WorkspaceID: s.WorkspaceID, GrantID: s.GrantID, Private: s.private, ReadOnly: s.readOnly}
}

// Target is an open link to a target database. Teardown runs after the driver
// is closed. TunnelHealth is a probe as for Session.SetTunnelHealth. Both can be
// nil.
type Target struct {
	Driver       engine.Driver
	Teardown     func()
	TunnelHealth func() *bool
}

// Opening is one caller's request for a session, from before the caller reads
// the connection's settings until it has the session. A RemoveFor method that
// covers its owner stops it, so no session that rests on earlier access or
// settings appears after such a method has returned.
type Opening struct {
	m       *Manager
	owner   Owner
	stopped chan struct{}
	err     error // why the opening was stopped; guarded by m.mu
}

// Begin registers a request for a session. The caller must call End.
func (m *Manager) Begin(owner Owner) *Opening {
	owner.Private = owner.Private || owner.ReadOnly || owner.GrantID != ""
	o := &Opening{m: m, owner: owner}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		o.err = ErrManagerClosed
	}
	m.openings[o] = struct{}{}
	return o
}

// End releases the opening. It does not affect a session that was returned.
func (o *Opening) End() {
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	delete(o.m.openings, o)
}

// attempt is one connect to a target database. Several callers can wait for a
// shared attempt. It is settled once: by the connect, by a removal, or by its
// last waiter leaving. A connect that ends after that is closed and never
// becomes a session.
type attempt struct {
	owner  Owner
	driver string
	cancel context.CancelFunc
	// settled is closed once sess and err are final.
	settled chan struct{}
	sess    *Session
	err     error
	// waiters and received are guarded by Manager.mu. received is set when a
	// caller was told that it created the session.
	waiters  int
	received bool
}

// Session returns the owner's session, or opens one with open. created reports
// that a new session was opened, to exactly one of the callers that waited for
// it. The context passed to open is done when nobody waits for it any more, and
// not when ctx is done while others wait. driver is the name of the engine.
func (o *Opening) Session(ctx context.Context, driver string, open func(ctx context.Context) (Target, error)) (sess *Session, created bool, err error) {
	sess, a, err := o.join(ctx, driver, open)
	if err != nil || sess != nil {
		return sess, false, err
	}
	select {
	case <-a.settled:
	case <-ctx.Done():
	}
	return o.receive(ctx, a)
}

// join returns the owner's session if there is one, and else the attempt to
// wait for.
func (o *Opening) join(ctx context.Context, driver string, open func(ctx context.Context) (Target, error)) (*Session, *attempt, error) {
	m := o.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if o.err != nil {
		return nil, nil, o.err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if !o.owner.Private {
		if sess, ok := m.byKey[o.owner.key()]; ok {
			sess.touch()
			sess.backfill(o.owner, driver)
			return sess, nil, nil
		}
		if a, ok := m.attemptByKey[o.owner.key()]; ok {
			a.waiters++
			return nil, a, nil
		}
	}
	if o.owner.GrantID != "" {
		if err := o.admitAgent(ctx); err != nil {
			return nil, nil, err
		}
	} else if m.closingOf(o.owner) >= MaxClosingSessions {
		return nil, nil, ErrTooManyClosing
	}
	attemptCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	a := &attempt{owner: o.owner, driver: driver, cancel: cancel, settled: make(chan struct{}), waiters: 1}
	m.attempts[a] = struct{}{}
	if !o.owner.Private {
		m.attemptByKey[o.owner.key()] = a
	}
	m.opens.Add(1)
	go m.connect(attemptCtx, a, open)
	return nil, a, nil
}

// AgentSessionLimits bounds concurrent agent sessions on one connection.
// Every limit must be positive.
type AgentSessionLimits struct {
	PerGrant, PerAccount, PerConnection int
}

// ErrAgentSessionLimit means no slot was available for the agent action.
var ErrAgentSessionLimit = errors.New("connection: agent session limit reached")

type agentSessions struct {
	grants, accounts map[string]int
	total            int
	changed          chan struct{}
}

// admitAgent enters and returns with m.mu held. A release wakes all waiters
// on the connection; they compete with each other and new arrivals.
func (o *Opening) admitAgent(ctx context.Context) error {
	m, owner := o.m, o.owner
	limits := owner.AgentLimits
	if min(limits.PerGrant, limits.PerAccount, limits.PerConnection) <= 0 {
		return ErrAgentSessionLimit
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if o.err != nil {
			return o.err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return ErrAgentSessionLimit
		}
		s := m.agents[owner.ConnectionID]
		if s == nil {
			s = &agentSessions{grants: make(map[string]int), accounts: make(map[string]int)}
			m.agents[owner.ConnectionID] = s
		}
		if s.total < limits.PerConnection && s.grants[owner.GrantID] < limits.PerGrant && s.accounts[owner.AccountID] < limits.PerAccount {
			s.grants[owner.GrantID]++
			s.accounts[owner.AccountID]++
			s.total++
			return nil
		}
		if s.changed == nil {
			s.changed = make(chan struct{})
		}
		changed := s.changed
		if o.stopped == nil {
			o.stopped = make(chan struct{})
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-o.stopped:
		case <-changed:
		case <-time.After(left):
		}
		m.mu.Lock()
	}
}

// releaseAgent runs under m.mu after a failed connect or the actual close,
// never on settlement: an abandoned connect can still reach the target.
func (m *Manager) releaseAgent(owner Owner) {
	if owner.GrantID == "" {
		return
	}
	s := m.agents[owner.ConnectionID]
	s.total--
	s.grants[owner.GrantID]--
	s.accounts[owner.AccountID]--
	if s.grants[owner.GrantID] == 0 {
		delete(s.grants, owner.GrantID)
	}
	if s.accounts[owner.AccountID] == 0 {
		delete(s.accounts, owner.AccountID)
	}
	if s.total == 0 {
		delete(m.agents, owner.ConnectionID)
	}
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

// backfill sets identity fields that are still empty. They are never
// rewritten, so readers that hold the session without the manager lock never
// race a writer.
func (s *Session) backfill(owner Owner, driver string) {
	if s.Driver == "" && driver != "" {
		s.Driver = driver
	}
	if s.OrgID == "" && owner.OrgID != "" {
		s.OrgID = owner.OrgID
	}
	if s.WorkspaceID == "" && owner.WorkspaceID != "" {
		s.WorkspaceID = owner.WorkspaceID
	}
}

// receive ends the caller's wait for a. A caller that leaves an unsettled
// attempt gets the error of its context, and the last one also ends the attempt.
func (o *Opening) receive(ctx context.Context, a *attempt) (*Session, bool, error) {
	m := o.m
	m.mu.Lock()
	defer m.mu.Unlock()
	a.waiters--
	_, unsettled := m.attempts[a]
	if unsettled && a.waiters == 0 {
		m.settleLocked(a, nil, ctx.Err())
	}
	switch {
	case o.err != nil:
		return nil, false, o.err
	case unsettled:
		return nil, false, ctx.Err()
	case a.err != nil:
		return nil, false, a.err
	}
	created := !a.received
	a.received = true
	return a.sess, created, nil
}

// connect runs open and turns its result into a session, unless the attempt was
// settled in the meantime.
func (m *Manager) connect(ctx context.Context, a *attempt, open func(ctx context.Context) (Target, error)) {
	var sess *Session
	err := errOpenAborted
	defer m.opens.Done()
	defer func() {
		m.mu.Lock()
		if sess == nil {
			m.releaseAgent(a.owner)
		}
		var late *closing
		if !m.settleLocked(a, sess, err) && sess != nil {
			late = &closing{sess: sess, done: make(chan struct{}), late: true}
			m.closing[late] = struct{}{}
		}
		m.mu.Unlock()
		if late != nil {
			m.finishClosing(late)
		}
	}()
	var target Target
	target, err = openTarget(ctx, open)
	if err == nil {
		sess = newSession(a.owner, a.driver, target)
	}
}

// openTarget calls open and returns a panic as an error, because the callers
// wait on other goroutines, where nothing could recover it.
func openTarget(ctx context.Context, open func(ctx context.Context) (Target, error)) (target Target, err error) {
	defer func() {
		if v := recover(); v != nil {
			err = panicError("opening a database session", v)
		}
	}()
	return open(ctx)
}

func panicError(doing string, v any) error {
	return fmt.Errorf("connection: panic while %s: %v\n%s", doing, v, debug.Stack())
}

// settleLocked makes the outcome of an attempt final and links its session. It
// reports false when the attempt was settled before. Must be called with m.mu
// held.
func (m *Manager) settleLocked(a *attempt, sess *Session, err error) bool {
	if _, ok := m.attempts[a]; !ok {
		return false
	}
	delete(m.attempts, a)
	if m.attemptByKey[a.owner.key()] == a {
		delete(m.attemptByKey, a.owner.key())
	}
	if sess != nil {
		m.byID[sess.ID] = sess
		if !sess.private {
			m.byKey[a.owner.key()] = sess
		}
	}
	a.sess, a.err = sess, err
	close(a.settled)
	a.cancel()
	return true
}

// stopOpeningsLocked stops every opening and attempt whose owner matches. Their
// callers get err at once, also when the driver does not react. Must be called
// with m.mu held.
func (m *Manager) stopOpeningsLocked(match func(Owner) bool, err error) {
	for o := range m.openings {
		if o.err == nil && match(o.owner) {
			o.err = err
			if o.stopped != nil {
				close(o.stopped)
			}
		}
	}
	for a := range m.attempts {
		if match(a.owner) {
			m.settleLocked(a, nil, err)
		}
	}
}
