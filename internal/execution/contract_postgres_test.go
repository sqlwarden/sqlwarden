package execution_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/executiontest"
	"github.com/sqlwarden/internal/execution/resultstream"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/sqlwarden/internal/engine/engines/postgres"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

// postgresProvider resolves every connection id to its own database on one
// server, creating it on first use.
type postgresProvider struct {
	admin   *sql.DB
	baseURL url.URL

	mu      sync.Mutex
	created map[string]bool
}

func postgresDatabase(connectionID string) string {
	return "contract_" + strings.NewReplacer("-", "_").Replace(strings.ToLower(connectionID))
}

func (p *postgresProvider) runningStatements(t testing.TB, scope execution.Scope) int {
	t.Helper()
	var n int
	err := p.admin.QueryRow("SELECT count(*) FROM pg_stat_activity WHERE datname = $1 AND state = 'active'",
		postgresDatabase(scope.ConnectionID)).Scan(&n)
	if err != nil {
		t.Fatalf("pg_stat_activity: %v", err)
	}
	return n
}

func (p *postgresProvider) Resolve(ctx context.Context, ref credentials.ConnectionRef) (credentials.Credentials, error) {
	name := postgresDatabase(ref.ConnectionID)
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.created[name] {
		quoted := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
		if _, err := p.admin.ExecContext(ctx, "CREATE DATABASE "+quoted); err != nil {
			return credentials.Credentials{}, err
		}
		p.created[name] = true
	}
	target := p.baseURL
	target.Path = "/" + name
	return credentials.Credentials{Driver: "postgres", DSN: target.String()}, nil
}

func newPostgresRuntimeFactory(t *testing.T) (func(testing.TB) execution.Runtime, *postgresProvider) {
	t.Helper()
	ctx := context.Background()
	container, err := tcpostgres.Run(ctx,
		"postgres:16-alpine",
		tcpostgres.WithDatabase("contract"),
		tcpostgres.WithUsername("testuser"),
		tcpostgres.WithPassword("testpass"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("start postgres container: %v", err)
	}
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })

	connStr, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	base, err := url.Parse(connStr)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sql.Open("pgx", connStr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })

	provider := &postgresProvider{admin: admin, baseURL: *base, created: map[string]bool{}}
	factory := func(t testing.TB) execution.Runtime {
		r := execution.NewLocal(execution.LocalConfig{
			Credentials: provider,
			Policy:      allowPolicy{},
			IdleTimeout: time.Hour,
		})
		t.Cleanup(r.Shutdown)
		return r
	}
	return factory, provider
}

func TestLocalRuntimeContractPostgres(t *testing.T) {
	factory, provider := newPostgresRuntimeFactory(t)
	executiontest.RunRuntimeContract(t, factory, executiontest.Fixture{
		Scope:      execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: "c1"},
		WidgetsDDL: "CREATE TABLE widgets (id SERIAL PRIMARY KEY, name TEXT)",
		SlowQuery:  "SELECT pg_sleep(600)",
		// The server sends rows in 8 kB blocks, so each row fills more than one.
		SlowPages:       "SELECT i, repeat('x', 10000) AS pad, CASE WHEN i > 3 THEN pg_sleep(600) END AS slept FROM generate_series(1, 5) AS i",
		ManyRows:        "SELECT generate_series(1, 2000000000) AS i",
		ReturningInsert: "INSERT INTO widgets(name) SELECT repeat('x', 5000) FROM generate_series(1, 5000) RETURNING id, name",
		LockingReads: []string{
			"SELECT id, name FROM widgets ORDER BY id FOR UPDATE",
			"SELECT id, name FROM widgets FOR NO KEY UPDATE NOWAIT",
			"SELECT id, name FROM widgets FOR SHARE",
			"SELECT id, name FROM widgets FOR KEY SHARE OF widgets SKIP LOCKED",
			"TABLE widgets FOR UPDATE",
			"WITH w AS (SELECT * FROM widgets FOR UPDATE) SELECT * FROM w;",
		},
		RunningStatements: provider.runningStatements,
	})
}

