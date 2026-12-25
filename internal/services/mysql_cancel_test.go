package services

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	mysqlconfig "github.com/go-sql-driver/mysql"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/settings"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
)

// frozenLink acknowledges a client packet without delivering it to MySQL.
// Other connections, including the one for KILL QUERY, still work.
type frozenLink struct {
	net.Conn
	marker []byte
	hit    chan net.Conn
	frozen *atomic.Bool
}

func (c *frozenLink) Write(p []byte) (int, error) {
	if bytes.Contains(bytes.ToLower(p), c.marker) && c.frozen.CompareAndSwap(false, true) {
		c.hit <- c.Conn
		return len(p), nil
	}
	return c.Conn.Write(p)
}

func frozenMySQL(t *testing.T, dsn, marker string) (*targetFixture, <-chan net.Conn) {
	t.Helper()
	must := mustFor(t)
	cfg, err := mysqlconfig.ParseDSN(dsn)
	must(err)
	hit := make(chan net.Conn, 1)
	var frozen atomic.Bool
	cfg.Net = "frozen-mysql"
	mysqlconfig.RegisterDialContext(cfg.Net, func(ctx context.Context, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		return &frozenLink{conn, []byte(marker), hit, &frozen}, nil
	})
	t.Cleanup(func() { mysqlconfig.DeregisterDialContext(cfg.Net) })
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"mysql", cfg.FormatDSN()}, "mysql")
	_, err = f.deps.DB.DB.NewUpdate().Table("connections").Set("driver = ?", "mysql").Where("id = ?", f.refs["x"].ConnectionID).Exec(t.Context())
	must(err)
	return f, hit
}

func TestMySQLFrozenLink(t *testing.T) {
	container, err := tcmysql.Run(t.Context(), "mysql:8.0.36")
	testcontainers.CleanupContainer(t, container)
	mustFor(t)(err)
	dsn, err := container.ConnectionString(t.Context())
	mustFor(t)(err)
	for _, marker := range []string{"start transaction read only", "freeze_here", "rollback"} {
		t.Run("agent action/"+marker, func(t *testing.T) {
			f, hit := frozenMySQL(t, dsn, marker)
			admin := accountPrincipal(f.alice)
			admin.InstanceAdmin = true
			limit := 1
			_, err := f.svc.Settings.UpdateInstance(t.Context(), admin, settings.UpdateInstanceInput{AgentMaxSessionsPerGrant: &limit})
			mustFor(t)(err)
			p := f.delegate(t, access.CredentialAPIKey)
			f.grants.change(string(access.CredentialAPIKey), func(g *access.Grant) { g.MaxDuration = 2 * time.Second })
			done := f.start(t.Context(), p, "frozen", "SELECT 1 AS freeze_here")
			awaitFrozenLink(t, hit, done, nil)
			f.awaitMySQL(t, "", 0)
			if err := f.run(t.Context(), p, "next", "SELECT 1").err; err != nil {
				t.Fatalf("next agent action: %T", err)
			}
		})
	}
	t.Run("rollback before deadline", func(t *testing.T) {
		f, hit := frozenMySQL(t, dsn, "rollback")
		p := f.delegate(t, access.CredentialAPIKey)
		f.grants.change(string(access.CredentialAPIKey), func(g *access.Grant) { g.MaxDuration = time.Minute })
		done := f.start(t.Context(), p, "frozen", "SELECT 1")
		select {
		case conn := <-hit:
			t.Cleanup(func() { _ = conn.Close() })
		case <-time.After(5 * time.Second):
			t.Fatal("rollback did not start")
		}
		select {
		case out := <-done:
			if out.err == nil {
				t.Fatal("lost rollback reported success")
			}
		case <-time.After(8 * time.Second):
			t.Fatal("rollback waited for the agent action deadline")
		}
	})
	for _, mode := range []execution.TxMode{execution.TxModeAuto, execution.TxModeManual} {
		t.Run(string(mode), func(t *testing.T) {
			f, hit := frozenMySQL(t, dsn, "freeze_here")
			ctx, must := t.Context(), mustFor(t)
			editor, err := f.svc.Query.Connect(ctx, accountPrincipal(f.alice), f.refs["x"])
			must(err)
			_, err = f.runtime.SetMode(ctx, editor.Scope, editor.ID, mode)
			must(err)
			done := make(chan readOutcome, 1)
			go func() {
				_, err := f.runtime.Query(ctx, editor.Scope, execution.QueryRequest{SessionID: editor.ID, SQL: "SELECT 1 AS freeze_here"})
				done <- readOutcome{err: err}
			}()
			awaitFrozenLink(t, hit, done, func() { must(f.runtime.Cancel(ctx, editor.Scope, editor.ID)) })
		})
	}
}

func awaitFrozenLink(t *testing.T, hit <-chan net.Conn, done <-chan readOutcome, cancel func()) {
	t.Helper()
	select {
	case conn := <-hit:
		t.Cleanup(func() { _ = conn.Close() })
	case <-done:
		t.Fatal("statement ended before the link froze")
	case <-time.After(5 * time.Second):
		t.Fatal("link did not freeze")
	}
	if cancel != nil {
		cancel()
	}
	select {
	case out := <-done:
		if !errors.Is(out.err, execution.ErrStopUnconfirmed) {
			t.Fatalf("error = %T, want an unconfirmed stop", out.err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("statement still waiting on the frozen link after 15 seconds")
	}
}
