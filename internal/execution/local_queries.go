package execution

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/execution/resultstream"
)

const (
	// cursorIdleTimeout bounds how long an unfetched cursor stays open.
	cursorIdleTimeout = 30 * time.Minute

	defaultCursorPageSize = 200
	// maxCursorPageSize caps a page when the caller supplies no row ceiling.
	maxCursorPageSize = 10000
)

func pageSizeFor(requested int, limits Limits) int {
	size := requested
	if size <= 0 {
		size = defaultCursorPageSize
	}
	ceiling := maxCursorPageSize
	if limits.MaxRows > 0 {
		ceiling = limits.MaxRows
	}
	if size > ceiling {
		return ceiling
	}
	return size
}

func scanOptions(maxRows int, limits Limits) cursor.ScanOptions {
	return cursor.ScanOptions{MaxRows: maxRows, MaxBytes: limits.MaxBytes}
}

// maxStoppedCursors bounds the stopped cursors a transaction status lists. One
// statement stops at most the cursors opened since the one before it.
const maxStoppedCursors = 20

func (r *LocalRuntime) stoppedCursors(sess *connection.Session) []StoppedCursor {
	var stopped []StoppedCursor
	for _, record := range r.cursors.Stopped(sess, maxStoppedCursors) {
		if reason := stopReason(record.Cursor); reason != "" {
			stopped = append(stopped, StoppedCursor{ID: CursorID(record.ID), Reason: reason})
		}
	}
	return stopped
}

func stopReason(handle *connection.QueryCursorHandle) StopReason {
	switch stop := handle.StoppedBy(); {
	case errors.Is(stop, connection.ErrStoppedByStatement):
		return StoppedByStatement
	case errors.Is(stop, connection.ErrStoppedByCommit):
		return StoppedByCommit
	default:
		return ""
	}
}

func (r *LocalRuntime) txStatusOf(sess *connection.Session) TxStatus {
	st := sess.TransactionStatus()
	return TxStatus{
		Mode:              TxMode(st.Mode),
		Open:              st.Open,
		PendingStatements: st.PendingStatements,
		Statements:        st.Statements,
		StoppedCursors:    r.stoppedCursors(sess),

		CancelDiscardsChanges: st.CancelDiscardsChanges,
	}
}

// failed maps err for op. When the driver cancels only the running statement
// (cancel.StatementCanceler), an interrupted query or execution leaves the
// session and its transaction usable. Otherwise the statement may still be
// running on the target connection, so the session is discarded instead of
// returning a connection in an unknown state. A statement that had not started
// (connection.ErrNotStarted) always leaves it usable. An InterruptedError says
// what the interrupt ended besides the statement.
func (r *LocalRuntime) failed(ctx context.Context, sess *connection.Session, op operation, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, connection.ErrAgentUncertain) {
		return ErrOutcomeUnknown
	}
	if errors.Is(err, connection.ErrAgentRolledBack) {
		for _, cause := range []error{context.DeadlineExceeded, context.Canceled} {
			if errors.Is(err, cause) {
				return fmt.Errorf("%w: %w", ErrAgentRolledBack, cause)
			}
		}
		return ErrAgentRolledBack
	}
	closed := false
	if isContextError(err) || ctx.Err() != nil {
		if !isContextError(err) {
			err = errors.Join(ctx.Err(), err)
		}
		if op == opQuery || op == opExecute || op == opFetch || op == opMetadata {
			kept := sess.CancelsStatements() || errors.Is(err, connection.ErrNotStarted)
			if !kept {
				r.manager.RemoveInBackground(sess.ID)
			}
			closed = !kept || sess.Ended()
			r.logger.DebugContext(ctx, "statement interrupted",
				slog.String("session_id", sess.ID),
				slog.Bool("session_kept", !closed))
		}
	}
	var inTransaction *connection.InterruptedError
	rolledBack := errors.As(err, &inTransaction) && (closed || inTransaction.TransactionEnded)
	err = mapError(err, op)
	if closed || rolledBack {
		return &InterruptedError{Err: err, SessionClosed: closed, TransactionRolledBack: rolledBack}
	}
	return err
}

