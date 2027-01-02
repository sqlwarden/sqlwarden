package execution

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/ddl"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution/resultstream"
)

func seededSession(t *testing.T, r *LocalRuntime) SessionInfo {
	t.Helper()
	info := mustOpen(t, r, baseScope)
	for _, stmt := range []string{
		"create table t (id integer, name text)",
		"insert into t values (1, 'a'), (2, 'b'), (3, 'c')",
	} {
		if _, err := r.Execute(context.Background(), baseScope, ExecuteRequest{SessionID: info.ID, SQL: stmt}); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	return info
}

func requireFailure(t *testing.T, err error, code FailureCode) {
	t.Helper()
	var f *Failure
	if !errors.As(err, &f) || f.Code != code {
		t.Fatalf("want failure %s, got %v", code, err)
	}
}

func TestReadOnlyNeverFallsBack(t *testing.T) {
	r, p := newTestRuntime(t, allowAll())
	p.creds.DSN = t.TempDir() + "/target.db"
	editor := seededSession(t, r)
	info, err := r.Open(t.Context(), OpenRequest{Scope: baseScope, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	const statement = "DELETE FROM t RETURNING id"
	for _, stream := range []bool{false, true} {
		_, err := r.Query(t.Context(), baseScope, QueryRequest{SessionID: info.ID, SQL: statement, UseCursor: stream})
		if !errors.Is(err, ErrReadOnlyUnsupported) {
			t.Fatalf("cursor=%t: %v", stream, err)
		}
	}
	for _, rows := range []bool{false, true} {
		_, err := r.Execute(t.Context(), baseScope, ExecuteRequest{SessionID: info.ID, SQL: statement, ReturnsRows: rows})
		if !errors.Is(err, ErrReadOnlyUnsupported) {
			t.Fatalf("returns rows=%t: %v", rows, err)
		}
	}
	out, err := r.Query(t.Context(), baseScope, QueryRequest{SessionID: editor.ID, SQL: "SELECT id FROM t"})
	if err != nil || len(out.Result.Rows) != 3 {
		t.Fatal("unprotected statement reached the target")
	}
}

// Only the protected entry points are implemented. A call to the embedded
// driver's statement methods panics.
type actionDriver struct {
	engine.Driver
	cursor.QueryCursorDriver
	ddl.Executor
}

type connectGate struct {
	entered chan struct{}
	release chan struct{}
}

func (*actionDriver) Connect(ctx context.Context, _ engine.ConnectionConfig) error {
	if gate, ok := ctx.Value(connectGate{}).(connectGate); ok {
		close(gate.entered)
		<-gate.release
	}
	return nil
}
func (*actionDriver) Close() error                              { return nil }
func (*actionDriver) ReadOnly() (engine.ReadOnlyQueries, error) { return protectedAction{}, nil }

type protectedAction struct{}

func (protectedAction) QueryWithOptions(context.Context, string, cursor.ScanOptions, ...any) (*result.ResultSet, error) {
	return nil, engine.ErrReadOnlyViolation
}
func (protectedAction) StartQuery(context.Context, cursor.QueryRequest) (cursor.QueryCursor, error) {
	return nil, engine.ErrReadOnlyViolation
}

func init() {
	engine.Register(engine.Registration{
		ID: "action", DisplayName: "Action", Dialect: engine.DialectSQLite,
		New: func() engine.Driver { return &actionDriver{} },
	})
}

func TestReadOnlyOpenIsPrivate(t *testing.T) {
	for _, firstReadOnly := range []bool{false, true} {
		r, p := newTestRuntime(t, allowAll())
		p.creds.Driver = "action"
		gate := connectGate{make(chan struct{}), make(chan struct{})}
		ctx := context.WithValue(t.Context(), connectGate{}, gate)
		done := make(chan SessionInfo, 1)
		go func() {
			info, err := r.Open(ctx, OpenRequest{Scope: baseScope, ReadOnly: firstReadOnly})
			if err != nil {
				t.Errorf("first open: %v", err)
			}
			done <- info
		}()
		<-gate.entered
		secondCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		second, err := r.Open(secondCtx, OpenRequest{Scope: baseScope, ReadOnly: !firstReadOnly})
		cancel()
		close(gate.release)
		first := <-done
		if err != nil || first.ID == second.ID || first.Reused || second.Reused {
			t.Fatalf("overlapping opens shared a connect or failed: %v", err)
		}
		editor := first
		if firstReadOnly {
			editor = second
		}
		other, err := r.Open(t.Context(), OpenRequest{Scope: baseScope, ReadOnly: true})
		if err != nil || other.Reused || other.ID == first.ID || other.ID == second.ID {
			t.Fatalf("read-only open reused a session or failed: %v", err)
		}
		if again := mustOpen(t, r, baseScope); !again.Reused || again.ID != editor.ID {
			t.Fatal("editor session was not retained")
		}
	}
}

func TestReadOnlySessionStatements(t *testing.T) {
	r, p := newTestRuntime(t, allowAll())
	p.creds.Driver = "action"
	ctx := t.Context()
	info, err := r.Open(ctx, OpenRequest{Scope: baseScope, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	id := info.ID
	s, err := r.session(baseScope, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		want error
		run  func() error
	}{
		{"query", ErrReadOnlyViolation, func() error {
			_, err := r.Query(ctx, baseScope, QueryRequest{SessionID: id})
			return err
		}},
		{"cursor", ErrReadOnlyViolation, func() error {
			_, err := r.Query(ctx, baseScope, QueryRequest{SessionID: id, UseCursor: true, RequireCursor: true})
			return err
		}},
		{"execute returning rows", ErrReadOnlyViolation, func() error {
			_, err := r.Execute(ctx, baseScope, ExecuteRequest{SessionID: id, ReturnsRows: true})
			return err
		}},
		{"execute", ErrReadOnlyUnsupported, func() error {
			_, err := r.Execute(ctx, baseScope, ExecuteRequest{SessionID: id})
			return err
		}},
		{"DDL", ErrReadOnlyUnsupported, func() error {
			_, err := r.ApplyDDL(ctx, baseScope, id, ddl.Request{})
			return err
		}},
		{"stream", ErrReadOnlyUnsupported, func() error {
			_, err := r.Stream(ctx, baseScope, id, StreamRequest{Format: "csv"}, &bytes.Buffer{})
			return err
		}},
		{"query plan", ErrReadOnlyUnsupported, func() error {
			_, err := r.Query(ctx, baseScope, QueryRequest{SessionID: id, Explain: &explain.Plan{}})
			return err
		}},
		{"execute plan", ErrReadOnlyUnsupported, func() error {
			_, err := r.Execute(ctx, baseScope, ExecuteRequest{SessionID: id, Explain: &explain.Plan{}})
			return err
		}},
		{"manual commit mode", ErrReadOnlyUnsupported, func() error {
			_, err := r.SetMode(ctx, baseScope, id, TxModeManual)
			return err
		}},
		{"session query", ErrReadOnlyViolation, func() error { _, err := s.Query(ctx, ""); return err }},
		{"session execute", ErrReadOnlyUnsupported, func() error { _, err := s.Execute(ctx, ""); return err }},
		{"session DDL", ErrReadOnlyUnsupported, func() error { return s.ApplyDDL(ctx, ddl.Request{}) }},
		{"pinned", ErrReadOnlyUnsupported, func() error {
			return s.RunPinned(ctx, func(engine.Driver) error { panic("unprotected callback") })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(); !errors.Is(err, tc.want) {
				t.Fatalf("error = %T, want %v", err, tc.want)
			}
		})
	}
}

func TestPinnedSessionNeedsEngineSupport(t *testing.T) {
	for _, tc := range []struct {
		driver   string
		readOnly bool
		want     error
	}{
		{"sqlite", true, nil},
		{"sqlite", false, ErrReadOnlyUnsupported},
		{"action", true, ErrReadOnlyUnsupported},
	} {
		r, p := newTestRuntime(t, allowAll())
		p.creds.Driver = tc.driver
		_, err := r.Open(t.Context(), OpenRequest{Scope: baseScope, Ephemeral: true, ReadOnly: tc.readOnly, AgentEnded: func(bool, bool, string) {}})
		if !errors.Is(err, tc.want) {
			t.Errorf("%s read-only=%t: open = %v, want %v", tc.driver, tc.readOnly, err, tc.want)
		}
	}
}

func TestQueriesBufferedQuery(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)

	res, err := r.Query(context.Background(), baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t order by id"})
	if err != nil {
		t.Fatal(err)
	}
	if res.CursorID != "" || !res.Exhausted || len(res.Result.Rows) != 3 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Transaction.Mode != TxModeAuto || res.Transaction.Open {
		t.Fatalf("unexpected transaction status: %+v", res.Transaction)
	}
}

func TestQueriesQueryForeignScope(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	_, err := r.Query(context.Background(), scopeOf("o1", "w1", "a2", "c1"), QueryRequest{SessionID: info.ID, SQL: "select 1"})
	requireNotFound(t, err)
	_, err = r.Execute(context.Background(), scopeOf("o1", "w1", "a2", "c1"), ExecuteRequest{SessionID: info.ID, SQL: "select 1"})
	requireNotFound(t, err)
}

func TestCursorPaging(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)

	first, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t order by id", UseCursor: true, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if first.CursorID == "" || first.Exhausted || len(first.Result.Rows) != 1 {
		t.Fatalf("first page: %+v", first)
	}

	second, err := r.Fetch(ctx, baseScope, FetchRequest{SessionID: info.ID, CursorID: first.CursorID, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if second.Exhausted || len(second.Result.Rows) != 1 || second.CursorID != first.CursorID {
		t.Fatalf("second page: %+v", second)
	}

	third, err := r.Fetch(ctx, baseScope, FetchRequest{SessionID: info.ID, CursorID: first.CursorID, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !third.Exhausted && len(third.Result.Rows) == 1 {
		third, err = r.Fetch(ctx, baseScope, FetchRequest{SessionID: info.ID, CursorID: first.CursorID, PageSize: 1})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !third.Exhausted || len(third.Result.Rows) != 0 {
		t.Fatalf("final page: %+v", third)
	}

	_, err = r.Fetch(ctx, baseScope, FetchRequest{SessionID: info.ID, CursorID: first.CursorID})
	requireFailure(t, err, FailureCursorLost)
}

func TestCursorSurvivesCancelledCreatingContext(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)

	ctx, cancel := context.WithCancel(context.Background())
	first, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t order by id", UseCursor: true, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	cancel()

	next, err := r.Fetch(context.Background(), baseScope, FetchRequest{SessionID: info.ID, CursorID: first.CursorID, PageSize: 1})
	if err != nil || len(next.Result.Rows) != 1 {
		t.Fatalf("fetch after creating context cancelled: %+v, %v", next, err)
	}
}

func TestCursorLostWhenSessionClosed(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	first, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t", UseCursor: true, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(ctx, baseScope, info.ID); err != nil {
		t.Fatal(err)
	}
	_, err = r.Fetch(ctx, baseScope, FetchRequest{SessionID: info.ID, CursorID: first.CursorID})
	requireFailure(t, err, FailureCursorLost)
}

func TestCursorLostAfterShutdown(t *testing.T) {
	ctx := t.Context()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	first, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t", UseCursor: true, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	r.Shutdown()
	_, err = r.Fetch(ctx, baseScope, FetchRequest{SessionID: info.ID, CursorID: first.CursorID})
	requireFailure(t, err, FailureCursorLost)
}

func TestAgentActionMissingCursor(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	scope := baseScope
	scope.GrantID = "g"
	if err := r.CloseCursor(t.Context(), scope, "session", "missing"); !errors.Is(err, ErrStopUnconfirmed) {
		t.Fatalf("missing cursor: got %v, want an unconfirmed stop", err)
	}
	if err := r.CloseCursor(t.Context(), scope, "session", ""); err != nil {
		t.Fatalf("fully read result: %v", err)
	}
}

func TestCursorForeignScope(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	first, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t", UseCursor: true, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	foreign := scopeOf("o1", "w1", "a2", "c1")
	_, err = r.Fetch(ctx, foreign, FetchRequest{SessionID: info.ID, CursorID: first.CursorID})
	requireNotFound(t, err)

	if err := r.CloseCursor(ctx, foreign, info.ID, first.CursorID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Fetch(ctx, baseScope, FetchRequest{SessionID: info.ID, CursorID: first.CursorID}); err != nil {
		t.Fatalf("foreign CloseCursor must not close the cursor: %v", err)
	}
}

func TestCursorCloseIsIdempotent(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	first, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t", UseCursor: true, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := r.CloseCursor(ctx, baseScope, info.ID, first.CursorID); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
	}
	if err := r.CloseCursor(ctx, baseScope, info.ID, "never-existed"); err != nil {
		t.Fatal(err)
	}
	_, err = r.Fetch(ctx, baseScope, FetchRequest{SessionID: info.ID, CursorID: first.CursorID})
	requireFailure(t, err, FailureCursorLost)
}

func TestCursorPageSizeCappedByRowLimit(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	res, err := r.Query(context.Background(), baseScope, QueryRequest{
		SessionID: info.ID, SQL: "select id from t", UseCursor: true, PageSize: 50, Limits: Limits{MaxRows: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Result.Rows) != 2 || res.Result.PageSize != 2 {
		t.Fatalf("page not capped: rows=%d page_size=%d", len(res.Result.Rows), res.Result.PageSize)
	}
}

func TestQueriesExecuteCancelledContextIsOutcomeUnknown(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := r.Execute(ctx, baseScope, ExecuteRequest{SessionID: info.ID, SQL: "insert into t values (4, 'd')"})
	requireFailure(t, err, FailureExecutionOutcomeUnknown)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("error must wrap both sentinels: %v", err)
	}
	if _, err := r.Get(context.Background(), baseScope, info.ID); err != nil {
		t.Fatalf("a driver that cancels only the statement must keep the session: %v", err)
	}
}

func TestQueriesQueryCancelledContextPassesThrough(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	var f *Failure
	if errors.As(err, &f) {
		t.Fatalf("read cancellation must not carry a failure code: %v", err)
	}
}

func TestQueriesQueryTruncatesAtRowLimit(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	res, err := r.Query(context.Background(), baseScope, QueryRequest{
		SessionID: info.ID, SQL: "select id from t order by id", Limits: Limits{MaxRows: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Result.Truncated || res.Result.TruncationReason != cursor.TruncationReasonMaxRows || len(res.Result.Rows) != 2 {
		t.Fatalf("expected row-limit truncation: %+v", res.Result)
	}
}

func TestQueriesExecuteRejectsStructuredDDL(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	info := mustOpen(t, r, baseScope)
	_, err := r.Execute(context.Background(), baseScope, ExecuteRequest{SessionID: info.ID, DDL: &ddl.Request{}})
	if !errors.Is(err, ErrDDLRequiresApply) {
		t.Fatalf("err = %v", err)
	}
	_, err = r.Execute(context.Background(), baseScope, ExecuteRequest{SessionID: "unknown", DDL: &ddl.Request{}})
	if !errors.Is(err, ErrDDLRequiresApply) {
		t.Fatalf("DDL rejection must precede session lookup: %v", err)
	}
}

func TestQueriesCancelIdleKeepsSession(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	if err := r.Cancel(ctx, baseScope, info.ID); err != nil {
		t.Fatal(err)
	}
	res, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t"})
	if err != nil || len(res.Result.Rows) != 3 {
		t.Fatalf("Query after Cancel = %+v, %v", res, err)
	}
	if err := r.Cancel(ctx, scopeOf("o1", "w1", "a2", "c1"), info.ID); err != nil {
		t.Fatalf("foreign cancel: %v", err)
	}
	if err := r.Cancel(ctx, baseScope, "unknown"); err != nil {
		t.Fatalf("unknown cancel: %v", err)
	}
}

func TestStreamWritesCSV(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)

	var buf bytes.Buffer
	var progressed int64
	res, err := r.Stream(ctx, baseScope, info.ID, StreamRequest{
		SQL:        "select id, name from t order by id",
		Format:     resultstream.FormatCSV,
		OnProgress: func(rows, _ int64) { progressed = rows },
	}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 4 || strings.TrimSpace(lines[0]) != "id,name" {
		t.Fatalf("unexpected csv:\n%s", buf.String())
	}
	if res.Rows != 3 || res.Bytes != int64(buf.Len()) || progressed != 3 {
		t.Fatalf("result %+v progressed %d len %d", res, progressed, buf.Len())
	}
}

type gateWriter struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *gateWriter) Write(p []byte) (int, error) {
	w.once.Do(func() {
		close(w.entered)
		<-w.release
	})
	return len(p), nil
}

func TestStreamHoldsSessionUntilDone(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)

	w := &gateWriter{entered: make(chan struct{}), release: make(chan struct{})}
	streamDone := make(chan error, 1)
	go func() {
		_, err := r.Stream(ctx, baseScope, info.ID, StreamRequest{SQL: "select id, name from t", Format: resultstream.FormatCSV}, w)
		streamDone <- err
	}()
	<-w.entered

	queryDone := make(chan error, 1)
	go func() {
		_, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select 1"})
		queryDone <- err
	}()
	select {
	case err := <-queryDone:
		t.Fatalf("query finished while the stream held the session: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(w.release)
	if err := <-streamDone; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-queryDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("query did not run after the stream finished")
	}
}

type cancelOnWrite struct {
	cancel func()
	once   sync.Once
}

func (w *cancelOnWrite) Write(p []byte) (int, error) {
	w.once.Do(w.cancel)
	return len(p), nil
}

func TestStreamStopsOnCancel(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)

	w := &cancelOnWrite{cancel: func() {
		if err := r.Cancel(ctx, baseScope, info.ID); err != nil {
			t.Error(err)
		}
	}}
	res, err := r.Stream(ctx, baseScope, info.ID, StreamRequest{
		SQL:    "with recursive n(i) as (select 1 union all select i + 1 from n where i < 200000) select i from n",
		Format: resultstream.FormatCSV,
	}, w)
	if err == nil {
		t.Fatalf("stream finished with %d rows, want it stopped by cancel", res.Rows)
	}
}

func TestStreamByteLimit(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	var buf bytes.Buffer
	_, err := r.Stream(context.Background(), baseScope, info.ID, StreamRequest{
		SQL: "select id, name from t", Format: resultstream.FormatCSV, Limits: Limits{MaxBytes: 5},
	}, &buf)
	requireFailure(t, err, FailureLimitExceeded)
	if !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestStreamForeignScope(t *testing.T) {
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	_, err := r.Stream(context.Background(), scopeOf("o1", "w1", "a2", "c1"), info.ID, StreamRequest{SQL: "select 1"}, &bytes.Buffer{})
	requireNotFound(t, err)
}

func TestMapError(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name     string
		err      error
		op       operation
		wantCode FailureCode
		wantIs   []error
		noFail   bool
		target   bool
	}{
		{name: "nil", err: nil, op: opQuery},
		{name: "cancel on write", err: context.Canceled, op: opExecute, wantCode: FailureExecutionOutcomeUnknown, wantIs: []error{context.Canceled, ErrOutcomeUnknown}},
		{name: "deadline on commit", err: context.DeadlineExceeded, op: opCommit, wantCode: FailureExecutionOutcomeUnknown, wantIs: []error{context.DeadlineExceeded, ErrOutcomeUnknown}},
		{name: "cancel on ddl", err: context.Canceled, op: opDDL, wantCode: FailureExecutionOutcomeUnknown, wantIs: []error{context.Canceled}},
		{name: "cancel on read", err: context.Canceled, op: opQuery, noFail: true, wantIs: []error{context.Canceled}},
		{name: "cancel on fetch", err: context.Canceled, op: opFetch, noFail: true, wantIs: []error{context.Canceled}},
		{name: "session not found", err: ErrSessionNotFound, op: opQuery, wantCode: FailureSessionNotFound, wantIs: []error{ErrSessionNotFound}},
		{name: "cursor lost", err: ErrCursorLost, op: opFetch, wantCode: FailureCursorLost, wantIs: []error{ErrCursorLost}},
		{name: "driver cursor closed", err: cursor.ErrCursorClosed, op: opFetch, wantCode: FailureCursorLost, wantIs: []error{ErrCursorLost, cursor.ErrCursorClosed}},
		{name: "transaction lost", err: ErrTransactionLost, op: opExecute, wantCode: FailureTransactionLost, wantIs: []error{ErrTransactionLost}},
		{name: "outcome unknown", err: ErrOutcomeUnknown, op: opExecute, wantCode: FailureExecutionOutcomeUnknown, wantIs: []error{ErrOutcomeUnknown}},
		{name: "limit", err: ErrLimitExceeded, op: opQuery, wantCode: FailureLimitExceeded, wantIs: []error{ErrLimitExceeded}},
		{name: "export byte limit", err: resultstream.ErrByteLimitExceeded, op: opStream, wantCode: FailureLimitExceeded, wantIs: []error{ErrLimitExceeded, resultstream.ErrByteLimitExceeded}},
		{name: "cursors unsupported", err: connection.ErrQueryCursorsUnsupported, op: opQuery, noFail: true, wantIs: []error{ErrCursorsUnsupported, connection.ErrQueryCursorsUnsupported}},
		{name: "export cursors unsupported", err: resultstream.ErrCursorUnsupported, op: opStream, noFail: true, wantIs: []error{ErrCursorsUnsupported}},
		{name: "transaction open", err: connection.ErrTransactionOpen, op: opTransaction, noFail: true, wantIs: []error{ErrTransactionOpen, connection.ErrTransactionOpen}},
		{name: "no open transaction", err: transaction.ErrNoOpenTransaction, op: opCommit, noFail: true, wantIs: []error{ErrNoOpenTransaction}},
		{name: "ddl unsupported", err: ddl.ErrUnsupported, op: opDDL, noFail: true, wantIs: []error{ErrDDLUnsupported}},
		{name: "wrapped sentinel", err: errors.Join(boom, ErrSessionNotFound), op: opMetadata, wantCode: FailureSessionNotFound, wantIs: []error{boom, ErrSessionNotFound}},
		{name: "target error on execute", err: boom, op: opExecute, noFail: true, target: true, wantIs: []error{boom}},
		{name: "target error on query", err: boom, op: opQuery, noFail: true, target: true, wantIs: []error{boom}},
		{name: "target error on commit", err: boom, op: opCommit, noFail: true, target: true, wantIs: []error{boom}},
		{name: "existing target error", err: &TargetError{Err: boom}, op: opQuery, noFail: true, target: true, wantIs: []error{boom}},
		{name: "cancel error is internal", err: boom, op: opCancel, noFail: true, wantIs: []error{boom}},
		{name: "runtime sentinel is not target", err: ErrSchemaUnsupported, op: opMetadata, noFail: true, wantIs: []error{ErrSchemaUnsupported}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := mapError(tc.err, tc.op)
			if tc.err == nil {
				if got != nil {
					t.Fatalf("got %v", got)
				}
				return
			}
			var f *Failure
			hasFailure := errors.As(got, &f)
			if tc.noFail {
				if hasFailure {
					t.Fatalf("unexpected failure code %s", f.Code)
				}
			} else if !hasFailure || f.Code != tc.wantCode {
				t.Fatalf("want code %s, got %v", tc.wantCode, got)
			}
			for _, want := range tc.wantIs {
				if !errors.Is(got, want) {
					t.Fatalf("errors.Is(%v, %v) = false", got, want)
				}
			}
			var target *TargetError
			if errors.As(got, &target) != tc.target {
				t.Fatalf("TargetError = %v, want %v (got %v)", !tc.target, tc.target, got)
			}
		})
	}

	existing := &Failure{Code: FailureCursorLost, Err: boom}
	if got := mapError(existing, opExecute); got != error(existing) {
		t.Fatalf("an existing failure must pass through, got %v", got)
	}
}

func TestQueriesRequireCursorDoesNotFallBack(t *testing.T) {
	r, p := newTestRuntime(t, allowAll())
	p.creds = credentials.Credentials{Driver: "capturecfg", DSN: "x"}
	info := mustOpen(t, r, baseScope)
	_, err := r.Query(context.Background(), baseScope, QueryRequest{SessionID: info.ID, SQL: "select 1", UseCursor: true, RequireCursor: true})
	if !errors.Is(err, ErrCursorsUnsupported) {
		t.Fatalf("err = %v, want ErrCursorsUnsupported", err)
	}
	if _, err := r.Get(context.Background(), baseScope, info.ID); err != nil {
		t.Fatalf("unsupported cursor must keep the session: %v", err)
	}
}

func TestCursorAddressedWithoutSessionID(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	first, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t order by id", UseCursor: true, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}

	page, err := r.Fetch(ctx, baseScope, FetchRequest{CursorID: first.CursorID, PageSize: 1})
	if err != nil || len(page.Result.Rows) != 1 {
		t.Fatalf("owner fetch without session id: %+v %v", page, err)
	}

	foreign := scopeOf("o1", "w1", "a2", "c1")
	_, err = r.Fetch(ctx, foreign, FetchRequest{CursorID: first.CursorID})
	requireFailure(t, err, FailureCursorLost)
	_, err = r.Fetch(ctx, baseScope, FetchRequest{CursorID: "no-such-cursor"})
	requireFailure(t, err, FailureCursorLost)

	if err := r.CloseCursor(ctx, foreign, "", first.CursorID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Fetch(ctx, baseScope, FetchRequest{CursorID: first.CursorID, PageSize: 1}); err != nil {
		t.Fatalf("foreign close must not close the cursor: %v", err)
	}
	if err := r.CloseCursor(ctx, baseScope, "", first.CursorID); err != nil {
		t.Fatal(err)
	}
	_, err = r.Fetch(ctx, baseScope, FetchRequest{CursorID: first.CursorID})
	requireFailure(t, err, FailureCursorLost)
}

func TestCursorForeignAndUnknownAreIndistinguishable(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	info := seededSession(t, r)
	first, err := r.Query(ctx, baseScope, QueryRequest{SessionID: info.ID, SQL: "select id from t", UseCursor: true, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}

	otherScope := scopeOf("o1", "w1", "a2", "c1")
	other, err := r.Open(ctx, OpenRequest{Scope: otherScope})
	if err != nil {
		t.Fatal(err)
	}
	for name, sid := range map[string]SessionID{"own session": other.ID, "owner's session id": info.ID, "unknown session": "nope"} {
		_, foreignErr := r.Fetch(ctx, otherScope, FetchRequest{SessionID: sid, CursorID: first.CursorID})
		_, unknownErr := r.Fetch(ctx, otherScope, FetchRequest{SessionID: sid, CursorID: "no-such-cursor"})
		var ff, uf *Failure
		if !errors.As(foreignErr, &ff) || !errors.As(unknownErr, &uf) || ff.Code != uf.Code || foreignErr.Error() != unknownErr.Error() {
			t.Fatalf("%s: foreign=%v unknown=%v", name, foreignErr, unknownErr)
		}
	}
}
