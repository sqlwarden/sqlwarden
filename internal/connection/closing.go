package connection

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/sqlwarden/internal/engine/transaction"
)

// maxParallelCloses bounds how many sessions or cursors one operation closes at
// a time. It is a bound for each operation and not for the process, so that slow
// closes of one operation never hold up another.
const maxParallelCloses = 32

// nativeStopGrace gives the driver time to send cancellation or close the
// database connection before forcing the entire private SSH transport closed.
const nativeStopGrace = time.Second

// MaxClosingSessions is the threshold that blocks a new session of the same kind
// for an account on a connection. Editor and export sessions have separate
// counts. Agent session limits include closing sessions. A driver that cannot interrupt
// a statement can keep using a connection to the target while its session closes.
const MaxClosingSessions = 3

// ErrTooManyClosing is returned for a session that would exceed
// MaxClosingSessions.
var ErrTooManyClosing = errors.New("connection: too many database sessions are still closing")

// ErrStillClosing is returned when the caller stopped waiting before every
// session had ended. The sessions can no longer be used, and they go on closing.
var ErrStillClosing = errors.New("connection: database sessions are still closing")

// ErrAgentUncertain means the target did not confirm transaction or lock cleanup.
var ErrAgentUncertain = errors.New("agent cleanup unconfirmed")

// ErrAgentRolledBack means savepoint recovery required a full rollback.
var ErrAgentRolledBack = errors.New("agent transaction rolled back")

// closing tracks a session that cannot be used while its target is released.
// Once done is closed, err is final.
type closing struct {
	sess *Session
	done chan struct{}
	err  error
	// late marks a session of an attempt that was settled before it connected.
	// Nobody ever had it, so it counts only towards session limits: removals
	// do not wait for it, and it does not keep its connection in use.
	late   bool
	reason string
}

// unlinkLocked removes sess from every index, so that nobody can find, list or
// reuse it. The caller must pass the result to closeAll. Must be called with m.mu
// held.
func (m *Manager) unlinkLocked(sess *Session) *closing {
	if !sess.private {
		delete(m.byKey, sess.owner().key())
	}
	delete(m.byID, sess.ID)
	c := &closing{sess: sess, done: make(chan struct{})}
	m.closing[c] = struct{}{}
	return c
}

// closeAll starts to close unlinked sessions and does not wait for them. It
// first interrupts all of them, so that no statement goes on while its session
// waits for its turn.
func (m *Manager) closeAll(unlinked []*closing) {
	for _, c := range unlinked {
		c.sess.interrupt()
	}
	go inParallel(unlinked, m.finishClosing)
}

func (m *Manager) finishClosing(c *closing) {
	defer close(c.done)
	c.err = c.sess.close()
	unknown := c.err != nil
	// The statement or agentEnded reports this one.
	if c.err == ErrAgentUncertain {
		c.err = nil
	}
	m.reportCloseFailure(c.sess, c.err)
	connectionID := c.sess.ConnectionID
	m.mu.Lock()
	delete(m.closing, c)
	m.releaseAgent(c.sess.owner())
	hook := m.onConnectionEmpty
	empty := !c.late && !m.connectionInUseLocked(connectionID)
	m.mu.Unlock()
	if c.sess.agentEnded != nil {
		c.sess.agentEnded(c.sess.autoRollback, unknown, c.reason)
	}
	if empty && hook != nil {
		hook(connectionID)
	}
}

func (m *Manager) connectionInUseLocked(connectionID string) bool {
	for _, sess := range m.byID {
		if sess.ConnectionID == connectionID {
			return true
		}
	}
	for c := range m.closing {
		if !c.late && c.sess.ConnectionID == connectionID {
			return true
		}
	}
	return false
}

func (m *Manager) reportCloseFailure(sess *Session, err error) {
	if err == nil {
		return
	}
	m.mu.RLock()
	hook := m.onCloseFailure
	m.mu.RUnlock()
	if hook != nil {
		hook(sess.ID, sess.ConnectionID, err)
	}
}

// inParallel calls fn for every item, at most maxParallelCloses at a time, and
// returns when all calls have returned.
func inParallel[T any](items []T, fn func(T)) {
	queue := make(chan T)
	var workers sync.WaitGroup
	for range min(len(items), maxParallelCloses) {
		workers.Go(func() {
			for item := range queue {
				fn(item)
			}
		})
	}
	for _, item := range items {
		queue <- item
	}
	close(queue)
	workers.Wait()
}

// Remove closes and removes a session by ID and returns when it has ended.
func (m *Manager) Remove(sessionID string) {
	if c := m.startRemoval(sessionID); c != nil {
		<-c.done
	}
}

// RemoveWithin unlinks and interrupts the session, then waits at most until ctx ends.
func (m *Manager) RemoveWithin(ctx context.Context, sessionID string) error {
	if c := m.startRemoval(sessionID); c != nil {
		return await(ctx, []*closing{c})
	}
	return nil
}

