package execution_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	mysqlconfig "github.com/go-sql-driver/mysql"
	"github.com/moby/moby/api/types/network"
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

func mysqlDatabase(connectionID string) string {
	return "contract_" + strings.NewReplacer("-", "_").Replace(strings.ToLower(connectionID))
}

func (p *mysqlProvider) runningStatements(t testing.TB, scope execution.Scope) int {
	t.Helper()
	var n int
	err := p.admin.QueryRow("SELECT COUNT(*) FROM information_schema.processlist WHERE DB = ? AND COMMAND <> 'Sleep'",
		mysqlDatabase(scope.ConnectionID)).Scan(&n)
	if err != nil {
		t.Fatalf("processlist: %v", err)
	}
	return n
}

func (p *mysqlProvider) Resolve(ctx context.Context, ref credentials.ConnectionRef) (credentials.Credentials, error) {
	name := mysqlDatabase(ref.ConnectionID)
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
			wait.ForSQL("3306/tcp", "mysql", func(host string, port network.Port) string {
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
		// The server sends rows in 16 kB blocks, so each row fills more than one.
		SlowPages: "SELECT i, REPEAT('x', 20000) AS pad, IF(i > 3, SLEEP(600), 0) AS slept FROM (SELECT 1 AS i UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4 UNION ALL SELECT 5) AS numbers",
		// Without the hint the join builds hash tables on disk before its first row.
		ManyRows: "WITH d AS (SELECT 0 AS n UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4 UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9) " +
			"SELECT /*+ NO_BNL() */ a.n FROM d a, d b, d c, d e, d f, d g, d h, d i, d j, d k",
		LockingReads: []string{
			"SELECT id, name FROM widgets ORDER BY id FOR UPDATE",
			"SELECT id, name FROM widgets FOR UPDATE NOWAIT",
			"SELECT id, name FROM widgets FOR SHARE OF widgets SKIP LOCKED",
			"SELECT id, name FROM widgets LOCK IN SHARE MODE",
			"(SELECT id, name FROM widgets) FOR UPDATE",
			"SELECT * FROM (SELECT * FROM widgets FOR UPDATE) AS w;",
		},
		RunningStatements: provider.runningStatements,
	})
}
