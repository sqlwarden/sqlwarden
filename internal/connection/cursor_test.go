package connection

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
)

// cancelableCursorDriver opens cursors whose pages block, while block is set,
// until the statement is interrupted.
type cancelableCursorDriver struct {
	mockTxDriver
	block        atomic.Bool
	unconfirmed  bool
	started      chan struct{}
	released     atomic.Int32
	rolledBackTo []string

	// kind is what the engine classifies every statement as.
	kind classifier.Kind
	// abortsTx makes an interrupted statement abort the transaction, which then
	// refuses savepoints until it is rolled back to one.
	abortsTx bool

	mu      sync.Mutex // cursors close concurrently
	aborted bool
	// gentle has an entry for each interrupted cursor: whether the driver was
	// asked to keep the connection.
	gentle []bool
	// drain, when set, blocks closing a cursor that is not interrupted.
	drain chan struct{}
	// interrupted has an entry for each closed cursor: whether its statement
	// was interrupted by then.
	interrupted []bool
}

func (d *cancelableCursorDriver) Classify(context.Context, classifier.Request) (classifier.Result, error) {
	return classifier.Result{Kind: d.kind}, nil
}

func (d *cancelableCursorDriver) Savepoint(ctx context.Context, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.aborted {
		return errors.New("current transaction is aborted")
	}
	return d.mockTxDriver.Savepoint(ctx, name)
}

func (d *cancelableCursorDriver) RollbackToSavepoint(ctx context.Context, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rolledBackTo = append(d.rolledBackTo, name)
	d.aborted = false
	return d.mockTxDriver.RollbackToSavepoint(ctx, name)
}

var (
	_ cancel.StatementCanceler = (*cancelableCursorDriver)(nil)
	_ cursor.QueryCursorDriver = (*cancelableCursorDriver)(nil)
)

func (d *cancelableCursorDriver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	return ctx, func() bool {
		d.released.Add(1)
		return !d.unconfirmed
	}
}

func (d *cancelableCursorDriver) StartQuery(ctx context.Context, _ cursor.QueryRequest) (cursor.QueryCursor, error) {
	return &cancelableCursor{driver: d, stmtCtx: ctx}, nil
}

type cancelableCursor struct {
	mockQueryCursor
	driver  *cancelableCursorDriver
	stmtCtx context.Context
}

func (c *cancelableCursor) Fetch(ctx context.Context, opts cursor.ScanOptions) (*result.ResultSet, cursor.QueryCursorState, error) {
	if c.driver.block.Load() {
		c.driver.started <- struct{}{}
		<-c.stmtCtx.Done()
		return nil, cursor.QueryCursorState{Exhausted: true}, errors.New("canceling statement due to user request")
	}
	return c.mockQueryCursor.Fetch(ctx, opts)
}

func (c *cancelableCursor) Close() error {
	interrupted := c.stmtCtx.Err() != nil
	if !interrupted && c.driver.drain != nil {
		<-c.driver.drain
	}
	c.driver.mu.Lock()
	defer c.driver.mu.Unlock()
	c.driver.interrupted = append(c.driver.interrupted, interrupted)
	if interrupted {
		_, gentle := cancel.Gentle(c.stmtCtx)
		c.driver.gentle = append(c.driver.gentle, gentle)
	}
	c.driver.aborted = c.driver.aborted || interrupted && c.driver.abortsTx
	return c.mockQueryCursor.Close()
}

func newCursorSession(t *testing.T, mode TxMode) (*Session, *cancelableCursorDriver) {
	t.Helper()
	d := &cancelableCursorDriver{started: make(chan struct{}, 1), kind: classifier.KindDQL}
	s := &Session{ID: "s1", AccountID: "a1", ConnectionID: "c1", Conn: d}
	if err := s.SetTransactionMode(context.Background(), mode); err != nil {
		t.Fatal(err)
	}
	return s, d
}

var onePage = cursor.ScanOptions{MaxRows: 1}

func openCursor(ctx context.Context, t *testing.T, s *Session) *QueryCursorHandle {
	t.Helper()
	handle, page, err := s.StartQueryCursor(ctx, "SELECT 1", onePage)
	if err != nil || handle == nil || len(page.Result.Rows) != 1 {
		t.Fatalf("StartQueryCursor() = %v, %+v, %v", handle, page, err)
	}
	return handle
}

