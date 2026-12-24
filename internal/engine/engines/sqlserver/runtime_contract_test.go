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
	"github.com/sqlwarden/internal/engine/explain"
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
		Scope:      execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: "c1"},
		WidgetsDDL: "CREATE TABLE widgets (id INT IDENTITY(1,1) PRIMARY KEY, name VARCHAR(MAX))",
		SlowQuery:  slowStatement,
		SlowPages:  slowPagesStatement,
		ManyRows:   manyRowsStatement,
		ReturningInsert: "INSERT INTO widgets(name) OUTPUT inserted.id, inserted.name " +
			"SELECT TOP (5000) REPLICATE('x', 5000) FROM sys.all_objects a, sys.all_objects b",
		LockingReads: []string{
			"SELECT id, name FROM widgets WITH (UPDLOCK) ORDER BY id",
			"SELECT id, name FROM widgets WITH (HOLDLOCK)",
		},
		Explain:           explainPlan(t, "SELECT 1"),
		RunningStatements: provider.runningStatements,
	})
	t.Run("XACT_ABORT", func(t *testing.T) { testXactAbort(t, factory(t)) })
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
	t.Run("a truncated result keeps the transaction", func(t *testing.T) {
		s := newContractSession(t, rt, "xact-truncated", xactAbortOn)
		res, err := rt.Query(ctx, s.scope, execution.QueryRequest{SessionID: s.id, SQL: xactLongRead, Limits: execution.Limits{MaxBytes: 10}})
		if err != nil {
			t.Fatalf("Query() = %+v, %v", res, err)
		}
		if _, err := rt.Commit(ctx, s.scope, s.id); err != nil {
			t.Fatalf("Commit() = %v", err)
		}
		s.requireWidgets(t, 1)
	})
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
