package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/executiontest"
)

type allowPolicy struct{}

func (allowPolicy) Check(context.Context, string, string) error { return nil }

// contractProvider resolves every connection id to its own database on the
// test server, creating it on first use.
type contractProvider struct {
	admin *sql.DB
	base  *url.URL

	mu      sync.Mutex
	created map[string]bool
}

func contractDatabase(connectionID string) string {
	return "contract_" + strings.NewReplacer("-", "_", " ", "_").Replace(strings.ToLower(connectionID))
}

func (p *contractProvider) runningStatements(t testing.TB, scope execution.Scope) int {
	t.Helper()
	var n int
	err := p.admin.QueryRow(`SELECT COUNT(*) FROM sys.dm_exec_requests r
		JOIN sys.dm_exec_sessions s ON s.session_id = r.session_id
		WHERE s.is_user_process = 1 AND r.database_id = DB_ID(@p1)`,
		contractDatabase(scope.ConnectionID)).Scan(&n)
	if err != nil {
		t.Fatalf("sys.dm_exec_requests: %v", err)
	}
	return n
}

func (p *contractProvider) Resolve(ctx context.Context, ref credentials.ConnectionRef) (credentials.Credentials, error) {
	name := contractDatabase(ref.ConnectionID)
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.created[name] {
		// A run with -count finds the databases of the run before it.
		if _, err := p.admin.ExecContext(ctx, `IF DB_ID('`+name+`') IS NOT NULL BEGIN
				ALTER DATABASE [`+name+`] SET SINGLE_USER WITH ROLLBACK IMMEDIATE;
				DROP DATABASE [`+name+`];
			END;
			CREATE DATABASE [`+name+`]`); err != nil {
			return credentials.Credentials{}, err
		}
		p.created[name] = true
	}
	target := *p.base
	query := target.Query()
	query.Set("database", name)
	target.RawQuery = query.Encode()
	return credentials.Credentials{Driver: "sqlserver", DSN: target.String()}, nil
}

func newContractProvider(t *testing.T) *contractProvider {
	t.Helper()
	base, err := url.Parse(testDSN)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sql.Open("sqlserver", testDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	return &contractProvider{admin: admin, base: base, created: map[string]bool{}}
}

// slowPagesStatement returns three rows at once and then runs for a long time.
// The server sends rows in 4 kB packets, so each row fills more than one.
const slowPagesStatement = "SELECT n, REPLICATE('x', 8000) AS pad FROM (VALUES (1), (2), (3)) AS v(n) " +
	"UNION ALL SELECT COUNT_BIG(*), 'last' FROM sys.all_objects a, sys.all_objects b, sys.all_objects c, sys.all_objects d OPTION (MAXDOP 1)"

// returningInsert returns more data than the server can send before it is read.
const returningInsert = "INSERT INTO widgets(name) OUTPUT inserted.id, inserted.name " +
	"SELECT TOP (5000) REPLICATE('x', 5000) FROM sys.all_objects a, sys.all_objects b"

func TestLocalRuntimeContract(t *testing.T) {
	provider := newContractProvider(t)
	factory := func(t testing.TB) execution.Runtime {
		r := execution.NewLocal(execution.LocalConfig{
			Credentials: provider,
			Policy:      allowPolicy{},
			IdleTimeout: time.Hour,
		})
		t.Cleanup(r.Shutdown)
		return r
	}
	executiontest.RunRuntimeContract(t, factory, executiontest.Fixture{
		Scope:           execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: "c1"},
		WidgetsDDL:      "CREATE TABLE widgets (id INT IDENTITY(1,1) PRIMARY KEY, name VARCHAR(MAX))",
		SlowQuery:       slowStatement,
		SlowPages:       slowPagesStatement,
		ManyRows:        manyRowsStatement,
		ReturningInsert: returningInsert,
		LockingReads: []string{
			"SELECT id, name FROM widgets WITH (UPDLOCK) ORDER BY id",
			"SELECT id, name FROM widgets WITH (HOLDLOCK)",
		},
		Explain:           explainPlan(t, "SELECT 1"),
		RunningStatements: provider.runningStatements,
	})
	t.Run("XACT_ABORT", func(t *testing.T) { testXactAbort(t, factory(t)) })
	t.Run("limits of an open session", func(t *testing.T) { testLimitsOfOpenSession(t, factory(t)) })
	t.Run("SELECT INTO rolls back", func(t *testing.T) {
		rt := factory(t)
		s := newContractSession(t, rt, "select-into", "")
		s.exec(t, "SELECT id INTO widgets_copy FROM widgets")
		if _, err := rt.Rollback(context.Background(), s.scope, s.id); err != nil {
			t.Fatal(err)
		}
		s.exec(t, "SELECT 1 AS id INTO widgets_copy")
		s.requireWidgets(t, 0)
	})
	t.Run("cancelled explain", func(t *testing.T) { testCancelledExplain(t, factory(t), provider) })
}

