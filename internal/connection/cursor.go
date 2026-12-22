package connection

import (
	"context"
	"sync"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

// QueryCursorHandle is an open cursor of a Session. Its methods serialize
// access to Cursor, so callers must not use Cursor directly while others hold
// the handle.
//
// The cursor's statement lives until the cursor is closed. It is detached from
// the request that opened it, so later requests can read further pages, and
// each read ties it to the reading request only while it runs.
//
// Lock order: Session.mu may be held while waiting for mu, never the reverse.
type QueryCursorHandle struct {
	ID     string
	Cursor cursor.QueryCursor

	// session and statement are nil for a handle around a bare cursor.
	session   *Session
	statement *statement
	// savepoint is the savepoint the statement was opened under in manual
	// mode, or empty.
	savepoint string

	mu     sync.Mutex
	ended  bool // the statement has been released
	failed bool // a read failed, which can leave the transaction aborted
}

// CursorPage is one page read from a cursor.
type CursorPage struct {
	Result *result.ResultSet
	State  cursor.QueryCursorState
}

// StartQueryCursor opens a cursor-backed query on the session and reads its
// first page as one statement, so a failure or an interrupt in either undoes
// the whole statement. Like Query it runs under the session mutex and through
// runInTransaction. The handle is nil when the first page is the whole result.
func (s *Session) StartQueryCursor(ctx context.Context, sql string, opts cursor.ScanOptions, args ...any) (*QueryCursorHandle, CursorPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cursorDriver, ok := s.Conn.(cursor.QueryCursorDriver)
	if !ok {
		return nil, CursorPage{}, ErrQueryCursorsUnsupported
	}
	defer s.touch()

	var handle *QueryCursorHandle
	var page CursorPage
	err := s.runInTransaction(ctx, sql, true, func(ctx context.Context) error {
		handle = &QueryCursorHandle{ID: newULID(), session: s, statement: s.newStatement(context.WithoutCancel(ctx))}
		var err error
		page, err = handle.read(ctx, func(stmtCtx context.Context) (CursorPage, error) {
			opened, err := cursorDriver.StartQuery(stmtCtx, cursor.QueryRequest{SQL: sql, Args: args})
			if err != nil {
				return CursorPage{}, err
			}
			handle.Cursor = opened
			rs, state, err := opened.Fetch(stmtCtx, opts)
			return CursorPage{Result: rs, State: state}, err
		})
		return err
	})
	if err != nil || page.State.Exhausted {
		return nil, page, err
	}

	if savepoints, ok := s.Conn.(transaction.SavepointController); ok && s.txMode == TxModeManual && savepoints.InTransaction() {
		handle.savepoint = transaction.NewSavepointName(s.savepointSeq)
	}
	if s.cursors == nil {
		s.cursors = make(map[string]*QueryCursorHandle)
	}
	s.cursors[handle.ID] = handle
	return handle, page, nil
}

// CloseCursor closes a cursor and releases it from the session. An unknown or
// already closed id is not an error.
func (s *Session) CloseCursor(cursorID string) error {
	s.mu.Lock()
	handle, ok := s.cursors[cursorID]
	s.touch()
	s.mu.Unlock()
	if !ok {
		return nil
	}

	// Close waits for a running fetch, so do not hold the session lock yet.
	err := handle.Close()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cursors[cursorID] == handle {
		s.dropCursorLocked(handle)
	}
	return err
}

// closeCursorsLocked closes every tracked cursor while s.mu is held, used by
// paths that must not release the session lock between resolving the
// transaction and invalidating the cursors pinned to it.
func (s *Session) closeCursorsLocked() {
	for _, handle := range s.cursors {
		_ = handle.Close()
		s.dropCursorLocked(handle)
	}
}

// dropCursorLocked releases a closed cursor from the session. In manual mode
// every other statement closes the open cursors first, so when a read of the
// cursor failed, its savepoint is still the latest and the transaction can
// return to it. Must be called with s.mu held.
func (s *Session) dropCursorLocked(handle *QueryCursorHandle) {
	delete(s.cursors, handle.ID)
	if handle.savepoint != "" && handle.failed {
		s.recoverToSavepoint(context.Background(), handle.savepoint)
	}
}

// Columns returns the columns of the cursor's result.
func (h *QueryCursorHandle) Columns() []result.Column {
	return h.Cursor.Columns()
}

// Fetch returns the next rows within opts. It waits for a concurrent Fetch or
// Close to finish. When ctx is done or CancelStatement is called during the
// read, the statement is interrupted and the cursor ends. When ctx is done
// before the read starts, the cursor stays open.
func (h *QueryCursorHandle) Fetch(ctx context.Context, opts cursor.ScanOptions) (*result.ResultSet, cursor.QueryCursorState, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.statement == nil {
		return h.Cursor.Fetch(ctx, opts)
	}
	if h.ended {
		return nil, cursor.QueryCursorState{Exhausted: true}, cursor.ErrCursorClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, cursor.QueryCursorState{}, err
	}
	page, err := h.read(ctx, func(stmtCtx context.Context) (CursorPage, error) {
		rs, state, err := h.Cursor.Fetch(stmtCtx, opts)
		return CursorPage{Result: rs, State: state}, err
	})
	return page.Result, page.State, err
}

// Ended reports whether the cursor can return no more rows, because its result
// is exhausted, a read failed or was interrupted, or it was closed.
func (h *QueryCursorHandle) Ended() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ended
}

// Close closes the cursor after any running Fetch. Use Session.CloseCursor to
// also release it from its session.
func (h *QueryCursorHandle) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closeLocked()
}

// read runs fn while the cursor's statement can be interrupted by ctx and by
// CancelStatement. The statement ends when fn fails, is interrupted, or
// exhausts the result; otherwise it stays open and no longer depends on ctx.
// The caller holds h.mu, or h is not shared yet.
func (h *QueryCursorHandle) read(ctx context.Context, fn func(stmtCtx context.Context) (CursorPage, error)) (CursorPage, error) {
	untrack := h.session.track(h.statement)
	linked := make(chan struct{})
	unlink := context.AfterFunc(ctx, func() {
		defer close(linked)
		h.statement.cancel(context.Cause(ctx))
	})

	page, err := fn(h.statement.stmtCtx)

	if !unlink() {
		<-linked
	}
	untrack()
	if err == nil && !page.State.Exhausted {
		// An interrupt that arrives after the last row of the page was read
		// still ends the statement, so the cursor must not look usable.
		err = context.Cause(h.statement.ctx)
	}
	if err != nil {
		h.failed = true
		return CursorPage{State: cursor.QueryCursorState{Exhausted: true}}, h.endLocked(err)
	}
	if page.State.Exhausted {
		_ = h.endLocked(nil)
	}
	return page, nil
}

func (h *QueryCursorHandle) closeLocked() error {
	if h.ended {
		return nil
	}
	if h.statement == nil {
		return h.Cursor.Close()
	}
	h.ended = true
	err := h.Cursor.Close()
	_ = h.statement.end(nil)
	return err
}

// endLocked closes the rows, releases the statement, and maps err like
// statement.end.
func (h *QueryCursorHandle) endLocked(err error) error {
	h.ended = true
	if h.Cursor != nil {
		_ = h.Cursor.Close()
	}
	return h.statement.end(err)
}
