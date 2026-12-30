package connection

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/ddl"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

// ErrQueryCursorsUnsupported reports that the target's driver cannot stream a
// query through a cursor.
var ErrQueryCursorsUnsupported = errors.New("driver does not support query cursors")

// TxMode is a Session's transaction mode: statements commit immediately
// (auto) or accumulate in an open transaction until explicitly committed or
// rolled back (manual).
type TxMode string

// The transaction modes of a Session. A new database session starts in
// TxModeAuto.
const (
	TxModeAuto   TxMode = "auto"
	TxModeManual TxMode = "manual"
)

// ErrTransactionOpen is returned by SetTransactionMode when switching from
// manual to auto while a transaction is still open; the caller must commit
// or roll back first.
var ErrTransactionOpen = errors.New("connection: cannot switch to auto-commit while a transaction is open")

// TransactionStatus is a read-only snapshot of a Session's transaction state.
type TransactionStatus struct {
	Mode              TxMode
	Open              bool
	PendingStatements int
	// Statements is a short human-readable label per statement run since the
	// last commit/rollback, in execution order. In-memory only — never
	// persisted or logged, since it may echo user-authored SQL.
	Statements []string
	// CancelDiscardsChanges reports whether cancelling a statement can roll
	// back uncommitted changes.
	CancelDiscardsChanges bool
}

// entropySource is a package-level entropy source for ULID generation.
var (
	entropyMu     sync.Mutex
	entropySource = rand.New(rand.NewSource(time.Now().UnixNano()))
)

// newULID generates a new ULID string in a thread-safe manner.
func newULID() string {
	entropyMu.Lock()
	defer entropyMu.Unlock()
	return ulid.MustNew(ulid.Timestamp(time.Now()), entropySource).String()
}

// Session is a database session: an open link to a target database.
type Session struct {
	ID                string // ULID
	AccountID         string
	ConnectionID      string
	OrgID             string
	WorkspaceID       string
	GrantID           string
	Driver            string // registered name of the engine the session was opened with
	readOnly          bool   // fixed at open, independent of GrantID
	agentAutoCommit   bool
	agentNative       bool
	analyze           bool
	private           bool                         // not reachable through the (account, connection) pool key
	Conn              engine.Driver                // open connection
	teardown          func()                       // released after Conn.Close(); nil when nothing to tear down
	tunnelHealth      atomic.Pointer[func() *bool] // SSH tunnel health probe; unset when the session has no tunnel; lock-free so listing never waits on a running statement
	mu                sync.Mutex                   // serializes Query/Execute on this session
	lastUsed          atomic.Int64                 // unix nanoseconds; touched by session methods and, under the manager lock, by Get
	txMode            TxMode
	pendingStatements []string
	agentEnded        func(rollback, unknown bool, reason string)
	autoRollback      bool
	uncertain         bool
	agentPending      int
	// uncommitted reports that the open transaction can hold changes. It is
	// maintained only for drivers that need a warning before cancellation.
	uncommitted  bool
	savepointSeq int
	// cursorsMu guards cursors separately from mu, so that a cursor can be
	// closed while another statement runs.
	cursorsMu sync.Mutex
	cursors   map[string]*QueryCursorHandle
	// runningMu guards running separately from mu, which is held for the
	// whole statement, so CancelStatement can reach a statement in flight.
	// Cursor fetches do not hold mu, so several calls can be in flight.
	runningMu sync.Mutex
	running   map[*statement]struct{}
	// inFlight is the size of running, readable without runningMu so that the
	// idle reaper never waits for a session.
	inFlight atomic.Int64
	// ending is set, under runningMu, when the session starts to close. No
	// statement starts after that.
	ending atomic.Bool
	// closing is closed together with ending. It is nil until a call needs it, and
	// is guarded by runningMu.
	closing chan struct{}
	// calls counts the running Detached calls, also abandoned ones.
	calls sync.WaitGroup
	// abandonedPanic is the panic of a call that nobody waited for any more.
	abandonedPanic atomic.Pointer[any]
}

// SessionMetadata labels a session with the owner and engine it is opened for.
type SessionMetadata struct {
	OrgID       string
	WorkspaceID string
	Driver      string
}

// ErrStatementCanceled is the cause recorded when CancelStatement interrupts
// a running statement. It wraps context.Canceled so callers treat it like a
// cancelled request.
var ErrStatementCanceled = fmt.Errorf("statement canceled: %w", context.Canceled)

// ErrStopUnconfirmed marks the error of an interrupted statement that the
// target is not known to have stopped.
var ErrStopUnconfirmed = errors.New("statement stop not confirmed by the target")

// ErrSessionClosed is returned for work that waited for its session while the
// session was closed. The work did not start.
var ErrSessionClosed = errors.New("connection: the database session was closed")

// recoveryTimeout bounds savepoints, savepoint recovery, rollback after a failed
// statement, and the teardown of an explain. Recovery runs detached from the
// statement's context because a cancelled statement is the common reason
// recovery is needed.
const recoveryTimeout = 10 * time.Second