// blockedFetch starts a fetch that ends only when it is interrupted.
func blockedFetch(ctx context.Context, t *testing.T, d *cancelableCursorDriver, handle *QueryCursorHandle) <-chan error {
	t.Helper()
	d.block.Store(true)
	done := make(chan error, 1)
	go func() {
		_, _, err := handle.Fetch(ctx, onePage)
		done <- err
	}()
	select {
	case <-d.started:
	case <-time.After(5 * time.Second):
		t.Fatal("fetch did not start")
	}
	d.block.Store(false)
	return done
}

func TestCursorOutlivesTheRequestsThatReadIt(t *testing.T) {
	s, d := newCursorSession(t, TxModeAuto)
	opening, endOpening := context.WithCancel(context.Background())
	handle := openCursor(opening, t, s)
	endOpening()

	fetching, endFetching := context.WithCancel(context.Background())
	if _, _, err := handle.Fetch(fetching, onePage); err != nil {
		t.Fatalf("Fetch after the opening request ended: %v", err)
	}
	endFetching()
	if _, _, err := handle.Fetch(fetching, onePage); !errors.Is(err, context.Canceled) {
		t.Fatalf("Fetch for an ended request = %v, want context.Canceled", err)
	}
	if s.CancelStatement() {
		t.Fatal("an idle cursor must not count as a running statement")
	}
	if _, _, err := handle.Fetch(context.Background(), onePage); err != nil {
		t.Fatalf("Fetch after requests ended and an idle cancel: %v", err)
	}

	if err := s.CloseCursor(handle.ID); err != nil {
		t.Fatal(err)
	}
	if !handle.Ended() || d.released.Load() != 1 {
		t.Fatalf("ended = %v, releases = %d, want the statement released once", handle.Ended(), d.released.Load())
	}
}

func TestInterruptedFetchEndsTheCursor(t *testing.T) {
	for _, unconfirmed := range []bool{false, true} {
		s, d := newCursorSession(t, TxModeAuto)
		d.unconfirmed = unconfirmed
		handle := openCursor(context.Background(), t, s)
		done := blockedFetch(context.Background(), t, d, handle)
		if !s.CancelStatement() {
			t.Fatal("CancelStatement must reach a running fetch")
		}
		err := awaitErr(t, done)
		if !errors.Is(err, ErrStatementCanceled) || errors.Is(err, ErrStopUnconfirmed) != unconfirmed {
			t.Fatalf("interrupted fetch = %v, want ErrStatementCanceled, unconfirmed = %v", err, unconfirmed)
		}
		if _, _, err := handle.Fetch(context.Background(), onePage); !errors.Is(err, cursor.ErrCursorClosed) {
			t.Fatalf("Fetch after an interrupt = %v, want ErrCursorClosed", err)
		}
		_ = s.CloseCursor(handle.ID)
		if d.released.Load() != 1 {
			t.Fatalf("releases = %d, want 1", d.released.Load())
		}
	}
}

// The transaction must be recovered by whatever releases the cursor first: its
// own close, or the next statement.
func TestInterruptedFetchRecoversTheTransaction(t *testing.T) {
	releases := map[string]func(*Session, *QueryCursorHandle) error{
		"close": func(s *Session, h *QueryCursorHandle) error { return s.CloseCursor(h.ID) },
		"next statement": func(s *Session, _ *QueryCursorHandle) error {
			_, err := s.Execute(context.Background(), "INSERT INTO t VALUES (2)")
			return err
		},
		"commit": func(s *Session, _ *QueryCursorHandle) error { return s.CommitTransaction(context.Background()) },
	}
	for name, release := range releases {
		t.Run(name, func(t *testing.T) {
			s, d := newCursorSession(t, TxModeManual)
			if _, err := s.Execute(context.Background(), "INSERT INTO t VALUES (1)"); err != nil {
				t.Fatal(err)
			}
			ctx, cancelRequest := context.WithCancel(context.Background())
			handle := openCursor(context.Background(), t, s)
			done := blockedFetch(ctx, t, d, handle)
			cancelRequest()
			if err := awaitErr(t, done); !errors.Is(err, context.Canceled) {
				t.Fatalf("interrupted fetch = %v, want context.Canceled", err)
			}
			if err := release(s, handle); err != nil {
				t.Fatal(err)
			}
			if len(d.rolledBackTo) != 1 || d.rolledBackTo[0] != handle.savepoint || d.rollbacks != 0 {
				t.Fatalf("rolled back to %v, %d full rollbacks, want only %q", d.rolledBackTo, d.rollbacks, handle.savepoint)
			}
			if len(s.cursors) != 0 {
				t.Fatalf("tracked cursors = %d, want 0", len(s.cursors))
			}
		})
	}
}