// Query implements [Queries]. When the driver has no cursors it reads the whole
// result within the limits, unless the request requires a cursor.
func (r *LocalRuntime) Query(ctx context.Context, scope Scope, req QueryRequest) (QueryResult, error) {
	sess, err := r.session(scope, req.SessionID)
	if err != nil {
		return QueryResult{}, mapError(err, opQuery)
	}
	start := time.Now()

	if req.Analyze {
		plan, err := connection.Detached(ctx, sess, func(ctx context.Context) (engine.ActualPlan, error) {
			return sess.Analyze(ctx, req.SQL, scanOptions(req.Limits.MaxRows, req.Limits))
		})
		if err != nil {
			return QueryResult{}, r.failed(ctx, sess, opQuery, err)
		}
		plan.DurationMS = time.Since(start).Milliseconds()
		return QueryResult{ActualPlan: plan, Exhausted: true}, nil
	}
	if req.PlainPlan {
		rs, status, err := r.run(ctx, sess, func(ctx context.Context) (*result.ResultSet, error) {
			return sess.QueryPlainPlan(ctx, req.SQL, scanOptions(req.Limits.MaxRows, req.Limits))
		})
		if err != nil {
			return QueryResult{}, r.failed(ctx, sess, opQuery, err)
		}
		rs.DurationMs = time.Since(start).Milliseconds()
		rs.Exhausted = new(!rs.Truncated)
		return QueryResult{Result: rs, Exhausted: *rs.Exhausted, Transaction: status}, nil
	}

	if req.Explain != nil {
		rs, status, err := r.run(ctx, sess, func(ctx context.Context) (*result.ResultSet, error) {
			return sess.ExecuteExplainPlan(ctx, *req.Explain, scanOptions(req.Limits.MaxRows, req.Limits))
		})
		if err != nil {
			return QueryResult{}, r.failed(ctx, sess, opQuery, err)
		}
		rs.DurationMs = time.Since(start).Milliseconds()
		return QueryResult{Result: rs, Exhausted: true, Transaction: status}, nil
	}

	if req.UseCursor {
		out, err := r.queryWithCursor(ctx, sess, req, start)
		if err == nil {
			return out, nil
		}
		if !errors.Is(err, connection.ErrQueryCursorsUnsupported) || req.RequireCursor {
			return QueryResult{}, r.failed(ctx, sess, opQuery, err)
		}
		r.logger.InfoContext(ctx, "query cursor unsupported; falling back to buffered query",
			slog.String("session_id", sess.ID))
	}

	rs, status, err := r.run(ctx, sess, func(ctx context.Context) (*result.ResultSet, error) {
		return sess.QueryWithOptions(ctx, req.SQL, scanOptions(req.Limits.MaxRows, req.Limits), req.Args...)
	})
	if err != nil {
		return QueryResult{}, r.failed(ctx, sess, opQuery, err)
	}
	rs.DurationMs = time.Since(start).Milliseconds()
	return QueryResult{Result: rs, Exhausted: true, Transaction: status}, nil
}

// run runs a statement through connection.Detached and reads the transaction
// status after it. The status waits for the session too, so it is read there and
// not by the caller.
func (r *LocalRuntime) run(ctx context.Context, sess *connection.Session, statement func(ctx context.Context) (*result.ResultSet, error)) (*result.ResultSet, TxStatus, error) {
	type finished struct {
		rs     *result.ResultSet
		status TxStatus
	}
	out, err := connection.Detached(ctx, sess, func(ctx context.Context) (finished, error) {
		rs, err := statement(ctx)
		if err != nil {
			return finished{}, err
		}
		return finished{rs, r.txStatusOf(sess)}, nil
	})
	return out.rs, out.status, err
}

