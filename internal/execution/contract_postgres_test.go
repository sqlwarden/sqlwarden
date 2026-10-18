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

func (p *postgresProvider) Resolve(ctx context.Context, ref credentials.ConnectionRef) (credentials.Credentials, error) {
	name := "contract_" + strings.NewReplacer("-", "_").Replace(strings.ToLower(ref.ConnectionID))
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

func TestLocalRuntimeContractPostgres(t *testing.T) {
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
	executiontest.RunRuntimeContract(t, factory, executiontest.Fixture{
		Scope:      execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: "c1"},
		WidgetsDDL: "CREATE TABLE widgets (id SERIAL PRIMARY KEY, name TEXT)",
		SlowQuery:  "SELECT pg_sleep(600)",
	})
}