func TestSessionCloseInterruptsCursors(t *testing.T) {
	s, d := newCursorSession(t, TxModeAuto)
	idle := openCursor(context.Background(), t, s)
	reading := openCursor(context.Background(), t, s)
	done := blockedFetch(context.Background(), t, d, reading)

	if err := s.close(); err != nil {
		t.Fatal(err)
	}

	if err := awaitErr(t, done); !errors.Is(err, ErrStatementCanceled) {
		t.Fatalf("fetch on a closed session = %v, want ErrStatementCanceled", err)
	}
	if !idle.Ended() || !reading.Ended() || d.released.Load() != 2 {
		t.Fatalf("releases = %d, want both cursors released", d.released.Load())
	}
}

func TestStatementDoesNotStartForAnEndedRequest(t *testing.T) {
	s, d := newCursorSession(t, TxModeManual)
	ctx, cancelRequest := context.WithCancel(context.Background())
	cancelRequest()
	if _, err := s.Execute(ctx, "INSERT INTO t VALUES (1)"); !errors.Is(err, context.Canceled) || errors.Is(err, ErrStopUnconfirmed) {
		t.Fatalf("Execute for an ended request = %v, want only context.Canceled", err)
	}
	if d.inTx || d.released.Load() != 0 {
		t.Fatal("nothing may start on the target for a request that already ended")
	}
}

// Exercises the lock order between fetches, cancels and statements that close
// cursors, for the race detector and for deadlocks.
func TestConcurrentFetchCancelAndStatements(t *testing.T) {
	s, d := newCursorSession(t, TxModeManual)
	const rounds = 50
	var notStarted atomic.Int32 // inserts canceled while they waited for the cursor
	var wg sync.WaitGroup
	for range rounds {
		handle := openCursor(context.Background(), t, s)
		wg.Go(func() { _, _, _ = handle.Fetch(context.Background(), onePage) })
		wg.Go(func() { s.CancelStatement() })
		wg.Go(func() { _ = s.CloseCursor(handle.ID) })
		wg.Go(func() {
			if _, err := s.Execute(context.Background(), "INSERT INTO t VALUES (1)"); errors.Is(err, ErrNotStarted) {
				notStarted.Add(1)
			}
		})
		wg.Wait()
	}
	if len(s.cursors) != 0 || len(s.running) != 0 {
		t.Fatalf("cursors = %d, running = %d, want none left", len(s.cursors), len(s.running))
	}
	// One release per cursor and one per insert that started.
	if got, want := d.released.Load(), 2*rounds-notStarted.Load(); got != want {
		t.Fatalf("releases = %d, want %d", got, want)
	}
}