func (r *LocalRuntime) queryWithCursor(ctx context.Context, sess *connection.Session, req QueryRequest, start time.Time) (QueryResult, error) {
	pageSize := pageSizeFor(req.PageSize, req.Limits)

	// ctx can interrupt the statement only until the first page is read. The
	// cursor outlives the operation that opened it; Fetch, CloseCursor, session
	// removal and the idle reaper own cleanup afterwards.
	type opened struct {
		handle *connection.QueryCursorHandle
		page   connection.CursorPage
		status TxStatus
	}
	open, err := connection.Detached(ctx, sess, func(ctx context.Context) (opened, error) {
		handle, page, err := sess.StartQueryCursor(ctx, req.SQL, scanOptions(pageSize, req.Limits), req.Args...)
		if err != nil {
			return opened{}, err
		}
		return opened{handle, page, r.txStatusOf(sess)}, nil
	})
	if err != nil {
		return QueryResult{}, err
	}
	rs, state := open.page.Result, open.page.State
	rs.DurationMs = time.Since(start).Milliseconds()
	rs.PageSize = pageSize
	exhausted := state.Exhausted
	rs.Exhausted = &exhausted

	out := QueryResult{Result: rs, Exhausted: exhausted, Transaction: open.status}
	if !exhausted {
		record := r.cursors.Create(connection.QueryCursorCreateParams{ParentSession: sess, Cursor: open.handle})
		out.CursorID = CursorID(record.ID)
		rs.QueryCursorID = record.ID
	}
	r.logger.DebugContext(ctx, "query cursor initial page returned",
		slog.String("session_id", sess.ID),
		slog.String("query_cursor_id", string(out.CursorID)),
		slog.Int("page_size", pageSize),
		slog.Int("rows_returned", state.RowsReturned),
		slog.Int64("bytes_returned", state.BytesReturned),
		slog.Bool("exhausted", state.Exhausted),
		slog.Bool("truncated", rs.Truncated),
		slog.Int64("duration_ms", rs.DurationMs))
	return out, nil
}

// ownedCursor returns the cursor record when it exists and belongs to the
// given session within scope. An empty id matches any session in scope.
func (r *LocalRuntime) ownedCursor(scope Scope, id SessionID, cursorID CursorID) (*connection.QueryCursorRecord, bool) {
	record, ok := r.cursors.Get(string(cursorID))
	if !ok || record.ParentSession == nil ||
		(id != "" && record.ParentSession.ID != string(id)) || !ownedBy(record.ParentSession, scope) {
		return nil, false
	}
	return record, true
}

// cursorFor resolves a live cursor for scope. A cursor that is unknown or not
// owned by the caller's session is treated identically: the caller's own
// session is validated (session_not_found when it is not theirs), and only a
// proven-valid scope may learn cursor_lost. A caller therefore cannot tell a
// foreign cursor id from an unknown one. The owner of a cursor whose session
// has since closed gets cursor_lost because ownership is judged from the
// cursor's recorded parent scope. Without a session id there is no session to
// validate, so an unknown or foreign cursor is simply cursor_lost.
func (r *LocalRuntime) cursorFor(scope Scope, id SessionID, cursorID CursorID) (*connection.QueryCursorRecord, error) {
	record, owned := r.ownedCursor(scope, id, cursorID)
	if !owned {
		if id != "" {
			if _, err := r.session(scope, id); err != nil {
				return nil, err
			}
		}
		return nil, &Failure{Code: FailureCursorLost, Err: ErrCursorLost}
	}
	if live, ok := r.manager.Get(record.ParentSession.ID); !ok || live != record.ParentSession || !record.Touch() {
		_, _ = r.releaseCursor(record)
		return nil, &Failure{Code: FailureCursorLost, Err: ErrCursorLost}
	}
	return record, nil
}

// releaseCursor drops the record and closes its cursor. The cursors of a session
// that is closing end with it, which can take as long as a statement when the
// driver cannot interrupt one.
func (r *LocalRuntime) releaseCursor(record *connection.QueryCursorRecord) (bool, error) {
	if sess := record.ParentSession; sess.Ended() && !sess.CancelsStatements() {
		return r.cursors.Forget(record.ID), nil
	}
	return r.cursors.Remove(record.ID)
}

