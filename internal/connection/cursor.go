package connection

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/classifier"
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
// Session.cursorsMu is taken last and never held while waiting for another.
type QueryCursorHandle struct {
	ID     string
	Cursor cursor.QueryCursor

	// session and statement are nil for a handle around a bare cursor.
	session   *Session
	statement *statement
	sql       string
	// inTransaction reports whether the statement runs in a manual transaction.
	inTransaction bool
	// savepoint is the savepoint the statement was opened under in manual
	// commit mode, or empty.
	savepoint string
	// abandoned is done when the session no longer needs the transaction, so
	// that stopping the statement may cost the connection.
	abandoned context.Context
	abandon   context.CancelFunc

	mu          sync.Mutex
	ended       atomic.Bool // the statement has been released; written under mu
	failed      bool        // a read failed, which can leave the transaction aborted
	interrupted bool        // the statement was interrupted while it was closed
	// stopped is set once the statement has ended and its stop, if any, was
	// confirmed. It outlives the session's tracking of the cursor.
	stopped atomic.Bool
}

// CursorPage is one page read from a cursor.
type CursorPage struct {
	Result *result.ResultSet
	State  cursor.QueryCursorState
}

// StartQueryCursor opens a cursor-backed query on the session and reads its
// first page as one statement, so a failure or an interrupt in either undoes
// the whole statement. Like Query it runs under the session mutex and through
// runStatement. The handle is nil when the first page is the whole result.
func (s *Session) StartQueryCursor(ctx context.Context, sql string, opts cursor.ScanOptions, args ...any) (*QueryCursorHandle, CursorPage, error) {
	return s.startQueryCursor(ctx, sql, opts, false, args...)
}

// StartReadOnlyCursor is StartQueryCursor with mandatory target read-only mode.
func (s *Session) StartReadOnlyCursor(ctx context.Context, sql string, opts cursor.ScanOptions, args ...any) (*QueryCursorHandle, CursorPage, error) {
	return s.startQueryCursor(ctx, sql, opts, true, args...)
}