// Every way to close an unfinished cursor, and whether it may stop the
// statement. An interrupt undoes what the statement changed, so it is limited
// to statements that the engine classifies as a read, and an idle cursor in a
// transaction, which nobody asked to close, is read to its end.
func TestClosingAnUnfinishedCursor(t *testing.T) {
	ctx := context.Background()
	closers := map[string]func(*Session, *QueryCursorHandle) error{
		"close":          func(s *Session, h *QueryCursorHandle) error { return s.CloseCursor(h.ID) },
		"idle":           func(s *Session, h *QueryCursorHandle) error { return s.CloseIdleCursor(h.ID) },
		"rollback":       func(s *Session, _ *QueryCursorHandle) error { return s.RollbackTransaction(ctx) },
		"commit":         func(s *Session, _ *QueryCursorHandle) error { return s.CommitTransaction(ctx) },
		"next statement": func(s *Session, _ *QueryCursorHandle) error { _, err := s.Execute(ctx, "INSERT"); return err },
		"explain": func(s *Session, _ *QueryCursorHandle) error {
			return s.RunPinned(ctx, func(engine.Driver) error { return nil })
		},
		"session": func(s *Session, _ *QueryCursorHandle) error { return s.close() },
	}
	tests := []struct {
		mode      TxMode
		closer    string
		kind      classifier.Kind
		interrupt bool
	}{
		{TxModeAuto, "close", classifier.KindDQL, true},
		{TxModeAuto, "close", classifier.KindDML, false},
		{TxModeAuto, "close", classifier.KindUnknown, false},
		{TxModeAuto, "idle", classifier.KindDQL, true},
		{TxModeAuto, "idle", classifier.KindDML, false},
		{TxModeAuto, "session", classifier.KindDQL, true},
		{TxModeManual, "close", classifier.KindDQL, true},
		{TxModeManual, "close", classifier.KindDML, false},
		{TxModeManual, "idle", classifier.KindDQL, false},
		{TxModeManual, "rollback", classifier.KindDQL, true},
		{TxModeManual, "commit", classifier.KindDQL, true},
		{TxModeManual, "commit", classifier.KindDML, false},
		{TxModeManual, "next statement", classifier.KindDQL, true},
		{TxModeManual, "next statement", classifier.KindDML, false},
		{TxModeManual, "explain", classifier.KindDQL, true},
		{TxModeManual, "explain", classifier.KindDML, false},
		{TxModeManual, "session", classifier.KindDQL, true},
	}
	for _, tt := range tests {
		t.Run(string(tt.mode)+"/"+tt.closer+"/"+string(tt.kind), func(t *testing.T) {
			s, d := newCursorSession(t, tt.mode)
			d.kind = tt.kind
			handle := openCursor(ctx, t, s)
			if err := closers[tt.closer](s, handle); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(d.interrupted, []bool{tt.interrupt}) {
				t.Fatalf("closed cursors interrupted = %v, want one with %v", d.interrupted, tt.interrupt)
			}
			if len(s.cursors) != 0 || d.released.Load() < 1 {
				t.Fatalf("cursors = %d, releases = %d, want the cursor released", len(s.cursors), d.released.Load())
			}
			if err := s.CloseCursor(handle.ID); err != nil {
				t.Fatalf("second CloseCursor() = %v", err)
			}
		})
	}
}

// A cursor opened in auto-commit mode is not part of a transaction that is
// opened and rolled back later.
func TestRollbackKeepsAnEarlierAutoCommitCursorStatement(t *testing.T) {
	ctx := context.Background()
	s, d := newCursorSession(t, TxModeAuto)
	openCursor(ctx, t, s)
	if err := s.SetTransactionMode(ctx, TxModeManual); err != nil {
		t.Fatal(err)
	}
	if err := s.Conn.(*cancelableCursorDriver).BeginTx(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.RollbackTransaction(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.interrupted, []bool{false}) {
		t.Fatalf("closed cursors interrupted = %v, want one that ran to its end", d.interrupted)
	}
}

func TestCloseCursorRecoversOnlyAnAbortedTransaction(t *testing.T) {
	for _, aborts := range []bool{true, false} {
		s, d := newCursorSession(t, TxModeManual)
		d.abortsTx = aborts
		if _, err := s.Execute(context.Background(), "INSERT INTO t VALUES (1)"); err != nil {
			t.Fatal(err)
		}
		handle := openCursor(context.Background(), t, s)
		if err := s.CloseCursor(handle.ID); err != nil {
			t.Fatal(err)
		}
		var want []string
		if aborts {
			want = []string{handle.savepoint}
		}
		if !slices.Equal(d.rolledBackTo, want) || d.rollbacks != 0 || !s.TransactionStatus().Open {
			t.Fatalf("aborts = %v: rolled back to %v with %d full rollbacks, want %v and an open transaction", aborts, d.rolledBackTo, d.rollbacks, want)
		}
	}
}

func TestCloseCursorReportsAnUnconfirmedStop(t *testing.T) {
	s, d := newCursorSession(t, TxModeAuto)
	d.unconfirmed = true
	handle := openCursor(context.Background(), t, s)
	if err := s.CloseCursor(handle.ID); !errors.Is(err, ErrStopUnconfirmed) {
		t.Fatalf("CloseCursor() = %v, want ErrStopUnconfirmed", err)
	}
}

func TestCloseCursorDoesNotWaitForTheSession(t *testing.T) {
	s, d := newCursorSession(t, TxModeAuto)
	handle := openCursor(context.Background(), t, s)
	s.mu.Lock()
	defer s.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- s.CloseCursor(handle.ID) }()
	if err := awaitErr(t, done); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.interrupted, []bool{true}) {
		t.Fatalf("closed cursors interrupted = %v, want one interrupted", d.interrupted)
	}
}

