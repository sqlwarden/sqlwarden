package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/query"
)

func TestMCPSessionsYugabyteDBReadOnly(t *testing.T) {
	dsn := startAutoCommitTarget(t, "yugabytedb/yugabyte:2024.2.11.0-b36", "5433/tcp", "pgx", "postgres://yugabyte:yugabyte@%s/yugabyte?sslmode=disable", []string{"bin/yugabyted", "start", "--background=false"})
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newActionFixture(t, newTestDeps(t), targetCredentials{"yugabyte", dsn}, "pgx")
			f.useDriver(t, "yugabyte")
			server, _ := toolServer(t, f.delegationFixture)
			c := grantClient(t, f.delegationFixture, server, version, access.PermConnDQL)
			id := f.refs["x"].ConnectionID
			support, _ := listedSupport(t, c, id)
			if support.OpenSession.ReadOnly != query.ToolSupported || support.OpenSession.WriteManual != query.ToolUnavailable {
				t.Fatalf("unexpected session modes: %+v", support.OpenSession)
			}
			checkNamedReadOnlySession(t, c, id)
			checkYugabyteProtectedSession(t, f, c, id)
		})
	}
	t.Run("cancel", func(t *testing.T) { checkYugabyteReadCancel(t, dsn) })
}

func checkYugabyteProtectedSession(t *testing.T, f *targetFixture, c *sdk.ClientSession, id int64) {
	t.Helper()
	var session query.AgentStatus
	open := map[string]any{"mode": "read_only", "connection_id": id}
	mustFor(t)(json.Unmarshal([]byte(callRead(t, c, "open_session", open, false)), &session))
	args := map[string]any{"session_id": session.ID, "sql": "SELECT pg_backend_pid(), current_setting('transaction_read_only')"}
	first := autoCommitRead(t, c, args)
	if !strings.Contains(first, `"on"`) {
		t.Fatalf("the target did not report a read-only transaction: %s", first)
	}
	refuseCall(t, c, "execute_in_session", map[string]any{"session_id": session.ID, "sql": "INSERT INTO edits VALUES (1)"}, "not_available")
	for range 2 {
		const lock = "SELECT pg_advisory_lock(789)"
		if _, err := f.admin.ExecContext(t.Context(), lock); err == nil {
			_, err = f.admin.ExecContext(t.Context(), "SELECT pg_advisory_unlock_all()")
			mustFor(t)(err)
			callRead(t, c, "execute_in_session", map[string]any{"session_id": session.ID, "sql": lock}, false)
		} else {
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "0A000" {
				t.Fatalf("advisory lock probe: %v", err)
			}
			t.Log("advisory locks are not implemented on this target")
		}
		if f.count(t, "SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND objid=789") != 0 {
			t.Fatal("the read left an advisory lock held")
		}
		if first != autoCommitRead(t, c, args) {
			t.Fatal("the protected read changed physical session or transaction mode")
		}
	}
	callRead(t, c, "close_session", map[string]any{"session_id": session.ID}, false)
}

func checkYugabyteReadCancel(t *testing.T, dsn string) {
	t.Helper()
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"yugabyte", dsn}, "pgx")
	f.useDriver(t, "yugabyte")
	ctx := t.Context()
	p := f.delegate(t, access.CredentialAPIKey)
	svc := f.svc.Query
	session, err := svc.AgentSession(ctx, p, query.AgentRequest{Operation: "open_session", ConnectionID: f.refs["x"].ConnectionID, SessionMode: "read_only"})
	mustFor(t)(err)
	in := query.AgentRequest{Operation: "execute_in_session", ID: session.ID, SQL: "SELECT pg_backend_pid()"}
	before, err := svc.AgentSession(ctx, p, in)
	mustFor(t)(err)
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := svc.AgentSession(call, p, query.AgentRequest{Operation: "execute_in_session", ID: session.ID, SQL: "SELECT pg_sleep(30) /* protected_read_cancel */"})
		done <- err
	}()
	f.awaitRunning(t, "protected_read_cancel", 1)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled read returned success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled read did not return")
	}
	f.awaitRunning(t, "protected_read_cancel", 0)
	after, err := svc.AgentSession(ctx, p, in)
	if errors.Is(err, query.ErrNotFound) {
		return // Cleanup was uncertain, so the pinned connection was closed.
	}
	mustFor(t)(err)
	if before.Result.Rows[0][0].Integer != after.Result.Rows[0][0].Integer || after.Open {
		t.Fatal("reused session changed backend or kept an open transaction")
	}
}