// Fetch implements [Queries]. A failed or interrupted fetch closes the cursor.
// A fetch whose context ended before it could start leaves the cursor open. A
// cursor stopped by other work in its transaction fails with
// CursorStoppedError.
func (r *LocalRuntime) Fetch(ctx context.Context, scope Scope, req FetchRequest) (QueryResult, error) {
	record, err := r.cursorFor(scope, req.SessionID, req.CursorID)
	if err != nil {
		return QueryResult{}, err
	}
	pageSize := pageSizeFor(req.PageSize, req.Limits)
	start := time.Now()

	sess := record.ParentSession
	page, err := connection.Detached(ctx, sess, func(ctx context.Context) (connection.CursorPage, error) {
		rs, state, err := record.Cursor.Fetch(ctx, scanOptions(pageSize, req.Limits))
		return connection.CursorPage{Result: rs, State: state}, err
	})
	rs, state := page.Result, page.State
	if err != nil && !sess.CancelsStatements() && errors.Is(err, connection.ErrStopUnconfirmed) {
		// The fetch may still use the cursor, which ends with the session.
		r.cursors.Forget(record.ID)
		if record.Cursor.InTransaction() {
			err = &connection.InterruptedError{Err: err, TransactionEnded: true}
		}
		return QueryResult{}, r.failed(ctx, sess, opFetch, err)
	}
	if err != nil {
		if !record.Cursor.Ended() && (isContextError(err) || ctx.Err() != nil) {
			return QueryResult{}, mapError(err, opFetch)
		}
		_, _ = r.releaseCursor(record)
		if reason := stopReason(record.Cursor); reason != "" {
			return QueryResult{}, &Failure{Code: FailureCursorLost, Err: &CursorStoppedError{Reason: reason}}
		}
		if record.Cursor.InTransaction() && (isContextError(err) || ctx.Err() != nil) {
			err = &connection.InterruptedError{Err: err, TransactionEnded: !sess.TransactionStatus().Open}
		}
		return QueryResult{}, r.failed(ctx, sess, opFetch, err)
	}
	rs.DurationMs = time.Since(start).Milliseconds()
	rs.PageSize = pageSize
	exhausted := state.Exhausted
	rs.Exhausted = &exhausted

	out := QueryResult{Result: rs, Exhausted: exhausted}
	if exhausted {
		record.MarkExhausted()
		_, _ = r.cursors.Remove(record.ID)
	} else {
		out.CursorID = req.CursorID
		rs.QueryCursorID = record.ID
	}
	r.logger.DebugContext(ctx, "query cursor fetched",
		slog.String("session_id", string(req.SessionID)),
		slog.String("query_cursor_id", record.ID),
		slog.Int("page_size", pageSize),
		slog.Int("rows_returned", state.RowsReturned),
		slog.Int64("bytes_returned", state.BytesReturned),
		slog.Bool("exhausted", state.Exhausted),
		slog.Bool("truncated", rs.Truncated),
		slog.Int64("duration_ms", rs.DurationMs))
	return out, nil
}

// CloseCursor stops the cursor's statement when its result was not read to the
// end (see connection.Session.CloseCursor). An unknown or foreign cursor is a
// no-op for a browser and an unconfirmed stop for an agent action with a
// nonempty cursor id. A cursor under a grant
// returns a cleanup error if the target did not stop normally, also when the end
// of its session closed the cursor first.
func (r *LocalRuntime) CloseCursor(ctx context.Context, scope Scope, id SessionID, cursorID CursorID) error {
	record, owned := r.ownedCursor(scope, id, cursorID)
	if !owned {
		if scope.GrantID != "" && cursorID != "" {
			return ErrStopUnconfirmed
		}
		return nil
	}
	removed, err := r.releaseCursor(record)
	if err == nil && scope.GrantID != "" {
		// The end of the session can close the cursor first and get the outcome.
		err = record.Cursor.StopErr()
	}
	if err != nil {
		// The cursor is gone either way, so the caller has nothing to retry.
		r.logger.WarnContext(ctx, "query cursor closed with an error",
			slog.String("session_id", record.ParentSession.ID),
			slog.String("query_cursor_id", record.ID),
			slog.Bool("stop_unconfirmed", errors.Is(err, connection.ErrStopUnconfirmed)))
		if scope.GrantID != "" {
			return mapError(err, opCancel)
		}
	}
	r.logger.DebugContext(ctx, "query cursor closed",
		slog.String("session_id", string(id)),
		slog.String("query_cursor_id", record.ID),
		slog.Bool("removed", removed))
	return nil
}