func TestCloseCursorInterruptsARunningFetch(t *testing.T) {
	s, d := newCursorSession(t, TxModeAuto)
	handle := openCursor(context.Background(), t, s)
	fetching := blockedFetch(context.Background(), t, d, handle)
	closing := make(chan error, 1)
	go func() { closing <- s.CloseCursor(handle.ID) }()
	if err := awaitErr(t, fetching); !errors.Is(err, ErrStatementCanceled) {
		t.Fatalf("fetch of a closed cursor = %v, want ErrStatementCanceled", err)
	}
	if err := awaitErr(t, closing); err != nil {
		t.Fatal(err)
	}
}

// noCancelCursorDriver has cursors and transactions but no
// cancel.StatementCanceler.
type noCancelCursorDriver struct {
	mockTxDriver
	stmtCtx context.Context
	closed  []error
}

func (d *noCancelCursorDriver) Classify(context.Context, classifier.Request) (classifier.Result, error) {
	return classifier.Result{Kind: classifier.KindDQL}, nil
}

func (d *noCancelCursorDriver) StartQuery(ctx context.Context, _ cursor.QueryRequest) (cursor.QueryCursor, error) {
	d.stmtCtx = ctx
	return &noCancelCursor{driver: d}, nil
}

type noCancelCursor struct {
	mockQueryCursor
	driver *noCancelCursorDriver
}

func (c *noCancelCursor) Close() error {
	c.driver.closed = append(c.driver.closed, c.driver.stmtCtx.Err())
	return nil
}

func TestCloseCursorWithoutStatementCancelKeepsTheTransaction(t *testing.T) {
	d := &noCancelCursorDriver{}
	s := &Session{ID: "s1", Conn: d}
	if err := s.SetTransactionMode(context.Background(), TxModeManual); err != nil {
		t.Fatal(err)
	}
	handle := openCursor(context.Background(), t, s)
	if err := s.CloseCursor(handle.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execute(context.Background(), "INSERT INTO t VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if len(d.closed) != 1 || d.closed[0] != nil {
		t.Fatalf("statement contexts at close = %v, want one that was not interrupted", d.closed)
	}
	next := openCursor(context.Background(), t, s)
	if _, err := s.Execute(context.Background(), "INSERT INTO t VALUES (2)"); err != nil {
		t.Fatal(err)
	}
	if len(d.closed) != 2 || d.closed[1] != nil || next.StoppedBy() != nil {
		t.Fatalf("statement contexts at close = %v, want the cursor read to its end", d.closed)
	}
	if !s.TransactionStatus().Open || d.rollbacks != 0 || d.mockDriver.closed {
		t.Fatal("the session and its transaction must be kept")
	}
}

func TestCursorCreatedAfterManagerClose(t *testing.T) {
	s, _ := newCursorSession(t, TxModeManual)
	handle := openCursor(t.Context(), t, s)
	records := NewQueryCursorManager(time.Hour)
	records.Close()
	record := records.Create(QueryCursorCreateParams{ParentSession: s, Cursor: handle})
	if !handle.Ended() || record.Touch() {
		t.Fatal("cursor registered after shutdown is still live")
	}
	records.Close()
}

func TestCursorSaysWhatStoppedIt(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		stop func(*Session, *QueryCursorHandle) error
		want error
	}{
		{"statement", func(s *Session, _ *QueryCursorHandle) error { _, err := s.Execute(ctx, "INSERT"); return err }, ErrStoppedByStatement},
		{"commit", func(s *Session, _ *QueryCursorHandle) error { return s.CommitTransaction(ctx) }, ErrStoppedByCommit},
		{"user", func(s *Session, h *QueryCursorHandle) error { return s.CloseCursor(h.ID) }, nil},
		{"rollback", func(s *Session, _ *QueryCursorHandle) error { return s.RollbackTransaction(ctx) }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d := newCursorSession(t, TxModeManual)
			records := NewQueryCursorManager(time.Hour)
			defer records.Close()
			handle := openCursor(ctx, t, s)
			record := records.Create(QueryCursorCreateParams{ParentSession: s, Cursor: handle})
			if handle.StoppedBy() != nil {
				t.Fatal("an open cursor must not count as stopped")
			}
			if err := tt.stop(s, handle); err != nil {
				t.Fatal(err)
			}
			if got := handle.StoppedBy(); !errors.Is(got, tt.want) {
				t.Fatalf("StoppedBy() = %v, want %v", got, tt.want)
			}
			stopped := records.Stopped(s, 5)
			if tt.want == nil && len(stopped) != 0 || tt.want != nil && !slices.Equal(stopped, []*QueryCursorRecord{record}) {
				t.Fatalf("Stopped() = %v, want it to agree with StoppedBy", stopped)
			}
			if !slices.Equal(d.gentle, []bool{true}) {
				t.Fatalf("gentle stops = %v, want one that keeps the connection", d.gentle)
			}
		})
	}
}