// RemoveInBackground removes a session by ID and returns once its statements are
// interrupted and nobody can find it. The session then closes in the background.
// The RemoveFor methods and Close still wait for it.
func (m *Manager) RemoveInBackground(sessionID string) {
	m.startRemoval(sessionID)
}

// startRemoval starts to close a session and returns nil if there is none.
func (m *Manager) startRemoval(sessionID string) *closing {
	m.mu.Lock()
	sess, ok := m.byID[sessionID]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	c := m.unlinkLocked(sess)
	m.mu.Unlock()
	m.closeAll([]*closing{c})
	return c
}

// closingOf counts the closing sessions of the owner's account on its connection
// that are of the owner's kind: editor or export. Must be called with m.mu held.
func (m *Manager) closingOf(owner Owner) int {
	n := 0
	for c := range m.closing {
		o := c.sess.owner()
		if o.key() == owner.key() && o.Private == owner.Private && o.GrantID == "" {
			n++
		}
	}
	return n
}

// CountForConnection returns the number of accounts that have a session on the
// connection or are opening one. Private sessions count too, because they use the
// connection's settings like any other.
func (m *Manager) CountForConnection(connID string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	accounts := make(map[string]struct{})
	for _, sess := range m.byID {
		if sess.ConnectionID == connID {
			accounts[sess.AccountID] = struct{}{}
		}
	}
	for o := range m.openings {
		if o.owner.ConnectionID == connID && o.err == nil {
			accounts[o.owner.AccountID] = struct{}{}
		}
	}
	return len(accounts)
}

// Removals returns a number that changes with every call of a RemoveFor method,
// before that method returns.
func (m *Manager) Removals() uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.removals
}

// RemoveForConnection ends all database sessions for the given connection ID.
// See removeWhere for the result.
func (m *Manager) RemoveForConnection(ctx context.Context, connID string) (int, error) {
	return m.removeWhere(ctx, "connection_revoked", func(o Owner) bool { return o.ConnectionID == connID })
}

// RemoveForAccount ends all database sessions owned by accountID. See
// removeWhere for the result.
func (m *Manager) RemoveForAccount(ctx context.Context, accountID string) (int, error) {
	return m.removeWhere(ctx, "account_revoked", func(o Owner) bool { return o.AccountID == accountID })
}

// RemoveForWorkspaceAccount ends all database sessions for an account inside
// one workspace. See removeWhere for the result.
func (m *Manager) RemoveForWorkspaceAccount(ctx context.Context, workspaceID, accountID string) (int, error) {
	return m.removeWhere(ctx, "workspace_access_revoked", func(o Owner) bool { return o.WorkspaceID == workspaceID && o.AccountID == accountID })
}

// RemoveForOrgAccount ends all database sessions for an account in an
// organization. See removeWhere for the result.
func (m *Manager) RemoveForOrgAccount(ctx context.Context, orgID, accountID string) (int, error) {
	return m.removeWhere(ctx, "organization_access_revoked", func(o Owner) bool { return o.OrgID == orgID && o.AccountID == accountID })
}

// RemoveForGrant ends all database sessions of a grant. An empty grantID matches
// none. See removeWhere for the result.
func (m *Manager) RemoveForGrant(ctx context.Context, grantID string) (int, error) {
	return m.removeWhere(ctx, "grant_revoked", func(o Owner) bool { return grantID != "" && o.GrantID == grantID })
}

// RemoveAgents stops grant-owned sessions and openings in orgID. With changesOnly,
// protected reads and schema lookups continue, but actual plans stop.
func (m *Manager) RemoveAgents(ctx context.Context, orgID string, changesOnly bool) (int, error) {
	return m.removeWhere(ctx, "policy_changed", func(o Owner) bool {
		return o.OrgID == orgID && o.GrantID != "" && (!changesOnly || !o.ReadOnly || o.Analyze)
	})
}

// RemoveNativeAgents stops only native actions, sessions and openings in orgID.
func (m *Manager) RemoveNativeAgents(ctx context.Context, orgID string) (int, error) {
	return m.removeWhere(ctx, "native_disabled", func(o Owner) bool {
		return o.OrgID == orgID && o.AgentNative
	})
}

// removeWhere unlinks every matching session, stops every matching opening, and
// waits until the matching sessions that were linked have ended, including
// those that something else had already started to close. It returns how many
// sessions it unlinked. When ctx is done first, the error matches ErrStillClosing.
func (m *Manager) removeWhere(ctx context.Context, reason string, match func(Owner) bool) (int, error) {
	var unlinked, pending []*closing
	m.mu.Lock()
	m.removals++
	m.stopOpeningsLocked(match, ErrOpeningRevoked)
	for c := range m.closing {
		if !c.late && match(c.sess.owner()) {
			pending = append(pending, c)
		}
	}
	for _, sess := range m.byID {
		if match(sess.owner()) {
			c := m.unlinkLocked(sess)
			c.reason = reason
			unlinked = append(unlinked, c)
		}
	}
	m.mu.Unlock()
	m.closeAll(unlinked)
	return len(unlinked), await(ctx, append(pending, unlinked...))
}

