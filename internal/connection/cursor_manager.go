package connection

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
)

// QueryCursorCreateParams describes the runtime ownership metadata for a live
// query cursor. Authorization is still handled by the caller; the manager only
// owns cursor lifecycle and cleanup.
type QueryCursorCreateParams struct {
	ParentSession *Session
	Cursor        *QueryCursorHandle
}

// QueryCursorRecord tracks one live query cursor. The parent session is the
// authority for account, org, workspace, and connection scope.
type QueryCursorRecord struct {
	ID              string
	ParentSessionID string
	ParentSession   *Session
	CursorID        string
	Cursor          *QueryCursorHandle
	CreatedAt       time.Time
	LastUsedAt      time.Time
	Closed          bool
	Exhausted       bool
	mu              sync.Mutex
}

// QueryCursorManager owns in-memory query cursor records, idle expiry, and
// cleanup of the underlying session cursor handles.
type QueryCursorManager struct {
	mu          sync.RWMutex
	cursors     map[string]*QueryCursorRecord
	idleTimeout time.Duration
	stop        chan struct{}
	stopped     chan struct{}
	closeOnce   sync.Once
	reaps       sync.WaitGroup
}

// NewQueryCursorManager creates a cursor manager and starts its idle reaper.
func NewQueryCursorManager(idleTimeout time.Duration) *QueryCursorManager {
	m := &QueryCursorManager{
		cursors:     make(map[string]*QueryCursorRecord),
		idleTimeout: idleTimeout,
		stop:        make(chan struct{}),
		stopped:     make(chan struct{}),
	}
	go m.reap()
	return m
}

// Create registers a cursor and returns its record. If shutdown has started,
// it closes the cursor so a late first page cannot leave a live cursor behind.
func (m *QueryCursorManager) Create(params QueryCursorCreateParams) *QueryCursorRecord {
	now := time.Now()
	qc := &QueryCursorRecord{
		ID:              ulid.Make().String(),
		ParentSessionID: queryCursorParentSessionID(params.ParentSession),
		ParentSession:   params.ParentSession,
		CursorID:        params.Cursor.ID,
		Cursor:          params.Cursor,
		CreatedAt:       now,
		LastUsedAt:      now,
	}

	m.mu.Lock()
	m.cursors[qc.ID] = qc
	m.mu.Unlock()
	select {
	case <-m.stop:
		_, _ = qc.close((*Session).CloseCursor)
	default:
	}
	return qc
}

func queryCursorParentSessionID(session *Session) string {
	if session == nil {
		return ""
	}
	return session.ID
}

// Get returns a cursor record by id without changing its idle timestamp.
func (m *QueryCursorManager) Get(id string) (*QueryCursorRecord, bool) {
	m.mu.RLock()
	qc, ok := m.cursors[id]
	m.mu.RUnlock()
	return qc, ok
}

// Stopped returns the records of the session's cursors that were stopped by
// other work in their transaction (QueryCursorHandle.StoppedBy), newest first
// and at most limit of them.
func (m *QueryCursorManager) Stopped(session *Session, limit int) []*QueryCursorRecord {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var stopped []*QueryCursorRecord
	for _, qc := range m.cursors {
		if qc.ParentSession == session && qc.Cursor.StoppedBy() != nil {
			stopped = append(stopped, qc)
		}
	}
	// Record ids are ULIDs, which sort by creation time.
	slices.SortFunc(stopped, func(a, b *QueryCursorRecord) int { return strings.Compare(b.ID, a.ID) })
	return stopped[:min(len(stopped), limit)]
}

// Remove unregisters a cursor record and closes its cursor like
// Session.CloseCursor. It reports whether there was an open record.
func (m *QueryCursorManager) Remove(id string) (bool, error) {
	qc, ok := m.take(id)
	if !ok {
		return false, nil
	}
	return qc.close((*Session).CloseCursor)
}

// Forget unregisters a cursor record without closing its cursor, which ends
// with its session. It is for a cursor of a session that is closing: closing the
// cursor as well would wait for whatever the session still waits for.
func (m *QueryCursorManager) Forget(id string) bool {
	_, ok := m.take(id)
	return ok
}

// Close stops the idle reaper and closes all remaining cursors. Records stay
// available so an agent action can check the target's stop after shutdown.
func (m *QueryCursorManager) Close() {
	m.closeOnce.Do(func() {
		close(m.stop)
	})
	<-m.stopped

	m.mu.RLock()
	cursors := make([]*QueryCursorRecord, 0, len(m.cursors))
	for _, qc := range m.cursors {
		cursors = append(cursors, qc)
	}
	m.mu.RUnlock()

	inParallel(cursors, func(qc *QueryCursorRecord) { _, _ = qc.close((*Session).CloseCursor) })
	m.reaps.Wait()
}

func (m *QueryCursorManager) take(id string) (*QueryCursorRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	qc, ok := m.cursors[id]
	if ok {
		delete(m.cursors, id)
	}
	return qc, ok
}

func (m *QueryCursorManager) reap() {
	defer close(m.stopped)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case now := <-ticker.C:
			// Not awaited: closing a cursor can read the rest of its result, which
			// must not delay the next round.
			m.reaps.Go(func() { m.ReapIdle(now) })
		}
	}
}

// ReapIdle removes cursors whose idle timeout has elapsed and closes them like
// Session.CloseIdleCursor.
func (m *QueryCursorManager) ReapIdle(now time.Time) int {
	m.mu.Lock()
	expired := make([]*QueryCursorRecord, 0)
	for id, qc := range m.cursors {
		qc.mu.Lock()
		expiredCursor := qc.Closed || now.Sub(qc.LastUsedAt) > m.idleTimeout
		qc.mu.Unlock()
		if expiredCursor {
			expired = append(expired, qc)
			delete(m.cursors, id)
		}
	}
	m.mu.Unlock()

	inParallel(expired, func(qc *QueryCursorRecord) { _, _ = qc.close((*Session).CloseIdleCursor) })
	return len(expired)
}

// Touch refreshes the cursor idle timestamp. It returns false if the cursor was
// already closed.
func (qc *QueryCursorRecord) Touch() bool {
	qc.mu.Lock()
	defer qc.mu.Unlock()
	if qc.Closed {
		return false
	}
	qc.LastUsedAt = time.Now()
	return true
}

// MarkExhausted records that the cursor reached the end of its result stream.
func (qc *QueryCursorRecord) MarkExhausted() {
	qc.mu.Lock()
	defer qc.mu.Unlock()
	qc.Exhausted = true
}

// State returns the current terminal flags for logging and diagnostics.
func (qc *QueryCursorRecord) State() (closed bool, exhausted bool) {
	qc.mu.Lock()
	defer qc.mu.Unlock()
	return qc.Closed, qc.Exhausted
}

func (qc *QueryCursorRecord) close(closeCursor func(s *Session, cursorID string) error) (bool, error) {
	qc.mu.Lock()
	if qc.Closed {
		qc.mu.Unlock()
		return false, nil
	}
	qc.Closed = true
	qc.mu.Unlock()

	switch {
	case qc.ParentSession != nil:
		return true, closeCursor(qc.ParentSession, qc.CursorID)
	case qc.Cursor != nil:
		return true, qc.Cursor.Close()
	default:
		return true, nil
	}
}