// CancelsStatements reports whether the session's driver interrupts only the
// running statement when its context is done (cancel.StatementCanceler).
// Without it, a cancelled statement leaves the session in an unknown state.
func (s *Session) CancelsStatements() bool {
	_, ok := s.Conn.(cancel.StatementCanceler)
	return ok
}

// CancelStatement interrupts every statement and cursor fetch the session is
// running, ends every wait for a cursor, and reports whether there was one. A cursor that is not being read
// is left alone. It never waits for the session lock.
func (s *Session) CancelStatement() bool {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	for st := range s.running {
		st.cancel(ErrStatementCanceled)
	}
	return len(s.running) > 0
}

// InterruptedError is the error of a statement that was interrupted in a
// transaction that was open before the statement started. A statement that
// opened its transaction itself has nothing else to lose.
type InterruptedError struct {
	Err error
	// TransactionEnded reports that the transaction did not survive.
	TransactionEnded bool
}

func (e *InterruptedError) Error() string { return e.Err.Error() }

// Unwrap returns the error of the statement.
func (e *InterruptedError) Unwrap() error { return e.Err }

// interruptedInTransaction marks err as an [InterruptedError] when the
// statement was interrupted. Must be called with s.mu held, after recovery.
func interruptedInTransaction(ctx context.Context, controller transaction.Controller, err error) error {
	if err == nil || ctx.Err() == nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &InterruptedError{Err: err, TransactionEnded: !controller.InTransaction()}
}

// noteChanges records whether the open transaction can hold changes after a
// statement of the given kind succeeded. Must be called with s.mu held.
func (s *Session) noteChanges(kind classifier.Kind) {
	switch _, commits := s.Conn.(transaction.DDLCommitter); {
	case kind == classifier.KindDQL:
	case kind == classifier.KindDDL && commits:
		s.uncommitted = false
	default:
		s.uncommitted = true
	}
}

func (s *Session) kindOf(sql string) classifier.Kind {
	c, ok := s.Conn.(classifier.Classifier)
	if !ok {
		return classifier.KindUnknown
	}
	classified, err := c.Classify(context.Background(), classifier.Request{SQL: sql})
	if err != nil {
		return classifier.KindUnknown
	}
	return classified.Kind
}

// transactionEnded forgets what the transaction held. Must be called with s.mu
// held.
func (s *Session) transactionEnded() {
	s.pendingStatements = nil
	s.agentPending = 0
	s.uncommitted = false
}

// Ended reports whether the session is closed or starts to close.
func (s *Session) Ended() bool { return s.ending.Load() }

// Busy reports whether a statement or fetch is running.
func (s *Session) Busy() bool { return s.inFlight.Load() > 0 }

// CancelWait ends the wait of a statement, commit or rollback for an open
// cursor, and reports whether there was one. The waiting call fails with
// ErrNotStarted. Unlike CancelStatement it is safe for a driver that cannot
// interrupt a statement, because nothing is interrupted.
func (s *Session) CancelWait() bool {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	waited := false
	for st := range s.running {
		if st.waiting {
			st.cancel(ErrStatementCanceled)
			waited = true
		}
	}
	return waited
}

// statement is one statement on the target, from before it starts until its
// result has been read.
type statement struct {
	ctx     context.Context // done when the statement is interrupted
	cancel  context.CancelCauseFunc
	stmtCtx context.Context // what the driver runs the statement under
	release func() bool
	// waiting marks a wait for a cursor to end, which is not a statement on the
	// target. It has only ctx and cancel.
	waiting bool
}

// newStatement prepares a statement that is interrupted when ctx is done. Must
// be called with s.mu held, after any transaction the statement runs in has
// begun.
func (s *Session) newStatement(ctx context.Context) *statement {
	st := &statement{}
	st.ctx, st.cancel = context.WithCancelCause(ctx)
	st.stmtCtx, st.release = st.ctx, func() bool { return false }
	if canceler, ok := s.Conn.(cancel.StatementCanceler); ok {
		st.stmtCtx, st.release = canceler.StatementContext(st.ctx)
	}
	return st
}

// end releases the statement. An error of an interrupted statement gains the
// cause of the interrupt and, when the target did not confirm that it
// stopped, ErrStopUnconfirmed. Must be called once, after the rows are closed.
func (st *statement) end(err error) error {
	stopped := st.release()
	cause := context.Cause(st.ctx)
	st.cancel(nil)
	if err == nil || cause == nil {
		return err
	}
	if !errors.Is(err, cause) {
		err = fmt.Errorf("%w: %w", cause, err)
	}
	if !stopped {
		err = fmt.Errorf("%w: %w", ErrStopUnconfirmed, err)
	}
	return err
}

