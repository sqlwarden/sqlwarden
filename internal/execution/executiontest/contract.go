package executiontest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/resultstream"
)

// Factory constructs a fresh runtime. Implementations register cleanup
// through t before returning.
type Factory func(t testing.TB) execution.Runtime

// Fixture describes what the runtime under test has been seeded with.
type Fixture struct {
	// Scope resolves to a connection to a fresh, empty, writable database
	// that supports cursors, manual commit mode, and metadata listing.
	// ConnectionID and AccountID are free-form: the suite derives isolated
	// databases by varying ConnectionID and further principals by varying
	// AccountID, so every derived connection must resolve to its own empty
	// database.
	//
	// The driver must cancel statements through cancel.StatementCanceler:
	// the suite expects a cancelled statement to leave the session and its
	// manual transaction usable.
	Scope execution.Scope

	// WidgetsDDL creates the widgets table the suite writes to. It must have
	// an auto-assigned integer primary key id and a text column name.
	// Defaults to the SQLite form.
	WidgetsDDL string

	// SlowQuery is a read that keeps running for far longer than a test, so
	// the suite can interrupt it. Defaults to a SQLite recursive CTE.
	SlowQuery string

	// SlowPages is a read whose first two rows reach the client at once and
	// whose later rows take far longer than a test. Defaults to a SQLite
	// recursive CTE.
	SlowPages string

	// ManyRows is a read that returns rows without a pause, and far more of
	// them than a test can read. Defaults to a SQLite recursive CTE.
	ManyRows string

	// ReturningInsert inserts ReturningInsertRows widgets and returns enough
	// data for each that the target cannot send all of it before it is read.
	// It is empty for an engine without such a statement.
	ReturningInsert string

	// LockingReads are reads of the whole widgets table that lock its rows
	// against a DELETE until the transaction ends. Two sessions cannot hold the
	// lock of the first one at the same time. It is empty for an engine without
	// row locks.
	LockingReads []string

	// RootFolder is the navigator folder that lists at least one entry under the
	// connection. Defaults to databases.
	RootFolder string

	// StreamHeader is the CSV header of SELECT id, name. Defaults to id,name.
	StreamHeader string

	// Explain shows the plan of a short read. Defaults to EXPLAIN SELECT 1.
	Explain explain.Plan

	// RunningStatements asks the target itself how many statements it is
	// running for the scope's database. It is nil for an embedded engine,
	// where a call that has returned is not running anywhere else.
	RunningStatements func(t testing.TB, scope execution.Scope) int
}

// ReturningInsertRows is the number of rows Fixture.ReturningInsert inserts.
const ReturningInsertRows = 5000

const (
	defaultWidgetsDDL = "CREATE TABLE widgets (id INTEGER PRIMARY KEY, name TEXT)"
	defaultSlowQuery  = "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000000000) SELECT count(*) FROM c"
	defaultSlowPages  = "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000000000) SELECT x FROM c WHERE x <= 3 OR x = 5000000000"
	defaultManyRows   = "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000000000) SELECT x FROM c"
)

func (fx Fixture) widgetsDDL() string {
	if fx.WidgetsDDL != "" {
		return fx.WidgetsDDL
	}
	return defaultWidgetsDDL
}

func (fx Fixture) slowQuery() string {
	if fx.SlowQuery != "" {
		return fx.SlowQuery
	}
	return defaultSlowQuery
}

func (fx Fixture) slowPages() string {
	if fx.SlowPages != "" {
		return fx.SlowPages
	}
	return defaultSlowPages
}

func (fx Fixture) manyRows() string {
	if fx.ManyRows != "" {
		return fx.ManyRows
	}
	return defaultManyRows
}

func (fx Fixture) rootFolder() string {
	if fx.RootFolder != "" {
		return fx.RootFolder
	}
	return "databases"
}

func (fx Fixture) streamHeader() string {
	if fx.StreamHeader != "" {
		return fx.StreamHeader
	}
	return "id,name"
}

func (fx Fixture) explain() explain.Plan {
	if fx.Explain.Statement != "" {
		return fx.Explain
	}
	return explain.Plan{Statement: "EXPLAIN SELECT 1"}
}

func (fx Fixture) isolated(suffix string) execution.Scope {
	s := fx.Scope
	s.ConnectionID += "-" + suffix
	return s
}

func intruderOf(s execution.Scope) execution.Scope {
	s.AccountID += "-intruder"
	return s
}