// Execute implements [Queries]. It refuses structured DDL with
// ErrDDLRequiresApply.
func (r *LocalRuntime) Execute(ctx context.Context, scope Scope, req ExecuteRequest) (ExecuteResult, error) {
	if req.DDL != nil {
		return ExecuteResult{}, ErrDDLRequiresApply
	}
	sess, err := r.session(scope, req.SessionID)
	if err != nil {
		return ExecuteResult{}, mapError(err, opExecute)
	}
	start := time.Now()
	opts := scanOptions(req.Limits.MaxRows, req.Limits)

	rs, status, err := r.run(ctx, sess, func(ctx context.Context) (*result.ResultSet, error) {
		switch {
		case req.Explain != nil:
			return sess.ExecuteExplainPlan(ctx, *req.Explain, opts)
		case req.ReturnsRows:
			return sess.QueryWithOptions(ctx, req.SQL, opts, req.Args...)
		default:
			return sess.ExecuteWithOptions(ctx, req.SQL, opts, req.Args...)
		}
	})
	if err != nil {
		return ExecuteResult{}, r.failed(ctx, sess, opExecute, err)
	}
	rs.DurationMs = time.Since(start).Milliseconds()
	return ExecuteResult{Result: rs, Transaction: status}, nil
}

// Cancel interrupts the statement or cursor fetch running on the session. When the driver
// cancels only the running statement, the session and any open transaction
// survive, the interrupted call fails as cancelled, and cancelling an idle
// session is a no-op, also when the statement finished just before the cancel
// arrived. A driver without that capability cannot stop a statement without
// losing the connection, so its session is discarded and closes in the
// background, and the interrupted call returns without waiting for it, unless it is only waiting
// for a cursor to end. That wait ends for every driver without losing anything.
// Cancelling an unknown or foreign session is a no-op.
func (r *LocalRuntime) Cancel(ctx context.Context, scope Scope, id SessionID) error {
	sess, err := r.session(scope, id)
	if err != nil {
		if isSessionNotFound(err) {
			return nil
		}
		return mapError(err, opCancel)
	}
	if !sess.CancelsStatements() {
		if sess.CancelWait() {
			r.logger.DebugContext(ctx, "wait for a cursor canceled", slog.String("session_id", sess.ID))
			return nil
		}
		if !sess.Busy() {
			return nil
		}
		r.logger.InfoContext(ctx, "statement cancel unsupported by driver, closing session",
			slog.String("session_id", sess.ID),
			slog.String("driver", sess.Driver))
		r.manager.RemoveInBackground(sess.ID)
		return nil
	}
	running := sess.CancelStatement()
	r.logger.DebugContext(ctx, "statement cancel requested",
		slog.String("session_id", sess.ID),
		slog.Bool("statement_running", running))
	return nil
}

// Stream writes the statement's full result to w in req.Format. It runs as
// one statement on the session (see connection.Session.Stream): other
// statements on the session wait until it finishes, Cancel stops it, and in
// manual commit mode it reads inside the open transaction. A slow writer
// therefore holds the session; background exports open a private (Ephemeral)
// session so they never block the user's. Callers must classify req.SQL as a
// single read statement beforehand.
func (r *LocalRuntime) Stream(ctx context.Context, scope Scope, id SessionID, req StreamRequest, w io.Writer) (resultstream.StreamResult, error) {
	sess, err := r.session(scope, id)
	if err != nil {
		return resultstream.StreamResult{}, mapError(err, opStream)
	}
	touch := func() { r.manager.Get(sess.ID) }
	touch()

	var res resultstream.StreamResult
	err = sess.Stream(ctx, req.SQL, func(ctx context.Context, driver engine.Driver) error {
		var streamErr error
		res, streamErr = resultstream.Stream(ctx, driver, w, resultstream.StreamOptions{
			Format:   req.Format,
			SQL:      req.SQL,
			MaxBytes: req.Limits.MaxBytes,
			OnProgress: func(rows, bytes int64) {
				touch()
				if req.OnProgress != nil {
					req.OnProgress(rows, bytes)
				}
			},
		})
		return streamErr
	})
	if err == nil {
		// A driver may stop a statement without its context being done, so the
		// stream can reach the end of the rows that were already sent.
		err = ctx.Err()
	}
	return res, mapError(err, opStream)
}