func TestPostgresFloatResults(t *testing.T) {
	factory, _ := newPostgresRuntimeFactory(t)
	rt := factory(t)
	ctx := t.Context()
	scope := execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: "floats"}
	info, err := rt.Open(ctx, execution.OpenRequest{Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	const sql = "SELECT v::float8 AS f8, v::float4 AS f4 FROM (VALUES ('NaN'), ('Infinity'), ('-Infinity'), ('1.25')) AS readings(v)"
	const want = `[[{"type":"text","text":"NaN"},{"type":"text","text":"NaN"}],[{"type":"text","text":"Infinity"},{"type":"text","text":"Infinity"}],[{"type":"text","text":"-Infinity"},{"type":"text","text":"-Infinity"}],[{"type":"float","float":1.25},{"type":"float","float":1.25}]]`
	for _, paged := range []bool{false, true} {
		q, err := rt.Query(ctx, scope, execution.QueryRequest{SessionID: info.ID, SQL: sql, UseCursor: paged, RequireCursor: paged, PageSize: 2})
		if err != nil {
			t.Fatal(err)
		}
		rows := q.Result.Rows
		if paged {
			page, err := rt.Fetch(ctx, scope, execution.FetchRequest{SessionID: info.ID, CursorID: q.CursorID, PageSize: 3})
			if err != nil {
				t.Fatal(err)
			}
			rows = append(rows, page.Result.Rows...)
		}
		if got, err := json.Marshal(rows); err != nil || string(got) != want {
			t.Fatalf("paged=%t: rows = %s, %v", paged, got, err)
		}
	}
	var csv strings.Builder
	if _, err := rt.Stream(ctx, scope, info.ID, execution.StreamRequest{SQL: sql, Format: resultstream.FormatCSV}, &csv); err != nil {
		t.Fatal(err)
	}
	if csv.String() != "f8,f4\nNaN,NaN\nInfinity,Infinity\n-Infinity,-Infinity\n1.25,1.25\n" {
		t.Fatalf("CSV = %q", csv.String())
	}
}

func TestCancelledExplainKeepsPostgresTransaction(t *testing.T) {
	factory, _ := newPostgresRuntimeFactory(t)
	rt := factory(t)
	ctx := context.Background()
	scope := execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: "explain-cancel"}
	info, err := rt.Open(ctx, execution.OpenRequest{Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	id := info.ID
	if _, err := rt.Execute(ctx, scope, execution.ExecuteRequest{SessionID: id, SQL: "CREATE TABLE widgets (id int)"}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.SetMode(ctx, scope, id, execution.TxModeManual); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Execute(ctx, scope, execution.ExecuteRequest{SessionID: id, SQL: "INSERT INTO widgets VALUES (1)"}); err != nil {
		t.Fatal(err)
	}

	expiring, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	plan := explain.Plan{Statement: "EXPLAIN (ANALYZE, FORMAT TEXT) SELECT pg_sleep(600)"}
	if _, err := rt.Query(expiring, scope, execution.QueryRequest{SessionID: id, Explain: &plan}); err == nil {
		t.Fatal("cancelled EXPLAIN ANALYZE returned no error")
	}

	res, err := rt.Query(ctx, scope, execution.QueryRequest{SessionID: id, SQL: "SELECT id FROM widgets"})
	if err != nil {
		t.Fatalf("Query after cancelled EXPLAIN: %v, want the transaction usable", err)
	}
	if len(res.Result.Rows) != 1 {
		t.Fatalf("rows after cancelled EXPLAIN = %d, want 1", len(res.Result.Rows))
	}
	if status, err := rt.Commit(ctx, scope, id); err != nil || status.Open {
		t.Fatalf("Commit after cancelled EXPLAIN = %+v, %v", status, err)
	}
}

// A SELECT can change data through a function. Stopping it before it has
// finished undoes that, and only that.
func TestClosedCursorAndDataChangingFunction(t *testing.T) {
	factory, _ := newPostgresRuntimeFactory(t)
	rt := factory(t)

	type finish func(s archiveSession, cursorID execution.CursorID) error
	closeCursor := func(s archiveSession, cursorID execution.CursorID) error {
		return rt.CloseCursor(context.Background(), s.scope, s.id, cursorID)
	}
	later := func(next finish) finish {
		return func(s archiveSession, cursorID execution.CursorID) error {
			time.Sleep(200 * time.Millisecond) // the server finishes two rows by then
			return next(s, cursorID)
		}
	}
	commitOnly := func(archiveSession, execution.CursorID) error { return nil }
	nextStatement := func(s archiveSession, _ execution.CursorID) error {
		_, err := rt.Query(context.Background(), s.scope, execution.QueryRequest{SessionID: s.id, SQL: "SELECT 1"})
		return err
	}
	tests := []struct {
		name   string
		mode   execution.TxMode
		orders int
		finish finish
		kept   bool
	}{
		{"close", execution.TxModeAuto, 5000, closeCursor, false},
		{"close", execution.TxModeManual, 5000, closeCursor, false},
		{"close after the statement ended", execution.TxModeAuto, 2, later(closeCursor), true},
		{"close after the statement ended", execution.TxModeManual, 2, later(closeCursor), true},
		{"commit", execution.TxModeManual, 5000, commitOnly, false},
		{"next statement", execution.TxModeManual, 5000, nextStatement, false},
		{"commit after the statement ended", execution.TxModeManual, 2, later(commitOnly), true},
		{"next statement after the statement ended", execution.TxModeManual, 2, later(nextStatement), true},
	}
	for i, tt := range tests {
		t.Run(string(tt.mode)+"/"+tt.name, func(t *testing.T) {
			s := newArchiveSession(t, rt, fmt.Sprintf("archive-%d", i), tt.mode)
			if err := tt.finish(s, s.openArchiveCursor(t, tt.orders)); err != nil {
				t.Fatal(err)
			}
			if tt.mode == execution.TxModeManual {
				if status, err := rt.Commit(context.Background(), s.scope, s.id); err != nil || status.Open {
					t.Fatalf("Commit() = %+v, %v", status, err)
				}
			}
			want := int64(1)
			if tt.kept {
				want += int64(tt.orders)
			}
			res, err := rt.Query(context.Background(), s.scope, execution.QueryRequest{SessionID: s.id, SQL: "SELECT count(*) FROM archived"})
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Result.Rows[0][0].Integer; got != want {
				t.Fatalf("archived orders = %d, want %d", got, want)
			}
		})
	}
}

// archiveSession is a session on a database with a function that archives an
// order. One order is archived before the test opens a cursor.
type archiveSession struct {
	rt    execution.Runtime
	scope execution.Scope
	id    execution.SessionID
}

func newArchiveSession(t *testing.T, rt execution.Runtime, connectionID string, mode execution.TxMode) archiveSession {
	t.Helper()
	ctx := context.Background()
	scope := execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: connectionID}
	info, err := rt.Open(ctx, execution.OpenRequest{Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	run := func(sql string) {
		t.Helper()
		if _, err := rt.Execute(ctx, scope, execution.ExecuteRequest{SessionID: info.ID, SQL: sql}); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	run("CREATE TABLE archived (id int)")
	// The server sends rows in 8 kB blocks, so each row fills more than one.
	run(`CREATE FUNCTION archive_order(id int) RETURNS text LANGUAGE plpgsql AS
		$$ BEGIN INSERT INTO archived VALUES (id); RETURN repeat('x', 10000); END $$`)
	if _, err := rt.SetMode(ctx, scope, info.ID, mode); err != nil {
		t.Fatal(err)
	}
	run("INSERT INTO archived VALUES (0)")
	return archiveSession{rt: rt, scope: scope, id: info.ID}
}

func (s archiveSession) openArchiveCursor(t *testing.T, orders int) execution.CursorID {
	t.Helper()
	query, err := s.rt.Query(context.Background(), s.scope, execution.QueryRequest{
		SessionID: s.id, UseCursor: true, PageSize: 1,
		SQL: fmt.Sprintf("SELECT archive_order(i) FROM generate_series(1, %d) AS i", orders),
	})
	if err != nil || query.CursorID == "" {
		t.Fatalf("Query() = %+v, %v, want an open cursor", query, err)
	}
	return query.CursorID
}
