package execution_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/go-connections/nat"
	mysqlconfig "github.com/go-sql-driver/mysql"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/executiontest"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	_ "github.com/sqlwarden/internal/engine/engines/mysql"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
)

const mysqlContractPassword = "testpass"

// mysqlProvider resolves every connection id to its own database on one
// server, creating it on first use.
type mysqlProvider struct {
	admin *sql.DB
	base  *mysqlconfig.Config

	mu      sync.Mutex
	created map[string]bool
}

func (p *mysqlProvider) Resolve(ctx context.Context, ref credentials.ConnectionRef) (credentials.Credentials, error) {
	name := "contract_" + strings.NewReplacer("-", "_").Replace(strings.ToLower(ref.ConnectionID))
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.created[name] {
		if _, err := p.admin.ExecContext(ctx, "CREATE DATABASE `"+name+"`"); err != nil {
			return credentials.Credentials{}, err
		}
		if _, err := p.admin.ExecContext(ctx, "GRANT ALL ON `"+name+"`.* TO 'testuser'@'%'"); err != nil {
			return credentials.Credentials{}, err
		}
		p.created[name] = true
	}
	target := p.base.Clone()
	target.DBName = name
	return credentials.Credentials{Driver: "mysql", DSN: target.FormatDSN()}, nil
}

func TestLocalRuntimeContractMySQL(t *testing.T) {
	ctx := context.Background()
	container, err := tcmysql.Run(ctx,
		"mysql:8.0.36",
		tcmysql.WithDatabase("contract"),
		tcmysql.WithUsername("testuser"),
		tcmysql.WithPassword(mysqlContractPassword),
		testcontainers.WithWaitStrategy(
			wait.ForSQL("3306/tcp", "mysql", func(host string, port nat.Port) string {
				return fmt.Sprintf("testuser:%s@tcp(%s:%s)/contract", mysqlContractPassword, host, port.Port())
			}).WithStartupTimeout(90*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("start mysql container: %v", err)
	}
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })

	connStr, err := container.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	base, err := mysqlconfig.ParseDSN(connStr)
	if err != nil {
		t.Fatal(err)
	}
	adminConfig := base.Clone()
	adminConfig.User = "root"
	adminConfig.Passwd = mysqlContractPassword
	admin, err := sql.Open("mysql", adminConfig.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })

	provider := &mysqlProvider{admin: admin, base: base, created: map[string]bool{}}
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
		WidgetsDDL: "CREATE TABLE widgets (id INT AUTO_INCREMENT PRIMARY KEY, name TEXT)",
		SlowQuery:  "SELECT SLEEP(600) FROM (SELECT 1 UNION ALL SELECT 2) AS two",
	})
}