func await(ctx context.Context, sessions []*closing) error {
	var errs []error
	for _, c := range sessions {
		select {
		case <-c.done:
			errs = append(errs, c.err)
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ErrStillClosing, ctx.Err())
		}
	}
	return errors.Join(errs...)
}

// Close closes all sessions, stops the reaper goroutine and every opening, and
// returns when all of them have ended. No session can be opened afterwards. Safe
// to call multiple times.
func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		close(m.stop)
	})
	<-m.stopped

	everyone := func(Owner) bool { return true }
	m.mu.Lock()
	m.closed = true
	m.stopOpeningsLocked(everyone, ErrManagerClosed)
	m.mu.Unlock()
	_, _ = m.removeWhere(context.Background(), "shutdown", everyone) // failures reach onCloseFailure
	m.opens.Wait()
}

// ReapInterval bounds the delay between idle session checks.
const ReapInterval = 30 * time.Second

func (m *Manager) reap() {
	defer close(m.stopped)
	ticker := time.NewTicker(ReapInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
			// Not awaited: a slow close must not delay the next round.
			go m.reapIdle()
		}
	}
}

// reapIdle ends the sessions that have not been used for the idle timeout. A
// session that is running a statement is in use. Get marks a session as used
// under the same lock, so a session that was just handed out is never taken.
func (m *Manager) reapIdle() {
	var idle []*closing
	now := time.Now()
	m.mu.Lock()
	for _, sess := range m.byID {
		if sess.agentEnded == nil && sess.inFlight.Load() == 0 && now.Sub(sess.lastUsedAt()) > m.idleTimeout {
			idle = append(idle, m.unlinkLocked(sess))
		}
	}
	m.mu.Unlock()
	m.closeAll(idle)
	_ = await(context.Background(), idle) // failures reach onCloseFailure
}

// interrupt stops the running statements and keeps new ones from starting.
func (s *Session) interrupt() {
	s.runningMu.Lock()
	if !s.ending.Swap(true) {
		if s.closing == nil {
			s.closing = make(chan struct{})
		}
		close(s.closing)
	}
	s.runningMu.Unlock()
	s.CancelStatement()
}

// close ends the session. It waits for a statement that the driver cannot
// interrupt. The error reports a panic; each step runs even if the one before it
// panicked.
func (s *Session) close() error {
	// Interrupt the running statement first; otherwise closing waits for it
	// to finish on its own.
	s.interrupt()
	closeTunnel := sync.OnceValue(s.closeTunnel)
	if s.agentNative && s.teardown != nil && s.tunnelHealth.Load() != nil {
		// SSH channels have no socket deadlines. Closing the transport must
		// not wait indefinitely for a statement or driver close to return.
		timer := time.AfterFunc(nativeStopGrace, func() { _ = closeTunnel() })
		defer timer.Stop()
	}
	err := errors.Join(
		recovered("finishing the abandoned work of a database session", func() {
			s.calls.Wait()
			if v := s.abandonedPanic.Load(); v != nil {
				panic(*v)
			}
		}),
		recovered("ending the work of a database session", s.endWork),
		s.closeTarget(),
		closeTunnel(),
	)
	if s.agentNative && err != nil {
		return errors.New("native database connection close failed")
	}
	if err == nil && s.uncertain {
		return ErrAgentUncertain
	}
	return err
}

func (s *Session) closeTunnel() error {
	if s.teardown == nil {
		return nil
	}
	return recovered("closing the tunnel of a database session", s.teardown)
}

func (s *Session) closeTarget() error {
	var err error
	panicErr := recovered("closing a database session", func() { err = s.Conn.Close() })
	if s.agentNative && err != nil {
		return err
	}
	return panicErr
}

func recovered(doing string, fn func()) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = panicError(doing, v)
		}
	}()
	fn()
	return nil
}

func (s *Session) endWork() {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Closing a cursor can read the rest of its result, so interrupt idle
	// cursors too.
	for _, handle := range s.trackedCursors() {
		handle.statement.cancel(ErrStatementCanceled)
		handle.abandon()
		_ = handle.Close()
		s.forgetCursor(handle)
	}
	if controller, ok := s.Conn.(transaction.Controller); !s.agentNative && ok && controller.InTransaction() {
		err := controller.Rollback(context.Background())
		if s.agentEnded != nil {
			s.autoRollback, s.uncertain = true, err != nil
		}
	}
}