// track lets CancelStatement reach st until the returned function is called.
// The session counts as busy until then.
func (s *Session) track(st *statement) (untrack func()) {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	if s.running == nil {
		s.running = make(map[*statement]struct{})
	}
	s.running[st] = struct{}{}
	s.inFlight.Add(1)
	if s.ending.Load() {
		st.cancel(ErrStatementCanceled)
	}
	return func() {
		s.runningMu.Lock()
		defer s.runningMu.Unlock()
		delete(s.running, st)
		// A statement can run for longer than the idle timeout, which starts
		// again when it ends.
		s.touch()
		s.inFlight.Add(-1)
	}
}

// beginStatement starts a statement that ends within one call. finish must be
// called with the statement's error once the statement is done. Must be called
// like newStatement.
func (s *Session) beginStatement(ctx context.Context) (context.Context, func(error) error) {
	st := s.newStatement(ctx)
	untrack := s.track(st)
	return st.stmtCtx, func(err error) error {
		untrack()
		return st.end(err)
	}
}

func (s *Session) readOnlyQueries() (engine.ReadOnlyQueries, error) {
	driver, ok := s.Conn.(engine.ReadOnlyDriver)
	if !ok {
		return nil, engine.ErrReadOnlyUnsupported
	}
	return driver.ReadOnly()
}

func (s *Session) runInTransaction(ctx context.Context, description string, managed bool, statement func(ctx context.Context) error) error {
	return s.runStatement(ctx, description, managed, nil, statement)
}

func (s *Session) runBuffered(ctx context.Context, statement func(context.Context) error) error {
	stmtCtx, finish := s.beginStatement(ctx)
	err := finish(statement(stmtCtx))
	if s.agentAutoCommit || s.agentEnded != nil && s.readOnly {
		cleanup, cancel := recoveryContext(ctx)
		defer cancel()
		if s.checkReusable(cleanup) != nil {
			return ErrAgentUncertain
		}
	}
	return err
}

func (s *Session) checkReusable(ctx context.Context) error {
	if s.agentAutoCommit {
		return s.Conn.(transaction.AutoCommitSession).CheckAutoCommit(ctx)
	}
	return s.Conn.(transaction.ReadOnlySession).ReleaseLocks(ctx)
}

// runStatement refuses a read-only session unless the statement uses the
// driver's protected runner, which owns its transaction. Otherwise it
// lazily begins a transaction on the first statement after
// a switch to manual commit mode (or after the last commit/rollback), wraps the
// statement in a savepoint when the driver supports one, and records
// description in pendingStatements. Must be called with s.mu held.
//
// description is a short human-readable label for the statement (the SQL
// text itself, or a DDL request's Summary()), shown to the user as the list
// of statements pending commit/rollback. It is kept in memory only.
//
// With managed false the statement receives a context derived through
// beginStatement. A cursor passes true and manages its own statement, which
// must outlive this call.
//
// In manual commit mode every cursor still open on this session is stopped
// first: an unexhausted cursor pins the transaction's single physical
// connection, so a following statement on that same transaction would contend
// with it or fail. What a stopped SELECT changed through a function is undone.
// Callers must expect an open cursor to die when another statement runs in
// manual commit mode, the same way cursors die on commit/rollback.
func (s *Session) runStatement(ctx context.Context, description string, managed bool, protected engine.ReadOnlyQueries, statement func(ctx context.Context) error) error {
	if s.readOnly && protected == nil {
		return engine.ErrReadOnlyUnsupported
	}
	// The session or the request may have ended while it waited for the session
	// lock.
	if s.ending.Load() {
		return ErrSessionClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	run := func() error {
		if managed {
			return statement(ctx)
		}
		return s.runBuffered(ctx, statement)
	}
	controller, ok := s.Conn.(transaction.Controller)
	// A driver without transaction support behaves in manual commit mode like in
	// auto-commit mode.
	if s.txMode != TxModeManual || !ok {
		if !start(ctx, false) {
			return ErrNotStarted
		}
		return run()
	}
	if err := s.closeCursorsLocked(ctx, ErrStoppedByStatement); err != nil {
		return err
	}
	wasOpen := controller.InTransaction()
	if !start(ctx, wasOpen) {
		return ErrNotStarted
	}
	if !wasOpen {
		// A transaction in manual commit mode is meant to outlive the request that
		// opens it — later statements arrive on separate HTTP requests until the
		// user commits or rolls back. database/sql ties a BeginTx-created
		// transaction's lifetime to the context passed here, silently rolling
		// it back once that context is done; detach it from the triggering
		// request's cancellation the same way query cursors are.
		if err := controller.BeginTx(context.WithoutCancel(ctx)); err != nil {
			return s.protectionError(err)
		}
	}
	savepoints, hasSavepoints := s.Conn.(transaction.SavepointController)
	var savepoint string
	if hasSavepoints {
		var err error
		if savepoint, err = s.setSavepoint(ctx, savepoints); err != nil {
			return s.protectionError(err)
		}
	}
	err := run()
	if s.agentEnded == nil {
		s.pendingStatements = append(s.pendingStatements, description)
	} else if err == nil {
		s.agentPending++
	}
	if err == nil {
		if _, canMiss := s.Conn.(cancel.WaitingStatementCancelRisk); !s.CancelsStatements() || canMiss {
			s.noteChanges(s.kindOf(description))
		}
		return nil
	}
	if hasSavepoints {
		s.recoverToSavepoint(ctx, savepoint)
		if s.GrantID != "" && s.autoRollback {
			if s.uncertain {
				return ErrAgentUncertain
			}
			return fmt.Errorf("%w: %w", ErrAgentRolledBack, err)
		}
	} else {
		rctx, cancelRecovery := recoveryContext(ctx)
		_ = controller.Rollback(rctx)
		cancelRecovery()
		s.transactionEnded()
	}
	if wasOpen {
		err = interruptedInTransaction(ctx, controller, err)
	}
	return err
}

func (s *Session) protectionError(err error) error {
	if _, checked := s.Conn.(transaction.ManualCommitSession); checked && s.agentEnded != nil && s.txMode == TxModeManual {
		return ErrAgentUncertain
	}
	if s.GrantID != "" {
		return errors.Join(engine.ErrStatementProtection, err)
	}
	return err
}

// setSavepoint sets a new savepoint and returns its name. Interrupting it could
// abort the transaction or lose its connection with nothing to recover to, so it
// does not end with ctx.
func (s *Session) setSavepoint(ctx context.Context, savepoints transaction.SavepointController) (string, error) {
	s.savepointSeq++
	name := transaction.NewSavepointName(s.savepointSeq)
	sctx, cancelSavepoint := recoveryContext(ctx)
	defer cancelSavepoint()
	return name, savepoints.Savepoint(sctx, name)
}

func recoveryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), recoveryTimeout)
}