// Work in a transaction has to wait for a cursor whose statement must not be
// interrupted. Cancel and the end of the request end that wait without undoing
// anything.
func TestWaitForACursorCanBeCanceled(t *testing.T) {
	waits := map[string]func(context.Context, *Session) error{
		"statement": func(ctx context.Context, s *Session) error { _, err := s.Execute(ctx, "INSERT"); return err },
		"commit":    func(ctx context.Context, s *Session) error { return s.CommitTransaction(ctx) },
		"rollback":  func(ctx context.Context, s *Session) error { return s.RollbackTransaction(ctx) },
		"explain": func(ctx context.Context, s *Session) error {
			return s.RunPinned(ctx, func(engine.Driver) error { return nil })
		},
	}
	for name, run := range waits {
		t.Run(name, func(t *testing.T) {
			s, d := newCursorSession(t, TxModeManual)
			d.kind, d.drain = classifier.KindDML, make(chan struct{})
			openCursor(context.Background(), t, s)
			savepoints := len(d.savepoints)

			waitCanceled := func(ctx context.Context, cancelWait func()) {
				t.Helper()
				done := make(chan error, 1)
				go func() { done <- run(ctx, s) }()
				awaitWaiting(t, s)
				cancelWait()
				if err := awaitErr(t, done); !errors.Is(err, ErrNotStarted) || !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled wait = %v, want ErrNotStarted", err)
				}
			}
			waitCanceled(context.Background(), func() { s.CancelWait() })
			waitCanceled(context.Background(), func() { s.CancelStatement() })
			ctx, endRequest := context.WithCancel(context.Background())
			waitCanceled(ctx, endRequest)
			if s.CancelWait() {
				t.Fatal("CancelWait() reported a wait that has ended")
			}
			if !s.TransactionStatus().Open || d.commits+d.rollbacks != 0 || len(d.savepoints) != savepoints {
				t.Fatal("nothing may happen to the transaction when the wait is canceled")
			}

			close(d.drain)
			if err := run(context.Background(), s); err != nil {
				t.Fatalf("after the cursor ended = %v", err)
			}
			if !slices.Equal(d.interrupted, []bool{false}) || len(d.rolledBackTo) != 0 {
				t.Fatalf("closed cursors interrupted = %v, want one that ran to its end", d.interrupted)
			}
		})
	}
}

func awaitWaiting(t *testing.T, s *Session) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.runningMu.Lock()
		waiting := false
		for st := range s.running {
			waiting = waiting || st.waiting
		}
		s.runningMu.Unlock()
		if waiting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing waits for the cursor")
		}
		time.Sleep(time.Millisecond)
	}
}

// A commit or rollback can wait a long time for another statement on the
// session. It must not take effect after the user has given it up.
func TestTransactionDoesNotEndForAnEndedRequest(t *testing.T) {
	for name, end := range map[string]func(*Session, context.Context) error{
		"commit":   (*Session).CommitTransaction,
		"rollback": (*Session).RollbackTransaction,
	} {
		s, d := newCursorSession(t, TxModeManual)
		if _, err := s.Execute(context.Background(), "INSERT"); err != nil {
			t.Fatal(err)
		}
		ctx, endRequest := context.WithCancel(context.Background())
		s.mu.Lock()
		done := make(chan error, 1)
		go func() { done <- end(s, ctx) }()
		endRequest()
		s.mu.Unlock()
		if err := awaitErr(t, done); !errors.Is(err, ErrNotStarted) || !d.inTx {
			t.Fatalf("%s for an ended request = %v, want ErrNotStarted and the transaction kept", name, err)
		}
	}
}