// RunRuntimeContract runs the runtime contract suite. Each subtest uses its
// own connection, and so its own database and session, and may run only
// against a runtime that no other test shares.
func RunRuntimeContract(t *testing.T, factory Factory, fx Fixture) {
	rt := factory(t)

	t.Run("open reuses the session", func(t *testing.T) {
		scope := fx.isolated("open")
		scope.AccountID += "-open"
		testOpenReuse(t, rt, scope)
	})
	t.Run("manual transactions", func(t *testing.T) { testTransactions(t, rt, fx, fx.isolated("tx")) })
	t.Run("cursor paging", func(t *testing.T) { testCursorPaging(t, rt, fx, fx.isolated("cursor")) })
	t.Run("execute returns rows on request", func(t *testing.T) { testExecuteReturnsRows(t, rt, fx, fx.isolated("exec-rows")) })
	if len(fx.LockingReads) > 0 {
		t.Run("a locking read returns rows and keeps its lock", func(t *testing.T) {
			testLockingReads(t, rt, fx, fx.isolated("locks"))
		})
		t.Run("a cancelled locking read keeps the transaction", func(t *testing.T) { testCancelLockingRead(t, rt, fx) })
	}
	t.Run("metadata survives a json round trip", func(t *testing.T) { testMetadata(t, rt, fx, fx.isolated("meta")) })
	t.Run("foreign scope is indistinguishable from unknown id", func(t *testing.T) {
		owner := fx.isolated("owner")
		testScopeOpacity(t, rt, fx, owner, intruderOf(owner))
	})
	t.Run("cancelled commit is outcome unknown", func(t *testing.T) { testCancelledCommit(t, rt, fx, fx.isolated("commit")) })
	t.Run("cancelled execute is outcome unknown", func(t *testing.T) { testCancelledExecute(t, rt, fx, fx.isolated("exec")) })
	t.Run("cancel keeps an idle session", func(t *testing.T) { testCancelIdle(t, rt, fx.isolated("cancel")) })
	t.Run("cancel inside a transaction keeps it usable", func(t *testing.T) {
		testCancelInTransaction(t, rt, fx, fx.isolated("cancel-tx"))
	})
	t.Run("cancel stops statements on the target", func(t *testing.T) { testCancelStopsStatements(t, rt, fx) })
	t.Run("a cancel hits only its own statement", func(t *testing.T) { testCancelRaces(t, rt, fx) })
	t.Run("closing a cursor stops its statement", func(t *testing.T) { testCloseStopsStatements(t, rt, fx) })
	t.Run("an open transaction stops a half-read cursor", func(t *testing.T) { testTransactionStopsCursors(t, rt, fx) })
	t.Run("revoker closes the matching sessions", func(t *testing.T) { testRevoker(t, rt, fx.isolated("revoke")) })
	t.Run("a grant owns its sessions alone", func(t *testing.T) { testGrantIsolation(t, rt, fx, fx.isolated("grant")) })
	t.Run("stream writes the full result", func(t *testing.T) { testStream(t, rt, fx, fx.isolated("stream")) })
	t.Run("stream over the byte limit is limit exceeded", func(t *testing.T) {
		testStreamLimit(t, rt, fx, fx.isolated("stream-limit"))
	})
}