// recoverToSavepoint undoes a failed statement inside the open transaction, if
// there still is one. Must be called with s.mu held.
func (s *Session) recoverToSavepoint(ctx context.Context, name string) {
	savepoints, ok := s.Conn.(transaction.SavepointController)
	if !ok || !savepoints.InTransaction() {
		return
	}
	rctx, cancelRecovery := recoveryContext(ctx)
	defer cancelRecovery()
	if err := savepoints.RollbackToSavepoint(rctx, name); err != nil {
		// The savepoint recovery itself failed — typically because the
		// connection died underneath it, or the engine already rolled the
		// whole transaction back — so there is no partial state left worth
		// preserving. Fully discard the transaction client-side the same
		// way Commit/Rollback already do on driver error, or the session
		// would keep reporting Open=true with no working recovery path.
		rollbackErr := savepoints.Rollback(rctx)
		if s.GrantID != "" {
			// Sessions under a grant admit no transaction commands, so a
			// transaction that has already ended was rolled back.
			s.autoRollback, s.uncertain = true, rollbackErr != nil && !errors.Is(rollbackErr, transaction.ErrAlreadyEnded)
		}
		s.transactionEnded()
	}
}

// SetTransactionMode switches between auto-commit and manual commit mode.
// Read-only and agent auto-commit sessions refuse manual commit mode.
// Switching to auto while a transaction is open returns ErrTransactionOpen;
// the caller must commit or roll back first.
func (s *Session) SetTransactionMode(ctx context.Context, mode TxMode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if (s.readOnly || s.agentAutoCommit) && mode == TxModeManual {
		return engine.ErrReadOnlyUnsupported
	}
	if mode == TxModeAuto {
		if controller, ok := s.Conn.(transaction.Controller); ok && controller.InTransaction() {
			return ErrTransactionOpen
		}
	}
	s.txMode = mode
	s.touch()
	return nil
}

// CommitTransaction commits the open transaction. It stops any open cursor
// first, which undoes only the cursor's own statement: the cursor pins the
// transaction's connection. When ctx ends before the commit starts, it returns
// ErrNotStarted and leaves the transaction open.
func (s *Session) CommitTransaction(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ending.Load() {
		return ErrSessionClosed
	}
	controller, ok := s.Conn.(transaction.Controller)
	if !ok || !controller.InTransaction() {
		return transaction.ErrNoOpenTransaction
	}
	if err := notStarted(ctx); err != nil {
		return err
	}
	if err := s.closeCursorsLocked(ctx, ErrStoppedByCommit); err != nil {
		return err
	}
	err := controller.Commit(ctx)
	// database/sql consumes a *sql.Tx on Commit/Rollback regardless of outcome
	// (see Tx.Commit godoc) — every engine mirrors that by unsetting its own
	// transaction even on error, so the driver already considers the transaction
	// gone. Clear local bookkeeping to match, or a commit that fails because the
	// connection died leaves the session reporting a stale pending-statement count
	// with no way to commit or roll back it away.
	s.transactionEnded()
	s.touch()
	return err
}

