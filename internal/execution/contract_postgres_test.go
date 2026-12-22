package execution_test

import (
	"context"
	"database/sql"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/executiontest"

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
		SlowPages:         "SELECT i, repeat('x', 10000) AS pad, CASE WHEN i > 3 THEN pg_sleep(600) END AS slept FROM generate_series(1, 5) AS i",
		RunningStatements: provider.runningStatements,
	})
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