// testLimitsOfOpenSession checks that a statement uses the limits of its own
// request, also when they differ from the ones the session was opened with.
func testLimitsOfOpenSession(t *testing.T, rt execution.Runtime) {
	ctx := context.Background()
	for _, tt := range []struct {
		name    string
		mode    execution.TxMode
		setting string
	}{
		{"auto", execution.TxModeAuto, ""},
		{"manual", execution.TxModeManual, ""},
		{"manual with XACT_ABORT", execution.TxModeManual, xactAbortOn},
	} {
		t.Run(tt.name, func(t *testing.T) {
			scope := execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: "limits-" + tt.name}
			info, err := rt.Open(ctx, execution.OpenRequest{Scope: scope, Limits: execution.Limits{MaxRows: 6, MaxBytes: 60}})
			if err != nil {
				t.Fatal(err)
			}
			s := contractSession{rt: rt, scope: scope, id: info.ID}
			s.exec(t, "CREATE TABLE widgets (id INT IDENTITY(1,1) PRIMARY KEY, name VARCHAR(MAX))")
			if _, err := rt.SetMode(ctx, scope, s.id, tt.mode); err != nil {
				t.Fatal(err)
			}
			if tt.setting != "" {
				s.exec(t, tt.setting)
			}
			s.exec(t, "INSERT INTO widgets(name) VALUES ('kept')")

			t.Run("read", s.testReadLimits)
			t.Run("explain", s.testExplainLimits)
			t.Run("write", s.testWriteLimits)

			if tt.mode == execution.TxModeManual {
				if status := s.status(t); !status.Open {
					t.Fatalf("Status() = %+v, want the transaction open", status)
				}
				if _, err := rt.Commit(ctx, scope, s.id); err != nil {
					t.Fatal(err)
				}
			}
			s.requireWidgets(t, 1+3+executiontest.ReturningInsertRows)
		})
	}
}

func (s contractSession) testReadLimits(t *testing.T) {
	ctx := context.Background()
	const letters = "ABCDEFGH"
	const sql = "SELECT REPLICATE(CHAR(64 + n), 10) AS pad FROM (VALUES (1), (2), (3), (4), (5), (6), (7), (8)) AS v(n) ORDER BY n"
	for _, tt := range []struct {
		name   string
		limits execution.Limits
		rows   int
		reason string
	}{
		{"fewer rows", execution.Limits{MaxRows: 3, MaxBytes: 1000}, 3, cursor.TruncationReasonMaxRows},
		{"fewer bytes", execution.Limits{MaxRows: 100, MaxBytes: 25}, 2, cursor.TruncationReasonMaxBytes},
		{"more of both", execution.Limits{MaxRows: 100, MaxBytes: 1000}, 8, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			query, err := s.rt.Query(ctx, s.scope, execution.QueryRequest{SessionID: s.id, SQL: sql, Limits: tt.limits})
			if err != nil {
				t.Fatal(err)
			}
			executed, err := s.rt.Execute(ctx, s.scope, execution.ExecuteRequest{SessionID: s.id, SQL: sql, Limits: tt.limits, ReturnsRows: true})
			if err != nil {
				t.Fatal(err)
			}
			for call, rs := range map[string]*result.ResultSet{"Query": query.Result, "Execute": executed.Result} {
				if len(rs.Rows) != tt.rows || rs.Truncated != (tt.reason != "") || rs.TruncationReason != tt.reason {
					t.Fatalf("%s() = %d rows, truncated %v %q, want %d rows, %q", call, len(rs.Rows), rs.Truncated, rs.TruncationReason, tt.rows, tt.reason)
				}
				for i, row := range rs.Rows {
					if want := strings.Repeat(letters[i:i+1], 10); row[0].Text != want {
						t.Errorf("%s() row %d = %q, want %q", call, i, row[0].Text, want)
					}
				}
			}
		})
	}
}