func open(t *testing.T, rt execution.Runtime, scope execution.Scope) execution.SessionInfo {
	t.Helper()
	info, err := rt.Open(context.Background(), execution.OpenRequest{Scope: scope, AgentLimits: execution.AgentSessionLimits{PerGrant: 2, PerAccount: 4, PerConnection: 20}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return info
}

func exec(t *testing.T, rt execution.Runtime, scope execution.Scope, id execution.SessionID, sql string) {
	t.Helper()
	if _, err := rt.Execute(context.Background(), scope, execution.ExecuteRequest{SessionID: id, SQL: sql}); err != nil {
		t.Fatalf("Execute(%q): %v", sql, err)
	}
}

func requireCode(t *testing.T, err error, want execution.FailureCode) {
	t.Helper()
	_ = requireFailure(t, err, want)
}

func requireFailure(t *testing.T, err error, want execution.FailureCode) *execution.Failure {
	t.Helper()
	var f *execution.Failure
	if !errors.As(err, &f) || f.Code != want {
		t.Fatalf("error = %v, want failure %q", err, want)
	}
	return f
}

func requireSameFailure(t *testing.T, what string, a, b error, want execution.FailureCode) {
	t.Helper()
	fa := requireFailure(t, a, want)
	fb := requireFailure(t, b, want)
	if fa.Retryable != fb.Retryable || a.Error() != b.Error() {
		t.Fatalf("%s differ: %q (retryable=%v) vs %q (retryable=%v)", what, a, fa.Retryable, b, fb.Retryable)
	}
}

func rowCount(t *testing.T, rt execution.Runtime, scope execution.Scope, id execution.SessionID) int {
	t.Helper()
	res, err := rt.Query(context.Background(), scope, execution.QueryRequest{SessionID: id, SQL: "SELECT id FROM widgets"})
	if err != nil || res.Result == nil {
		t.Fatalf("Query: %+v, %v", res, err)
	}
	return len(res.Result.Rows)
}

func testOpenReuse(t *testing.T, rt execution.Runtime, scope execution.Scope) {
	ctx := context.Background()
	first, err := rt.Open(ctx, execution.OpenRequest{
		Scope:  scope,
		Limits: execution.Limits{MaxRows: 100, MaxBytes: 1 << 20},
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == "" || first.Reused || first.Scope != scope || first.Driver == "" {
		t.Fatalf("Open() = %+v", first)
	}
	second := open(t, rt, scope)
	if second.ID != first.ID || !second.Reused {
		t.Fatalf("second Open() = %+v, want reuse of %q", second, first.ID)
	}
	got, err := rt.Get(ctx, scope, first.ID)
	if err != nil || got.ID != first.ID || got.Scope != scope {
		t.Fatalf("Get() = %+v, %v", got, err)
	}
	listed, err := rt.List(ctx, execution.SessionFilter{AccountID: scope.AccountID, WorkspaceID: scope.WorkspaceID})
	if err != nil || len(listed) != 1 || listed[0].ID != first.ID {
		t.Fatalf("List() = %+v, %v", listed, err)
	}

	ephemeral, err := rt.Open(ctx, execution.OpenRequest{Scope: scope, Ephemeral: true})
	if err != nil || ephemeral.ID == first.ID || ephemeral.Reused {
		t.Fatalf("ephemeral Open() = %+v, %v", ephemeral, err)
	}

	if err := rt.Close(ctx, scope, first.ID); err != nil {
		t.Fatal(err)
	}
	_, err = rt.Get(ctx, scope, first.ID)
	requireCode(t, err, execution.FailureSessionNotFound)
	if err := rt.Close(ctx, scope, first.ID); err != nil {
		t.Fatalf("closing a closed session must be a no-op: %v", err)
	}
	if err := rt.Close(ctx, scope, ephemeral.ID); err != nil {
		t.Fatal(err)
	}
}

func testTransactions(t *testing.T, rt execution.Runtime, fx Fixture, scope execution.Scope) {
	ctx := context.Background()
	info := open(t, rt, scope)
	id := info.ID
	exec(t, rt, scope, id, fx.widgetsDDL())

	closed, err := rt.Status(ctx, scope, id)
	if err != nil {
		t.Fatal(err)
	}
	if closed.Mode != execution.TxModeAuto || closed.Open || closed.PendingStatements != 0 || closed.Statements == nil || len(closed.Statements) != 0 {
		t.Fatalf("initial Status() = %+v, want auto mode with a non-nil empty statement list", closed)
	}

	manual, err := rt.SetMode(ctx, scope, id, execution.TxModeManual)
	if err != nil || manual.Mode != execution.TxModeManual || manual.Open || manual.Statements == nil {
		t.Fatalf("SetMode(manual) = %+v, %v", manual, err)
	}

	pending := "INSERT INTO widgets(name) VALUES ('pending')"
	exec(t, rt, scope, id, pending)
	open1, err := rt.Status(ctx, scope, id)
	if err != nil {
		t.Fatal(err)
	}
	if !open1.Open || open1.PendingStatements != 1 || len(open1.Statements) != 1 || open1.Statements[0] != pending {
		t.Fatalf("open Status() = %+v, want one pending statement %q", open1, pending)
	}

	rolled, err := rt.Rollback(ctx, scope, id)
	if err != nil || rolled.Open || rolled.PendingStatements != 0 || rolled.Statements == nil || len(rolled.Statements) != 0 {
		t.Fatalf("Rollback() = %+v, %v", rolled, err)
	}
	if n := rowCount(t, rt, scope, id); n != 0 {
		t.Fatalf("rows after rollback = %d, want 0", n)
	}

	exec(t, rt, scope, id, "INSERT INTO widgets(name) VALUES ('committed')")
	committed, err := rt.Commit(ctx, scope, id)
	if err != nil || committed.Open || committed.Statements == nil {
		t.Fatalf("Commit() = %+v, %v", committed, err)
	}
	if n := rowCount(t, rt, scope, id); n != 1 {
		t.Fatalf("rows after commit = %d, want 1", n)
	}
	if _, err := rt.Rollback(ctx, scope, id); err != nil {
		t.Fatal(err)
	}

	_, err = rt.SetMode(ctx, scope, id, execution.TxMode("bogus"))
	if !errors.Is(err, execution.ErrInvalidTxMode) {
		t.Fatalf("SetMode(bogus) error = %v, want ErrInvalidTxMode", err)
	}
	auto, err := rt.SetMode(ctx, scope, id, execution.TxModeAuto)
	if err != nil || auto.Mode != execution.TxModeAuto {
		t.Fatalf("SetMode(auto) = %+v, %v", auto, err)
	}
	exec(t, rt, scope, id, "INSERT INTO widgets(name) VALUES ('auto')")
	status, err := rt.Status(ctx, scope, id)
	if err != nil || status.Open || status.PendingStatements != 0 {
		t.Fatalf("Status() after an auto-mode statement = %+v, %v, want nothing pending", status, err)
	}
	if n := rowCount(t, rt, scope, id); n != 2 {
		t.Fatalf("rows after auto-mode insert = %d, want 2", n)
	}
}

func testExecuteReturnsRows(t *testing.T, rt execution.Runtime, fx Fixture, scope execution.Scope) {
	ctx := context.Background()
	id := open(t, rt, scope).ID
	exec(t, rt, scope, id, fx.widgetsDDL())
	exec(t, rt, scope, id, "INSERT INTO widgets(name) VALUES ('a')")
	if _, err := rt.SetMode(ctx, scope, id, execution.TxModeManual); err != nil {
		t.Fatal(err)
	}
	res, err := rt.Execute(ctx, scope, execution.ExecuteRequest{
		SessionID: id, SQL: "SELECT name FROM widgets", Limits: execution.Limits{MaxRows: 10, MaxBytes: 1 << 20}, ReturnsRows: true,
	})
	if err != nil || len(res.Result.Rows) != 1 || res.Result.QueryCursorID != "" || !res.Transaction.Open {
		t.Fatalf("Execute() = %+v, %v, want one row in an open transaction and no cursor", res, err)
	}
}

func testCursorPaging(t *testing.T, rt execution.Runtime, fx Fixture, scope execution.Scope) {
	ctx := context.Background()
	id := open(t, rt, scope).ID
	exec(t, rt, scope, id, fx.widgetsDDL())
	exec(t, rt, scope, id, "INSERT INTO widgets(name) VALUES ('a')")
	exec(t, rt, scope, id, "INSERT INTO widgets(name) VALUES ('b')")

	page := execution.Limits{MaxRows: 1, MaxBytes: 1 << 20}
	query, err := rt.Query(ctx, scope, execution.QueryRequest{
		SessionID: id, SQL: "SELECT id, name FROM widgets ORDER BY id", UseCursor: true, PageSize: 1, Limits: page,
	})
	if err != nil {
		t.Fatal(err)
	}
	if query.Result == nil || query.Exhausted || query.CursorID == "" || len(query.Result.Rows) != 1 {
		t.Fatalf("Query() = %+v, want first page and an opaque cursor", query)
	}
	fetch := func() execution.QueryResult {
		t.Helper()
		out, err := rt.Fetch(ctx, scope, execution.FetchRequest{SessionID: id, CursorID: query.CursorID, PageSize: 1, Limits: page})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	second := fetch()
	if second.Result == nil || second.Exhausted || len(second.Result.Rows) != 1 {
		t.Fatalf("Fetch() = %+v, want second page", second)
	}
	last := fetch()
	if last.Result == nil || !last.Exhausted || len(last.Result.Rows) != 0 {
		t.Fatalf("final Fetch() = %+v, want exhausted empty page", last)
	}

	if err := rt.CloseCursor(ctx, scope, id, query.CursorID); err != nil {
		t.Fatalf("CloseCursor() of an exhausted cursor: %v", err)
	}
	if err := rt.CloseCursor(ctx, scope, id, query.CursorID); err != nil {
		t.Fatalf("repeated CloseCursor(): %v", err)
	}
	_, err = rt.Fetch(ctx, scope, execution.FetchRequest{SessionID: id, CursorID: query.CursorID, PageSize: 1, Limits: page})
	requireCode(t, err, execution.FailureCursorLost)
}

func testMetadata(t *testing.T, rt execution.Runtime, fx Fixture, scope execution.Scope) {
	ctx := context.Background()
	id := open(t, rt, scope).ID

	caps, err := rt.Capabilities(ctx, scope, id)
	if err != nil || caps.Schema == nil {
		t.Fatalf("Capabilities() = %+v, %v", caps, err)
	}
	roots, err := rt.LoadChildren(ctx, scope, id, execution.ChildrenRequest{
		FolderKind: fx.rootFolder(),
		Parents:    []metadata.ScopePath{""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(roots[""]) == 0 {
		t.Fatalf("LoadChildren() = %+v, want at least one root entry", roots)
	}
	for _, c := range roots[""] {
		if c.Name == "" {
			t.Fatalf("child without a name: %+v", c)
		}
	}

	encoded, err := json.Marshal(roots)
	if err != nil {
		t.Fatalf("LoadChildren() result is not serialisable: %v", err)
	}
	var decoded map[metadata.ScopePath][]metadata.Child
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded[""]) != len(roots[""]) {
		t.Fatalf("round trip changed children: %+v -> %+v", roots, decoded)
	}
	for i, c := range roots[""] {
		if decoded[""][i].Name != c.Name {
			t.Fatalf("round trip changed child %d: %q -> %q", i, c.Name, decoded[""][i].Name)
		}
	}
}

func testScopeOpacity(t *testing.T, rt execution.Runtime, fx Fixture, owner, intruder execution.Scope) {
	ctx := context.Background()
	id := open(t, rt, owner).ID
	exec(t, rt, owner, id, fx.widgetsDDL())
	exec(t, rt, owner, id, "INSERT INTO widgets(name) VALUES ('a')")
	exec(t, rt, owner, id, "INSERT INTO widgets(name) VALUES ('b')")

	page := execution.Limits{MaxRows: 1, MaxBytes: 1 << 20}
	query, err := rt.Query(ctx, owner, execution.QueryRequest{
		SessionID: id, SQL: "SELECT id FROM widgets ORDER BY id", UseCursor: true, PageSize: 1, Limits: page,
	})
	if err != nil || query.CursorID == "" {
		t.Fatalf("Query() = %+v, %v", query, err)
	}
	const unknown = execution.SessionID("no-such-session")

	testForeignSessionLooksUnknown(t, rt, intruder, id, unknown)

	fetchReq := func(session execution.SessionID, cursor execution.CursorID) execution.FetchRequest {
		return execution.FetchRequest{SessionID: session, CursorID: cursor, PageSize: 1, Limits: page}
	}
	_, err = rt.Fetch(ctx, intruder, fetchReq(id, query.CursorID))
	_, errUnknown := rt.Fetch(ctx, intruder, fetchReq(unknown, "no-such-cursor"))
	requireSameFailure(t, "Fetch with foreign session and cursor", err, errUnknown, execution.FailureSessionNotFound)

	intruderID := open(t, rt, intruder).ID
	_, err = rt.Fetch(ctx, intruder, fetchReq(intruderID, query.CursorID))
	_, errUnknown = rt.Fetch(ctx, intruder, fetchReq(intruderID, "no-such-cursor"))
	requireSameFailure(t, "Fetch with foreign cursor on own session", err, errUnknown, execution.FailureCursorLost)

	if err := rt.CloseCursor(ctx, intruder, id, query.CursorID); err != nil {
		t.Fatalf("foreign CloseCursor() = %v, want silent no-op", err)
	}
	if err := rt.Close(ctx, intruder, id); err != nil {
		t.Fatalf("foreign Close() = %v, want silent no-op", err)
	}

	next, err := rt.Fetch(ctx, owner, fetchReq(id, query.CursorID))
	if err != nil || next.Result == nil || len(next.Result.Rows) != 1 {
		t.Fatalf("owner Fetch() after foreign attempts = %+v, %v", next, err)
	}
	if n := rowCount(t, rt, owner, id); n != 2 {
		t.Fatalf("owner rows = %d, want 2", n)
	}
}

// testForeignSessionLooksUnknown checks that each call fails the same way for
// another scope's session and for a session that does not exist.
func testForeignSessionLooksUnknown(t *testing.T, rt execution.Runtime, intruder execution.Scope, foreign, unknown execution.SessionID) {
	t.Helper()
	ctx := context.Background()
	probes := []struct {
		name string
		call func(execution.SessionID) error
		want execution.FailureCode
	}{
		{"Get", func(id execution.SessionID) error {
			_, err := rt.Get(ctx, intruder, id)
			return err
		}, execution.FailureSessionNotFound},
		{"Status", func(id execution.SessionID) error {
			_, err := rt.Status(ctx, intruder, id)
			return err
		}, execution.FailureSessionNotFound},
		{"SetMode", func(id execution.SessionID) error {
			_, err := rt.SetMode(ctx, intruder, id, execution.TxModeManual)
			return err
		}, execution.FailureSessionNotFound},
		{"Query", func(id execution.SessionID) error {
			_, err := rt.Query(ctx, intruder, execution.QueryRequest{SessionID: id, SQL: "SELECT 1"})
			return err
		}, execution.FailureSessionNotFound},
		{"Execute", func(id execution.SessionID) error {
			_, err := rt.Execute(ctx, intruder, execution.ExecuteRequest{SessionID: id, SQL: "DELETE FROM widgets"})
			return err
		}, execution.FailureSessionNotFound},
		{"Commit", func(id execution.SessionID) error {
			_, err := rt.Commit(ctx, intruder, id)
			return err
		}, execution.FailureTransactionLost},
		{"Rollback", func(id execution.SessionID) error {
			_, err := rt.Rollback(ctx, intruder, id)
			return err
		}, execution.FailureTransactionLost},
	}
	for _, probe := range probes {
		err := probe.call(foreign)
		requireSameFailure(t, probe.name, err, probe.call(unknown), probe.want)
		if probe.name == "Commit" && !errors.Is(err, execution.ErrTransactionLost) {
			t.Fatalf("foreign Commit() = %v, want ErrTransactionLost", err)
		}
	}
}

func testCancelledCommit(t *testing.T, rt execution.Runtime, fx Fixture, scope execution.Scope) {
	ctx := context.Background()
	id := open(t, rt, scope).ID
	exec(t, rt, scope, id, fx.widgetsDDL())
	if _, err := rt.SetMode(ctx, scope, id, execution.TxModeManual); err != nil {
		t.Fatal(err)
	}
	exec(t, rt, scope, id, "INSERT INTO widgets(name) VALUES ('uncertain')")

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err := rt.Commit(cancelled, scope, id)
	requireCode(t, err, execution.FailureExecutionOutcomeUnknown)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, execution.ErrOutcomeUnknown) {
		t.Fatalf("cancelled Commit() error = %v, want outcome unknown wrapping context cancellation", err)
	}

	status, err := rt.Status(ctx, scope, id)
	if err != nil || !status.Open || status.PendingStatements != 1 {
		t.Fatalf("Status() after cancelled Commit = %+v, %v, want the transaction still open with one pending statement", status, err)
	}
	if _, err := rt.Rollback(ctx, scope, id); err != nil {
		t.Fatalf("Rollback() after cancelled Commit: %v", err)
	}
	if n := rowCount(t, rt, scope, id); n != 0 {
		t.Fatalf("rows after rollback of a cancelled Commit = %d, want 0", n)
	}
}

func testCancelledExecute(t *testing.T, rt execution.Runtime, fx Fixture, scope execution.Scope) {
	ctx := context.Background()
	id := open(t, rt, scope).ID
	exec(t, rt, scope, id, fx.widgetsDDL())

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err := rt.Execute(cancelled, scope, execution.ExecuteRequest{SessionID: id, SQL: "INSERT INTO widgets(name) VALUES ('uncertain')"})
	requireCode(t, err, execution.FailureExecutionOutcomeUnknown)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, execution.ErrOutcomeUnknown) {
		t.Fatalf("cancelled Execute() error = %v, want outcome unknown wrapping context cancellation", err)
	}
}

func testCancelIdle(t *testing.T, rt execution.Runtime, scope execution.Scope) {
	ctx := context.Background()
	id := open(t, rt, scope).ID
	if _, err := rt.SetMode(ctx, scope, id, execution.TxModeManual); err != nil {
		t.Fatal(err)
	}

	if err := rt.Cancel(ctx, scope, id); err != nil {
		t.Fatalf("Cancel() of an idle session: %v", err)
	}
	if err := rt.Cancel(ctx, intruderOf(scope), id); err != nil {
		t.Fatalf("foreign Cancel() = %v, want silent no-op", err)
	}
	if err := rt.Cancel(ctx, scope, "no-such-session"); err != nil {
		t.Fatalf("Cancel() of an unknown session = %v, want silent no-op", err)
	}
	status, err := rt.Status(ctx, scope, id)
	if err != nil || status.Mode != execution.TxModeManual {
		t.Fatalf("Status() after Cancel = %+v, %v, want the session and its mode kept", status, err)
	}
	res, err := rt.Query(ctx, scope, execution.QueryRequest{SessionID: id, SQL: "SELECT 1"})
	if err != nil || res.Result == nil || len(res.Result.Rows) != 1 {
		t.Fatalf("Query() after Cancel = %+v, %v", res, err)
	}
}

func testCancelInTransaction(t *testing.T, rt execution.Runtime, fx Fixture, scope execution.Scope) {
	ctx := context.Background()
	id := open(t, rt, scope).ID
	exec(t, rt, scope, id, fx.widgetsDDL())
	if _, err := rt.SetMode(ctx, scope, id, execution.TxModeManual); err != nil {
		t.Fatal(err)
	}
	kept := "INSERT INTO widgets(name) VALUES ('kept')"
	exec(t, rt, scope, id, kept)

	requireTransactionKept := func(how string) {
		t.Helper()
		status, err := rt.Status(ctx, scope, id)
		if err != nil {
			t.Fatalf("Status() after %s: %v, want the session kept", how, err)
		}
		if !status.Open || len(status.Statements) == 0 || status.Statements[0] != kept {
			t.Fatalf("Status() after %s = %+v, want the transaction still open with %q pending", how, status, kept)
		}
	}

	expiring, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	_, err := rt.Query(expiring, scope, execution.QueryRequest{SessionID: id, SQL: fx.slowQuery()})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("Query() under an expiring context = %v, want a context error", err)
	}
	requireTransactionKept("an expired request context")

	done := make(chan error, 1)
	go func() {
		_, err := rt.Query(ctx, scope, execution.QueryRequest{SessionID: id, SQL: fx.slowQuery()})
		done <- err
	}()
	err = cancelUntilDone(t, rt, scope, id, done)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Query() interrupted by Cancel = %v, want context.Canceled", err)
	}
	requireTransactionKept("Cancel")

	committed, err := rt.Commit(ctx, scope, id)
	if err != nil || committed.Open {
		t.Fatalf("Commit() after cancelled statements = %+v, %v", committed, err)
	}
	if n := rowCount(t, rt, scope, id); n != 1 {
		t.Fatalf("rows after commit = %d, want the one insert made before the cancels", n)
	}
}

// cancelUntilDone keeps calling Cancel until the statement reporting on done
// returns, because a Cancel issued before the statement starts is a no-op.
func cancelUntilDone(t *testing.T, rt execution.Runtime, scope execution.Scope, id execution.SessionID, done <-chan error) error {
	t.Helper()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(30 * time.Second)
	for {
		select {
		case err := <-done:
			return err
		case <-tick.C:
			if err := rt.Cancel(context.Background(), scope, id); err != nil {
				t.Fatalf("Cancel(): %v", err)
			}
		case <-timeout:
			t.Fatal("Cancel() did not interrupt the running statement")
		}
	}
}

func testRevoker(t *testing.T, rt execution.Runtime, scope execution.Scope) {
	ctx := context.Background()
	withAccount := func(suffix string) execution.Scope {
		s := scope
		s.AccountID += "-" + suffix
		return s
	}
	kept := withAccount("kept")
	wsMember := withAccount("ws")
	orgMember := withAccount("org")
	private := withAccount("private")
	keptID := open(t, rt, kept).ID
	wsID := open(t, rt, wsMember).ID
	orgID := open(t, rt, orgMember).ID
	for _, s := range []execution.Scope{kept, private} {
		if _, err := rt.Open(ctx, execution.OpenRequest{Scope: s, Ephemeral: true}); err != nil {
			t.Fatal(err)
		}
	}

	if n, err := rt.CountForConnection(ctx, scope.ConnectionID); err != nil || n != 4 {
		t.Fatalf("CountForConnection() = %d, %v, want 4 accounts", n, err)
	}
	if listed, err := rt.List(ctx, execution.SessionFilter{AccountID: private.AccountID}); err != nil || len(listed) != 0 {
		t.Fatalf("List() = %+v, %v, want no ephemeral session", listed, err)
	}

	before := rt.RevocationCount()
	if n, err := rt.RevokeWorkspaceAccount(ctx, wsMember.WorkspaceID, wsMember.AccountID); err != nil || n != 1 {
		t.Fatalf("RevokeWorkspaceAccount() = %d, %v, want 1", n, err)
	}
	if rt.RevocationCount() == before {
		t.Fatal("RevocationCount() did not change with a revocation")
	}
	_, err := rt.Get(ctx, wsMember, wsID)
	requireCode(t, err, execution.FailureSessionNotFound)

	if n, err := rt.RevokeOrgAccount(ctx, orgMember.OrgID, orgMember.AccountID); err != nil || n != 1 {
		t.Fatalf("RevokeOrgAccount() = %d, %v, want 1", n, err)
	}
	_, err = rt.Get(ctx, orgMember, orgID)
	requireCode(t, err, execution.FailureSessionNotFound)

	if _, err := rt.Get(ctx, kept, keptID); err != nil {
		t.Fatalf("Get() of an unrevoked session: %v", err)
	}
	if n, err := rt.CountForConnection(ctx, scope.ConnectionID); err != nil || n != 2 {
		t.Fatalf("CountForConnection() after account revocations = %d, %v, want 2", n, err)
	}

	if n, err := rt.RevokeConnection(ctx, scope.ConnectionID); err != nil || n != 3 {
		t.Fatalf("RevokeConnection() = %d, %v, want the shared and both ephemeral sessions", n, err)
	}
	_, err = rt.Get(ctx, kept, keptID)
	requireCode(t, err, execution.FailureSessionNotFound)
	if n, err := rt.CountForConnection(ctx, scope.ConnectionID); err != nil || n != 0 {
		t.Fatalf("CountForConnection() after RevokeConnection = %d, %v, want 0", n, err)
	}
	if n, err := rt.RevokeConnection(ctx, scope.ConnectionID); err != nil || n != 0 {
		t.Fatalf("repeated RevokeConnection() = %d, %v, want 0", n, err)
	}
}

func seedWidgets(t *testing.T, rt execution.Runtime, fx Fixture, scope execution.Scope) execution.SessionID {
	t.Helper()
	id := open(t, rt, scope).ID
	exec(t, rt, scope, id, fx.widgetsDDL())
	exec(t, rt, scope, id, "INSERT INTO widgets(name) VALUES ('a')")
	exec(t, rt, scope, id, "INSERT INTO widgets(name) VALUES ('b')")
	return id
}

func testStream(t *testing.T, rt execution.Runtime, fx Fixture, scope execution.Scope) {
	id := seedWidgets(t, rt, fx, scope)
	var buf bytes.Buffer
	res, err := rt.Stream(context.Background(), scope, id, execution.StreamRequest{
		SQL: "SELECT id, name FROM widgets ORDER BY id", Format: resultstream.FormatCSV,
	}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 || strings.TrimSpace(lines[0]) != fx.streamHeader() {
		t.Fatalf("Stream() wrote:\n%s\nwant a header and two rows", buf.String())
	}
	if res.Rows != 2 || res.Bytes != int64(buf.Len()) {
		t.Fatalf("Stream() = %+v for %d bytes written", res, buf.Len())
	}

	_, err = rt.Stream(context.Background(), intruderOf(scope), id, execution.StreamRequest{
		SQL: "SELECT id FROM widgets", Format: resultstream.FormatCSV,
	}, &bytes.Buffer{})
	requireCode(t, err, execution.FailureSessionNotFound)
}

func testStreamLimit(t *testing.T, rt execution.Runtime, fx Fixture, scope execution.Scope) {
	id := seedWidgets(t, rt, fx, scope)
	_, err := rt.Stream(context.Background(), scope, id, execution.StreamRequest{
		SQL: "SELECT id, name FROM widgets ORDER BY id", Format: resultstream.FormatCSV, Limits: execution.Limits{MaxBytes: 5},
	}, &bytes.Buffer{})
	requireCode(t, err, execution.FailureLimitExceeded)
	if !errors.Is(err, execution.ErrLimitExceeded) {
		t.Fatalf("Stream() over the byte limit = %v, want ErrLimitExceeded", err)
	}
	if _, err := rt.Get(context.Background(), scope, id); err != nil {
		t.Fatalf("Get() after a limited stream: %v, want the session kept", err)
	}
}