// RollbackTransaction rolls back the open transaction, closing any open
// cursors first. When ctx ends before the rollback starts, it returns
// ErrNotStarted and leaves the transaction open.
func (s *Session) RollbackTransaction(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ending.Load() {
		return ErrSessionClosed
	}
	controller, ok := s.Conn.(transaction.Controller)
	if !ok {
		return transaction.ErrNoOpenTransaction
	}
	if err := notStarted(ctx); err != nil {
		return err
	}
	if err := s.discardCursorsLocked(ctx); err != nil {
		return err
	}
	err := controller.Rollback(ctx)
	// See the matching comment in CommitTransaction: the driver's own tx
	// state is gone after this call regardless of error, so local bookkeeping
	// must follow rather than leave a stale open/pending status behind.
	s.transactionEnded()
	s.touch()
	return err
}

// TransactionStatus reports the session's current transaction mode, whether
// a transaction is open, and how many statements have run since the last
// commit/rollback.
func (s *Session) TransactionStatus() TransactionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	open := false
	if controller, ok := s.Conn.(transaction.Controller); ok {
		open = controller.InTransaction()
	}
	mode := s.txMode
	if mode == "" {
		mode = TxModeAuto
	}
	statements := append([]string(nil), s.pendingStatements...)
	return TransactionStatus{
		Mode:              mode,
		Open:              open,
		PendingStatements: len(statements) + s.agentPending,
		Statements:        statements,

		CancelDiscardsChanges: open && s.uncommitted,
	}
}