func (s *Session) startQueryCursor(ctx context.Context, sql string, opts cursor.ScanOptions, readOnly bool, args ...any) (*QueryCursorHandle, CursorPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cursorDriver, ok := s.Conn.(cursor.QueryCursorDriver)
	if readOnly {
		var err error
		cursorDriver, err = s.readOnlyQueries()
		if err != nil {
			return nil, CursorPage{}, err
		}
	} else if !ok {
		return nil, CursorPage{}, ErrQueryCursorsUnsupported
	}
	defer s.touch()

	var handle *QueryCursorHandle
	var page CursorPage
	err := s.runStatement(ctx, sql, true, readOnly, func(ctx context.Context) error {
		handle = &QueryCursorHandle{ID: newULID(), session: s, statement: s.newStatement(context.WithoutCancel(ctx)), sql: sql}
		handle.abandoned, handle.abandon = context.WithCancel(context.Background())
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

	if controller, ok := s.Conn.(transaction.Controller); ok && s.txMode == TxModeManual && controller.InTransaction() {
		handle.inTransaction = true
		if _, ok := s.Conn.(transaction.SavepointController); ok {
			handle.savepoint = transaction.NewSavepointName(s.savepointSeq)
		}
	}
	s.cursorsMu.Lock()
	defer s.cursorsMu.Unlock()
	if s.cursors == nil {
		s.cursors = make(map[string]*QueryCursorHandle)
	}
	s.cursors[handle.ID] = handle
	return handle, page, nil
}

// CloseCursor closes a cursor whose result is no longer wanted and releases it
// from the session. A read statement that has not finished is stopped on the
// target, also during a fetch, instead of reading the rest of its result; see
// interruptible for the exceptions. In manual commit mode the transaction then
// returns to the cursor's savepoint if the interrupt aborted it, and it is kept
// even when the target does not react to the interrupt.
//
// An unknown or already closed id is not an error. ErrStopUnconfirmed is
// returned when the target did not confirm that it stopped the statement.
func (s *Session) CloseCursor(cursorID string) error {
	return s.closeCursor(cursorID, func(*QueryCursorHandle) bool { return true })
}

// CloseIdleCursor closes a cursor that has not been read for a long time. It is
// CloseCursor, except that nobody asked for it: a cursor in an open transaction
// is read to the end, so that the user cannot commit a transaction from which a
// statement was silently undone.
func (s *Session) CloseIdleCursor(cursorID string) error {
	return s.closeCursor(cursorID, func(h *QueryCursorHandle) bool { return !h.inTransaction })
}

// closeCursor stops the statement without the session lock, which another
// statement can hold for as long as it runs.
func (s *Session) closeCursor(cursorID string, interrupt func(*QueryCursorHandle) bool) error {
	s.touch()
	s.cursorsMu.Lock()
	handle, ok := s.cursors[cursorID]
	s.cursorsMu.Unlock()
	if !ok {
		return nil
	}
	var cause error
	if interrupt(handle) {
		cause = ErrStatementCanceled
	}
	err := handle.close(cause)
	if !handle.needsRecovery() {
		s.forgetCursor(handle)
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropCursorLocked(handle)
	return err
}

// Causes of the stop of a cursor by other work in its transaction. They match
// ErrStatementCanceled.
var (
	ErrStoppedByStatement = fmt.Errorf("stopped by another statement: %w", ErrStatementCanceled)
	ErrStoppedByCommit    = fmt.Errorf("stopped by a commit: %w", ErrStatementCanceled)
)

// ErrNotStarted marks the error of a statement, commit or rollback that was
// cancelled while it waited for a cursor to end. It changed nothing, and the
// session, its transaction and the statement of the cursor are kept.
var ErrNotStarted = errors.New("canceled before it started")

// closeCursorsLocked closes every tracked cursor while s.mu is held, used by
// paths that must not release the session lock between resolving the
// transaction and invalidating the cursors pinned to it. A statement that is
// not finished is stopped with cause, or runs to its end if it must not be
// interrupted; see interruptible. CancelStatement and the end of ctx end that
// wait with ErrNotStarted. The cursor then stays tracked while it ends.
func (s *Session) closeCursorsLocked(ctx context.Context, cause error) error {
	for _, handle := range s.trackedCursors() {
		if err := s.awaitLocked(ctx, func() { _ = handle.close(cause) }); err != nil {
			return err
		}
		s.dropCursorLocked(handle)
	}
	return nil
}

// awaitLocked waits for end, which may take as long as a statement, and stops
// waiting when ctx is done or CancelStatement or CancelWait is called. Must be
// called with s.mu held, but end must not need it.
func (s *Session) awaitLocked(ctx context.Context, end func()) error {
	wait := &statement{waiting: true}
	wait.ctx, wait.cancel = context.WithCancelCause(ctx)
	defer wait.cancel(nil)
	defer s.track(wait)()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		end()
	}()
	select {
	case <-ended:
		return nil
	case <-wait.ctx.Done():
		return notStarted(wait.ctx)
	}
}

// notStarted returns ErrNotStarted with the cause when ctx is done, else nil.
func notStarted(ctx context.Context) error {
	if ctx.Err() == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrNotStarted, context.Cause(ctx))
}

// discardCursorsLocked closes every tracked cursor when the open transaction is
// about to be rolled back, which undoes the statements of its cursors anyway.
// Waiting ends like in closeCursorsLocked. Must be called with s.mu held.
func (s *Session) discardCursorsLocked(ctx context.Context) error {
	for _, handle := range s.trackedCursors() {
		var cause error
		if handle.inTransaction {
			cause = ErrStatementCanceled
			handle.abandon()
		}
		if err := s.awaitLocked(ctx, func() { _ = handle.close(cause) }); err != nil {
			return err
		}
		s.forgetCursor(handle)
	}
	return nil
}

func (s *Session) trackedCursors() []*QueryCursorHandle {
	s.cursorsMu.Lock()
	defer s.cursorsMu.Unlock()
	return slices.Collect(maps.Values(s.cursors))
}

// forgetCursor stops tracking handle and reports whether it was tracked.
func (s *Session) forgetCursor(handle *QueryCursorHandle) bool {
	s.cursorsMu.Lock()
	defer s.cursorsMu.Unlock()
	if s.cursors[handle.ID] != handle {
		return false
	}
	delete(s.cursors, handle.ID)
	return true
}

// dropCursorLocked releases a closed cursor from the session. In manual commit
// mode every other statement closes the open cursors first, so the cursor's
// savepoint is still the latest and the transaction can return to it. Must be
// called with s.mu held.
func (s *Session) dropCursorLocked(handle *QueryCursorHandle) {
	if !s.forgetCursor(handle) || !handle.needsRecovery() {
		return
	}
	// An interrupt can arrive after the target finished the statement, whose
	// changes then belong to the transaction. An aborted transaction refuses a
	// new savepoint.
	if !handle.failed && s.acceptsSavepoint() {
		return
	}
	s.recoverToSavepoint(context.Background(), handle.savepoint)
}

func (s *Session) acceptsSavepoint() bool {
	savepoints, ok := s.Conn.(transaction.SavepointController)
	if !ok || !savepoints.InTransaction() {
		return false
	}
	ctx, cancelSavepoint := recoveryContext(context.Background())
	defer cancelSavepoint()
	s.savepointSeq++
	return savepoints.Savepoint(ctx, transaction.NewSavepointName(s.savepointSeq)) == nil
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
	if h.ended.Load() {
		return nil, cursor.QueryCursorState{Exhausted: true}, cursor.ErrCursorClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, cursor.QueryCursorState{}, err
	}
	if !start(ctx, h.inTransaction) {
		return nil, cursor.QueryCursorState{}, ErrNotStarted
	}
	page, err := h.read(ctx, func(stmtCtx context.Context) (CursorPage, error) {
		rs, state, err := h.Cursor.Fetch(stmtCtx, opts)
		return CursorPage{Result: rs, State: state}, err
	})
	return page.Result, page.State, err
}

// InTransaction reports whether the cursor's statement runs in a manual
// transaction.
func (h *QueryCursorHandle) InTransaction() bool { return h.inTransaction }

// Ended reports whether the cursor can return no more rows, because its result
// is exhausted, a read failed or was interrupted, or it was closed.
func (h *QueryCursorHandle) Ended() bool { return h.ended.Load() }

// Close closes the cursor after any running Fetch and reads the rest of its
// result, so that the statement completes on the target. Use Session.CloseCursor
// to stop the statement and to release the cursor from its session.
func (h *QueryCursorHandle) Close() error { return h.close(nil) }

// close closes the cursor. With a cause it interrupts the statement if it is
// interruptible. It returns after the target has stopped the statement or the
// driver has given up, so that the interrupt cannot hit a later statement.
func (h *QueryCursorHandle) close(cause error) error {
	if cause != nil && !h.ended.Load() && h.interruptible() {
		if h.inTransaction {
			// Losing the connection would lose the transaction.
			cause = cancel.Gently(h.abandoned, cause)
		}
		h.statement.cancel(cause)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closeLocked()
}

// StoppedBy returns ErrStoppedByStatement or ErrStoppedByCommit when that
// stopped the cursor before its result was read to the end, and otherwise nil.
func (h *QueryCursorHandle) StoppedBy() error {
	if h.statement == nil || !h.ended.Load() {
		return nil
	}
	cause := context.Cause(h.statement.ctx)
	for _, stop := range []error{ErrStoppedByStatement, ErrStoppedByCommit} {
		if errors.Is(cause, stop) {
			return stop
		}
	}
	return nil
}

// StopErr returns nil when the cursor's statement is known to have ended, and
// otherwise an error that matches ErrStopUnconfirmed, also while the cursor is
// still open or closing. It does not wait, and it reports the outcome to a caller
// whose cursor was closed by something else, such as the end of the session.
func (h *QueryCursorHandle) StopErr() error {
	if h.stopped.Load() {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrStopUnconfirmed, ErrStatementCanceled)
}

// interruptible reports whether closing the cursor early may stop its
// statement. An interrupt undoes what the statement did, so only a statement
// that the engine itself classifies as a read qualifies; an INSERT, UPDATE or
// DELETE that returns rows does not. Without cancel.StatementCanceler an
// interrupt can cost the connection, and in a transaction without savepoints it
// can cost the transaction.
func (h *QueryCursorHandle) interruptible() bool {
	if h.statement == nil || !h.session.CancelsStatements() || (h.inTransaction && h.savepoint == "") {
		return false
	}
	return h.session.kindOf(h.sql) == classifier.KindDQL
}

// needsRecovery reports whether the cursor can have aborted the transaction it
// ran in. The cursor must be closed.
func (h *QueryCursorHandle) needsRecovery() bool {
	return h.savepoint != "" && (h.failed || h.interrupted)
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
	if h.ended.Load() {
		return nil
	}
	if h.statement == nil {
		return h.Cursor.Close()
	}
	defer h.abandon()
	h.ended.Store(true)
	err := h.Cursor.Close()
	if cause := context.Cause(h.statement.ctx); cause != nil {
		h.interrupted = true
		if err := h.statement.end(cause); errors.Is(err, ErrStopUnconfirmed) {
			return err
		}
		h.stopped.Store(true)
		return nil
	}
	_ = h.statement.end(nil)
	h.stopped.Store(true)
	return err
}

// endLocked closes the rows, releases the statement, and maps err like
// statement.end.
func (h *QueryCursorHandle) endLocked(err error) error {
	defer h.abandon()
	h.ended.Store(true)
	if h.Cursor != nil {
		_ = h.Cursor.Close()
	}
	err = h.statement.end(err)
	h.stopped.Store(!errors.Is(err, ErrStopUnconfirmed))
	return err
}