func (s contractSession) testExplainLimits(t *testing.T) {
	plan := explainPlan(t, "SELECT id FROM widgets")
	for maxBytes, reason := range map[int64]string{1: cursor.TruncationReasonMaxBytes, 1 << 20: ""} {
		res, err := s.rt.Execute(context.Background(), s.scope, execution.ExecuteRequest{
			SessionID: s.id, Explain: &plan, Limits: execution.Limits{MaxRows: 100, MaxBytes: maxBytes},
		})
		if err != nil {
			t.Fatal(err)
		}
		if rs := res.Result; rs.TruncationReason != reason || (len(rs.Rows) == 0) != (reason != "") {
			t.Errorf("explain within %d bytes = %d rows, %q, want %q", maxBytes, len(rs.Rows), rs.TruncationReason, reason)
		}
	}
	s.requireWidgets(t, 1)
}

func (s contractSession) testWriteLimits(t *testing.T) {
	ctx := context.Background()
	oneRow := execution.Limits{MaxRows: 1, MaxBytes: 1 << 20}
	res, err := s.rt.Execute(ctx, s.scope, execution.ExecuteRequest{
		SessionID: s.id, SQL: "INSERT INTO widgets(name) VALUES ('a'), ('b'), ('c')", Limits: oneRow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if affected := res.Result.RowsAffected; affected == nil || *affected != 3 {
		t.Fatalf("Execute() = %+v, want 3 affected rows", res.Result)
	}
	res, err = s.rt.Execute(ctx, s.scope, execution.ExecuteRequest{SessionID: s.id, SQL: returningInsert, Limits: oneRow, ReturnsRows: true})
	if err != nil {
		t.Fatal(err)
	}
	if rs := res.Result; len(rs.Rows) != 1 || rs.TruncationReason != cursor.TruncationReasonMaxRows {
		t.Fatalf("Execute() = %d rows, %q, want one row of a truncated result", len(rs.Rows), rs.TruncationReason)
	}
	s.requireWidgets(t, 1+3+executiontest.ReturningInsertRows)
}

// openCursor opens a cursor on sql and reads only its first row.
func (s contractSession) openCursor(t *testing.T, sql string) execution.CursorID {
	t.Helper()
	query, err := s.rt.Query(context.Background(), s.scope, execution.QueryRequest{SessionID: s.id, SQL: sql, UseCursor: true, PageSize: 1})
	if err != nil || query.CursorID == "" {
		t.Fatalf("Query() = %+v, %v, want an open cursor", query, err)
	}
	return query.CursorID
}

func explainPlan(t *testing.T, query string) explain.Plan {
	t.Helper()
	plan, err := (&Driver{}).Explain(query, explain.ModePlain)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

type contractSession struct {
	rt    execution.Runtime
	scope execution.Scope
	id    execution.SessionID
}

func (s contractSession) exec(t *testing.T, sql string) {
	t.Helper()
	if _, err := s.rt.Execute(context.Background(), s.scope, execution.ExecuteRequest{SessionID: s.id, SQL: sql}); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func (s contractSession) status(t *testing.T) execution.TxStatus {
	t.Helper()
	status, err := s.rt.Status(context.Background(), s.scope, s.id)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func (s contractSession) requireWidgets(t *testing.T, want int64) {
	t.Helper()
	res, err := s.rt.Query(context.Background(), s.scope, execution.QueryRequest{SessionID: s.id, SQL: "SELECT COUNT_BIG(*) FROM widgets"})
	if err != nil || len(res.Result.Rows) != 1 {
		t.Fatalf("Query() = %+v, %v", res, err)
	}
	if got := res.Result.Rows[0][0].Integer; got != want {
		t.Fatalf("widgets = %d, want %d", got, want)
	}
}

// newContractSession opens a session in manual commit mode whose transaction
// holds one insert.
func newContractSession(t *testing.T, rt execution.Runtime, connectionID, setting string) contractSession {
	t.Helper()
	ctx := context.Background()
	scope := execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: connectionID}
	info, err := rt.Open(ctx, execution.OpenRequest{Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	s := contractSession{rt: rt, scope: scope, id: info.ID}
	s.exec(t, "CREATE TABLE widgets (id INT IDENTITY(1,1) PRIMARY KEY, name VARCHAR(MAX))")
	if _, err := rt.SetMode(ctx, scope, s.id, execution.TxModeManual); err != nil {
		t.Fatal(err)
	}
	if setting != "" {
		s.exec(t, xactAbortOn)
	}
	s.exec(t, "INSERT INTO widgets(name) VALUES ('kept')")
	return s
}

const (
	xactAbortOn = "SET XACT_ABORT ON"
	// xactLongRead still runs when it is closed, and then ends by itself.
	xactLongRead = "SELECT TOP (1000000) a.object_id FROM sys.all_objects a, sys.all_objects b, sys.all_objects c OPTION (MAXDOP 1)"
)

// While XACT_ABORT is on, SQL Server rolls the whole transaction back when it
// stops a statement. A cancel by the user must then not leave a transaction
// that looks open, and SQLWarden's own stops must not happen at all.
func testXactAbort(t *testing.T, rt execution.Runtime) {
	ctx := context.Background()
	t.Run("a cancel closes the transaction", func(t *testing.T) {
		s := newContractSession(t, rt, "xact-cancel", xactAbortOn)
		cancelled, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		_, err := rt.Query(cancelled, s.scope, execution.QueryRequest{SessionID: s.id, SQL: slowStatement})
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, execution.ErrStopUnconfirmed) {
			t.Fatalf("Query() = %v, want a confirmed stop", err)
		}
		var interrupted *execution.InterruptedError
		if !errors.As(err, &interrupted) || !interrupted.TransactionRolledBack || interrupted.SessionClosed {
			t.Fatalf("Query() = %#v, want it to say that only the transaction ended", err)
		}
		if status := s.status(t); status.Open || status.PendingStatements != 0 || status.Mode != execution.TxModeManual {
			t.Fatalf("Status() = %+v, want no open transaction", status)
		}
		if _, err := rt.Commit(ctx, s.scope, s.id); !errors.Is(err, execution.ErrNoOpenTransaction) {
			t.Fatalf("Commit() = %v, want ErrNoOpenTransaction", err)
		}
		s.requireWidgets(t, 0)
	})

	t.Run("a cancel stops a truncated result that is read to its end", func(t *testing.T) {
		s := newContractSession(t, rt, "xact-cancel-truncated", xactAbortOn)
		cancelled, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		_, err := rt.Query(cancelled, s.scope, execution.QueryRequest{SessionID: s.id, SQL: slowPagesStatement, Limits: execution.Limits{MaxRows: 1}})
		var interrupted *execution.InterruptedError
		if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &interrupted) || !interrupted.TransactionRolledBack || interrupted.SessionClosed {
			t.Fatalf("Query() = %#v, want a stop that ended only the transaction", err)
		}
		s.requireWidgets(t, 0)
	})

	t.Run("a rollback stops a half-read result", func(t *testing.T) {
		s := newContractSession(t, rt, "xact-rollback", xactAbortOn)
		s.openCursor(t, slowPagesStatement)
		if status, err := rt.Rollback(ctx, s.scope, s.id); err != nil || status.Open {
			t.Fatalf("Rollback() = %+v, %v", status, err)
		}
		s.requireWidgets(t, 0)
	})
	testXactAbortKeepsTransaction(t, rt)
}

// testXactAbortKeepsTransaction checks everything that ends a half-read result
// without the user asking to stop a statement.
func testXactAbortKeepsTransaction(t *testing.T, rt execution.Runtime) {
	ctx := context.Background()
	for _, tt := range []struct {
		name    string
		widgets int64
		finish  func(t *testing.T, s contractSession, id execution.CursorID)
	}{
		{"closing a result", 1, func(t *testing.T, s contractSession, id execution.CursorID) {
			if err := rt.CloseCursor(ctx, s.scope, s.id, id); err != nil {
				t.Fatal(err)
			}
		}},
		{"closing a result while its pages load", 1, func(t *testing.T, s contractSession, id execution.CursorID) {
			fetched := make(chan error, 1)
			go func() {
				// One page loads too fast to be hit by the close.
				for {
					page, err := rt.Fetch(ctx, s.scope, execution.FetchRequest{SessionID: s.id, CursorID: id, PageSize: 1000})
					if err != nil || page.Exhausted {
						fetched <- err
						return
					}
				}
			}()
			time.Sleep(20 * time.Millisecond)
			if err := rt.CloseCursor(ctx, s.scope, s.id, id); err != nil {
				t.Fatal(err)
			}
			// The close can also land between two pages.
			if err := <-fetched; !errors.Is(err, context.Canceled) && !errors.Is(err, execution.ErrCursorLost) {
				t.Fatalf("Fetch() of a cursor closed meanwhile = %v, want context.Canceled or ErrCursorLost", err)
			}
		}},
		{"another statement", 2, func(t *testing.T, s contractSession, _ execution.CursorID) {
			s.exec(t, "INSERT INTO widgets(name) VALUES ('later')")
		}},
		{"a commit", 1, func(*testing.T, contractSession, execution.CursorID) {}},
	} {
		t.Run(tt.name+" keeps the transaction", func(t *testing.T) {
			s := newContractSession(t, rt, "xact-"+tt.name, xactAbortOn)
			tt.finish(t, s, s.openCursor(t, xactLongRead))
			if status := s.status(t); !status.Open {
				t.Fatalf("Status() = %+v, want the transaction open", status)
			}
			if _, err := rt.Commit(ctx, s.scope, s.id); err != nil {
				t.Fatalf("Commit() = %v", err)
			}
			s.requireWidgets(t, tt.widgets)
		})
	}
	for name, limits := range map[string]execution.Limits{"rows": {MaxRows: 1}, "bytes": {MaxBytes: 10}} {
		t.Run("a result truncated by "+name+" keeps the transaction", func(t *testing.T) {
			s := newContractSession(t, rt, "xact-truncated-"+name, xactAbortOn)
			res, err := rt.Query(ctx, s.scope, execution.QueryRequest{SessionID: s.id, SQL: xactLongRead, Limits: limits})
			if err != nil {
				t.Fatal(err)
			}
			if !res.Result.Truncated {
				t.Fatalf("Query() = %d rows, want a truncated result", len(res.Result.Rows))
			}
			if _, err := rt.Commit(ctx, s.scope, s.id); err != nil {
				t.Fatalf("Commit() = %v", err)
			}
			s.requireWidgets(t, 1)
		})
	}
}

// SHOWPLAN_XML makes the server describe statements instead of running them, so
// a cancelled explain must switch it off again.
func testCancelledExplain(t *testing.T, rt execution.Runtime, provider *contractProvider) {
	ctx := context.Background()
	for _, mode := range []execution.TxMode{execution.TxModeAuto, execution.TxModeManual} {
		t.Run(string(mode), func(t *testing.T) {
			s := newContractSession(t, rt, "explain-"+string(mode), "")
			if _, err := rt.Commit(ctx, s.scope, s.id); err != nil {
				t.Fatal(err)
			}
			if _, err := rt.SetMode(ctx, s.scope, s.id, mode); err != nil {
				t.Fatal(err)
			}
			s.exec(t, "INSERT INTO widgets(name) VALUES ('second')")

			// Compiling the statement waits for this lock.
			lock, err := provider.admin.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = lock.Rollback() }()
			if _, err := lock.Exec("CREATE TABLE [" + contractDatabase(s.scope.ConnectionID) + "].dbo.locked (id INT)"); err != nil {
				t.Fatal(err)
			}
			plan := explainPlan(t, "SELECT id FROM dbo.locked")
			cancelled, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			defer cancel()
			_, err = rt.Execute(cancelled, s.scope, execution.ExecuteRequest{SessionID: s.id, Explain: &plan})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Execute() = %v, want the explain interrupted", err)
			}
			if err := lock.Rollback(); err != nil {
				t.Fatal(err)
			}
			s.exec(t, "INSERT INTO widgets(name) VALUES ('third')")
			s.requireWidgets(t, 3)
			if mode == execution.TxModeManual {
				if _, err := rt.Commit(ctx, s.scope, s.id); err != nil {
					t.Fatal(err)
				}
				s.requireWidgets(t, 3)
			}
		})
	}
}