// Query executes a query on the session, serialized via the session mutex.
func (s *Session) Query(ctx context.Context, sql string, args ...any) (*result.ResultSet, error) {
	if s.readOnly {
		return s.QueryWithOptions(ctx, sql, cursor.ScanOptions{}, args...)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touch()
	var rs *result.ResultSet
	err := s.runInTransaction(ctx, sql, false, func(ctx context.Context) error {
		var innerErr error
		rs, innerErr = s.Conn.Query(ctx, sql, args...)
		return innerErr
	})
	return rs, err
}

// QueryWithOptions runs a read query like Query and applies the row and cell
// limits in opts when the driver supports them. Other drivers return the full
// result. A read-only query requires engine protection outside any manual transaction.
func (s *Session) QueryWithOptions(ctx context.Context, sql string, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touch()
	var rs *result.ResultSet
	var protected engine.ReadOnlyQueries
	if s.readOnly {
		var err error
		protected, err = s.readOnlyQueries()
		if err != nil {
			return nil, err
		}
	}
	err := s.runStatement(ctx, sql, false, protected, func(ctx context.Context) error {
		var innerErr error
		if s.readOnly {
			rs, innerErr = protected.QueryWithOptions(ctx, sql, opts, args...)
		} else if driver, ok := s.Conn.(cursor.ResultLimitDriver); ok {
			rs, innerErr = driver.QueryWithOptions(ctx, sql, opts, args...)
		} else {
			rs, innerErr = s.Conn.Query(ctx, sql, args...)
		}
		return innerErr
	})
	return rs, err
}

// QueryPlainPlan runs a protected estimate on a read-only session. It never
// submits a query through the editor plan or ordinary read paths.
func (s *Session) QueryPlainPlan(ctx context.Context, query string, opts cursor.ScanOptions) (*result.ResultSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touch()
	planner, ok := s.Conn.(engine.ReadOnlyPlanner)
	if !s.readOnly || !ok {
		return nil, engine.ErrReadOnlyUnsupported
	}
	protected, err := planner.ReadOnly()
	if err != nil {
		return nil, err
	}
	var rs *result.ResultSet
	err = s.runStatement(ctx, "estimated plan", false, protected, func(ctx context.Context) error {
		var inner error
		rs, inner = planner.QueryPlainPlan(ctx, query, opts)
		return inner
	})
	if errors.Is(err, engine.ErrPlanStopUnconfirmed) {
		return nil, errors.Join(ErrStopUnconfirmed, err)
	}
	if err != nil {
		return nil, err
	}
	return rs, nil
}

// Stream runs fn as one statement on the session: it holds the session mutex
// for fn's whole duration, so other statements, commit and rollback wait for
// it; it can be stopped by CancelStatement; and in manual commit mode it runs
// inside the session's transaction like Query. description is recorded the same
// way as a Query's SQL.
func (s *Session) Stream(ctx context.Context, description string, fn func(ctx context.Context, driver engine.Driver) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touch()
	return s.runInTransaction(ctx, description, false, func(ctx context.Context) error {
		return fn(ctx, s.Conn)
	})
}

// LoadMetadata runs load as one statement on the session: other statements and the
// end of the session wait for it, and CancelStatement, the end of the session and
// the end of ctx stop it. load may run several catalog queries but must finish each
// before the next, because the driver can put them on one connection. It must not
// change anything, because a read-only session runs it without target enforcement.
// After an interrupt the error is set even if load succeeded.
func (s *Session) LoadMetadata(ctx context.Context, load func(ctx context.Context) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touch()
	if s.ending.Load() {
		return ErrSessionClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !start(ctx, false) {
		return ErrNotStarted
	}
	st := s.newStatement(ctx)
	untrack := s.track(st)
	err := load(st.stmtCtx)
	untrack()
	if err == nil {
		// Some targets answer an interrupted query with a part of its rows.
		err = context.Cause(st.ctx)
	}
	return st.end(err)
}

// RunPinned runs fn with a driver guaranteed to execute every statement fn
// issues on the same physical connection — needed when a sequence of
// statements depends on connection-scoped state set by an earlier statement
// in the sequence (SQL Server's SET SHOWPLAN_XML, Oracle's ALTER SESSION for
// EXPLAIN). Session.Execute/Query pull from the driver's own connection pool
// independently per call and give no such guarantee.
//
// fn must call the pinned driver directly, not the session's own
// Execute/Query methods — RunPinned holds the session mutex for its whole
// duration, and those methods re-lock it.
//
// If a manual transaction is already open, its statements already share
// that transaction's pinned connection, so fn runs directly, after the open
// cursors are closed like for any other statement on it. Otherwise
// RunPinned opens a driver transaction for fn's duration and always rolls
// it back afterward: the pinning exists for session-scoped toggles, not
// data changes, so there is nothing to commit.
func (s *Session) RunPinned(ctx context.Context, fn func(pinned engine.Driver) error) error {
	if s.readOnly {
		return engine.ErrReadOnlyUnsupported
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touch()
	if s.ending.Load() {
		return ErrSessionClosed
	}

	controller, ok := s.Conn.(transaction.Controller)
	if !ok {
		if !start(ctx, false) {
			return ErrNotStarted
		}
		return fn(s.Conn)
	}
	if controller.InTransaction() {
		if err := s.closeCursorsLocked(ctx, ErrStoppedByStatement); err != nil {
			return err
		}
		if !start(ctx, true) {
			return ErrNotStarted
		}
		return interruptedInTransaction(ctx, controller, fn(s.Conn))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !start(ctx, false) {
		return ErrNotStarted
	}
	// A done context would end the transaction before fn has reset what it
	// changed on the connection.
	if err := controller.BeginTx(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	defer func() { _ = controller.Rollback(context.WithoutCancel(ctx)) }()
	return fn(s.Conn)
}

// ExecuteExplainPlan runs plan's Setup, Statement, and Teardown against a
// single pinned connection (see RunPinned) and returns the Statement's
// result set, row-limited the same way QueryWithOptions limits an ordinary
// query. Teardown always runs, even if Setup or Statement fails or ctx is done,
// so a session-scoped explain toggle a driver sets in Setup is never left on
// for later statements on the same connection.
func (s *Session) ExecuteExplainPlan(ctx context.Context, plan explain.Plan, opts cursor.ScanOptions) (*result.ResultSet, error) {
	var rs *result.ResultSet
	err := s.RunPinned(ctx, func(pinned engine.Driver) error {
		recoverTo := s.openExplainSavepoint(ctx, pinned)
		err := s.runExplainPlan(ctx, pinned, plan, opts, &rs)
		if err != nil && recoverTo != nil {
			recoverTo()
		}
		return err
	})
	return rs, err
}

func (s *Session) runExplainPlan(ctx context.Context, pinned engine.Driver, plan explain.Plan, opts cursor.ScanOptions, rs **result.ResultSet) (err error) {
	defer func() {
		rctx, cancelTeardown := recoveryContext(ctx)
		defer cancelTeardown()
		for _, stmt := range plan.Teardown {
			if _, tErr := pinned.Execute(rctx, stmt); err == nil && tErr != nil {
				err = tErr
			}
		}
	}()
	st := s.newStatement(ctx)
	untrack := s.track(st)
	defer func() {
		untrack()
		err = st.end(err)
	}()
	// The driver may detach stmtCtx from cancellation. Check the tracked
	// context before sending each step, even when the last one succeeded.
	for _, stmt := range plan.Setup {
		if cause := context.Cause(st.ctx); cause != nil {
			return cause
		}
		if _, err := pinned.Execute(st.stmtCtx, stmt); err != nil {
			return err
		}
	}
	if cause := context.Cause(st.ctx); cause != nil {
		return cause
	}
	if driver, ok := pinned.(cursor.ResultLimitDriver); ok {
		*rs, err = driver.QueryWithOptions(st.stmtCtx, plan.Statement, opts)
	} else {
		*rs, err = pinned.Query(st.stmtCtx, plan.Statement)
	}
	return err
}

// openExplainSavepoint protects a user's open transaction from a failed or
// cancelled explain: engines such as PostgreSQL abort the whole transaction
// on a statement error. It returns nil when no savepoint applies (no open
// transaction, or no savepoint support); otherwise the returned function rolls
// back to the savepoint on a context detached from the request.
func (s *Session) openExplainSavepoint(ctx context.Context, pinned engine.Driver) func() {
	controller, ok := pinned.(transaction.Controller)
	if !ok || !controller.InTransaction() {
		return nil
	}
	savepoints, ok := pinned.(transaction.SavepointController)
	if !ok {
		return nil
	}
	s.savepointSeq++
	name := transaction.NewSavepointName(s.savepointSeq)
	if err := savepoints.Savepoint(ctx, name); err != nil {
		return nil
	}
	return func() { s.recoverToSavepoint(ctx, name) }
}

// Execute executes a statement on the session, serialized via the session mutex.
func (s *Session) Execute(ctx context.Context, sql string, args ...any) (*result.ResultSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touch()
	var rs *result.ResultSet
	err := s.runInTransaction(ctx, sql, false, func(ctx context.Context) error {
		var innerErr error
		rs, innerErr = s.Conn.Execute(ctx, sql, args...)
		return innerErr
	})
	return rs, err
}

// ExecuteWithOptions runs a statement like Execute and applies the row and cell
// limits in opts when the driver supports them. Other drivers return the full
// result.
func (s *Session) ExecuteWithOptions(ctx context.Context, sql string, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touch()
	var rs *result.ResultSet
	err := s.runInTransaction(ctx, sql, false, func(ctx context.Context) error {
		var innerErr error
		if driver, ok := s.Conn.(cursor.ResultLimitDriver); ok {
			rs, innerErr = driver.ExecuteWithOptions(ctx, sql, opts, args...)
		} else {
			rs, innerErr = s.Conn.Execute(ctx, sql, args...)
		}
		return innerErr
	})
	return rs, err
}

// ReadOnly reports whether the database session requires the engine's read-only protections.
func (s *Session) ReadOnly() bool { return s.readOnly }

// ApplyDDL applies a structured DDL operation while holding the same
// session lock used by queries and executions.
func (s *Session) ApplyDDL(ctx context.Context, request ddl.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touch()
	if s.readOnly {
		return engine.ErrReadOnlyUnsupported
	}
	executor, ok := s.Conn.(ddl.Executor)
	if !ok {
		return ddl.ErrUnsupported
	}
	err := s.runInTransaction(ctx, request.Summary(), false, func(ctx context.Context) error {
		return executor.ApplyDDL(ctx, request)
	})
	if err == nil && s.uncommitted {
		// The summary is not SQL, so it cannot be classified.
		s.noteChanges(classifier.KindDDL)
	}
	return err
}

// Manager maintains in-memory database sessions with TTL reaping.
//
// One manager serves every user, so mu guards only the fields below it and is
// held for map work only. Opening or closing a session, the hooks, and every
// wait for a session run without it: one slow database must not stop the users
// of the others.
type Manager struct {
	idleTimeout time.Duration
	stop        chan struct{}
	stopped     chan struct{}
	closeOnce   sync.Once
	opens       sync.WaitGroup // running attempts, including stopped ones

	mu    sync.RWMutex
	byKey map[string]*Session // key: Owner.key; private sessions are absent
	byID  map[string]*Session // key: session ULID
	// openings holds the callers that are about to get a session, attempts the
	// connects in flight, and attemptByKey the attempts that a caller can join.
	openings     map[*Opening]struct{}
	attempts     map[*attempt]struct{}
	attemptByKey map[string]*attempt
	agents       map[string]*agentSessions // key: connection ID
	// closing holds the sessions that are unlinked, or were never linked, but not
	// closed yet.
	closing           map[*closing]struct{}
	removals          uint64 // see Removals
	closed            bool
	onConnectionEmpty func(string)
	onCloseFailure    func(sessionID, connectionID string, err error)
}

// SetOnConnectionEmpty registers a lifecycle hook invoked after the final
// database session for a connection is closed. The hook always runs without
// m.mu held.
func (m *Manager) SetOnConnectionEmpty(hook func(connectionID string)) {
	m.mu.Lock()
	m.onConnectionEmpty = hook
	m.mu.Unlock()
}

// SetOnCloseFailure registers a hook for a session whose driver or tunnel
// panicked while it was closed. The hook always runs without m.mu held.
func (m *Manager) SetOnCloseFailure(hook func(sessionID, connectionID string, err error)) {
	m.mu.Lock()
	m.onCloseFailure = hook
	m.mu.Unlock()
}

// New creates a new Manager with the given idle timeout and starts the background reaper.
func New(idleTimeout time.Duration) *Manager {
	m := &Manager{
		byKey:        make(map[string]*Session),
		byID:         make(map[string]*Session),
		agents:       make(map[string]*agentSessions),
		openings:     make(map[*Opening]struct{}),
		attempts:     make(map[*attempt]struct{}),
		attemptByKey: make(map[string]*attempt),
		closing:      make(map[*closing]struct{}),
		idleTimeout:  idleTimeout,
		stop:         make(chan struct{}),
		stopped:      make(chan struct{}),
	}
	go m.reap()
	return m
}

// GetOrCreate returns the existing session for (accountID, connID) or creates one using open().
// Returns: (session, created, error) where created=true means a new session was opened.
func (m *Manager) GetOrCreate(accountID, connID string, open func() (engine.Driver, func(), error)) (*Session, bool, error) {
	return m.GetOrCreateWithMetadata(accountID, connID, SessionMetadata{}, open)
}

// GetOrCreateWithMetadata returns an existing session or creates one with
// resource metadata used for workspace-scoped listing and revocation. Use Begin
// when the caller can stop waiting, or reads settings that a revocation may
// change before it opens.
func (m *Manager) GetOrCreateWithMetadata(accountID, connID string, metadata SessionMetadata, open func() (engine.Driver, func(), error)) (*Session, bool, error) {
	opening := m.Begin(Owner{AccountID: accountID, ConnectionID: connID, OrgID: metadata.OrgID, WorkspaceID: metadata.WorkspaceID})
	defer opening.End()
	return opening.Session(context.Background(), metadata.Driver, func(context.Context) (Target, error) {
		d, teardown, err := open()
		return Target{Driver: d, Teardown: teardown}, err
	})
}

func newSession(owner Owner, driver string, target Target) *Session {
	s := &Session{
		ID:              newULID(),
		AccountID:       owner.AccountID,
		ConnectionID:    owner.ConnectionID,
		OrgID:           owner.OrgID,
		WorkspaceID:     owner.WorkspaceID,
		GrantID:         owner.GrantID,
		agentEnded:      owner.AgentEnded,
		agentAutoCommit: owner.AgentAutoCommit,
		agentNative:     owner.AgentNative,
		Driver:          driver,
		private:         owner.Private,
		readOnly:        owner.ReadOnly,
		analyze:         owner.Analyze,
		Conn:            target.Driver,
		teardown:        target.Teardown,
		txMode:          TxModeAuto,
	}
	if target.TunnelHealth != nil {
		s.SetTunnelHealth(target.TunnelHealth)
	}
	s.touch()
	return s
}

func (s *Session) touch() { s.lastUsed.Store(time.Now().UnixNano()) }

func (s *Session) lastUsedAt() time.Time { return time.Unix(0, s.lastUsed.Load()) }

// SessionRef is a lightweight summary of an active session.
type SessionRef struct {
	GrantID      string
	SessionID    string
	AccountID    string
	ConnectionID string
	OrgID        string
	WorkspaceID  string
	Driver       string
	LastUsedAt   time.Time
	// TunnelHealthy is nil when the session has no SSH tunnel; otherwise it
	// points to the tunnel's current health.
	TunnelHealthy *bool
}

// SetTunnelHealth registers a probe for this session's SSH tunnel health.
// fn returns nil when there is no tunnel. It must not block, because sessions
// are listed under the manager lock.
func (s *Session) SetTunnelHealth(fn func() *bool) {
	s.tunnelHealth.Store(&fn)
}

// TunnelHealthy reports the SSH tunnel's health, or nil when the session has
// no tunnel.
func (s *Session) TunnelHealthy() *bool {
	fn := s.tunnelHealth.Load()
	if fn == nil {
		return nil
	}
	return (*fn)()
}

// AllForAccount returns a SessionRef for every active session owned by accountID.
// Private sessions are internal to their opener and are not listed.
// It does not update lastUsed; use Get to both fetch and refresh a session.
func (m *Manager) AllForAccount(accountID string) []SessionRef {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var refs []SessionRef
	for _, sess := range m.byID {
		if sess.AccountID == accountID && !sess.private {
			refs = append(refs, sess.ref())
		}
	}
	return refs
}

// ref builds a SessionRef snapshot. It takes no session lock.
func (s *Session) ref() SessionRef {
	tunnelHealthy := s.TunnelHealthy()
	return SessionRef{
		SessionID:     s.ID,
		GrantID:       s.GrantID,
		AccountID:     s.AccountID,
		ConnectionID:  s.ConnectionID,
		OrgID:         s.OrgID,
		WorkspaceID:   s.WorkspaceID,
		Driver:        s.Driver,
		LastUsedAt:    s.lastUsedAt(),
		TunnelHealthy: tunnelHealthy,
	}
}

// AllForWorkspace returns active sessions known to belong to workspaceID.
func (m *Manager) AllForWorkspace(workspaceID string) []SessionRef {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var refs []SessionRef
	for _, sess := range m.byID {
		if sess.WorkspaceID == workspaceID && (!sess.private || sess.agentEnded != nil) {
			refs = append(refs, sess.ref())
		}
	}
	return refs
}

// Get fetches a session by its ID. Returns (session, true) if found, (nil, false) otherwise.
func (m *Manager) Get(sessionID string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	sess, ok := m.byID[sessionID]
	if !ok {
		return nil, false
	}
	sess.touch()
	return sess, true
}
