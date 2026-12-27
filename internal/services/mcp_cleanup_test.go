package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/revocation"
	"github.com/sqlwarden/internal/settings"
)

func TestMCPPolicyStopsActions(t *testing.T) {
	ctx, must := t.Context(), mustFor(t)
	d := newTestDeps(t)
	f := newTargetFixture(t, d, startTarget(t))
	d.Runtime = f.runtime
	s := mcpGraph(t, d).settings
	owner := accountPrincipal(f.ownerA)
	editor := f.openEditor(t, accountPrincipal(f.alice))
	foreign := openForeignAgent(t, f)
	p := f.delegate(t, access.CredentialAPIKey)
	read, change, done := blockAgentActions(t, f, p)
	restrict := func(in settings.MCPChanges) {
		status, err := s.UpdateMCPPolicy(ctx, owner, f.orgA, in)
		must(err)
		if status.Revocation != (revocation.Status{Revoked: 1}) {
			t.Fatal(status)
		}
	}
	restrict(settings.MCPChanges{ReadOnly: new(true)})
	if err := <-done; err == nil {
		t.Fatal("change continued")
	}
	awaitBlockedAgents(t, f, 1)
	if _, err := f.runtime.Get(ctx, change.Scope, change.ID); !errors.Is(err, execution.ErrSessionNotFound) {
		t.Fatal(err)
	}
	if n := f.count(t, "SELECT count(*) FROM pg_locks WHERE relation='edits'::regclass AND mode='RowExclusiveLock'"); n != 1 {
		t.Fatal("only the editor should hold a write lock", n)
	}
	restrict(settings.MCPChanges{Enabled: new(false)})
	requireConfirmedStop(t, awaitRead(t, read).err, context.Canceled)
	awaitBlockedAgents(t, f, 0)
	if err := f.run(ctx, p, "off", "SELECT 1").err; !errors.Is(err, access.ErrForbidden) {
		t.Fatal(err)
	}
	_, err := f.runtime.Get(ctx, foreign.Scope, foreign.ID)
	must(err)
	_, err = f.svc.Query.Commit(ctx, accountPrincipal(f.alice), query.CommitInput{Ref: f.refs["x"], ID: editor.ID})
	must(err)
	if f.count(t, "SELECT count(*) FROM edits") != 1 {
		t.Fatal("only the editor should commit")
	}
	_, err = s.UpdateMCPPolicy(ctx, owner, f.orgA, settings.MCPChanges{Enabled: new(true)})
	must(err)
	must(f.run(ctx, p, "restored", "SELECT 1").err)
}

func blockAgentActions(t *testing.T, f *targetFixture, p access.Principal) (<-chan readOutcome, execution.SessionInfo, <-chan error) {
	ctx, must := t.Context(), mustFor(t)
	gate, err := f.admin.BeginTx(ctx, nil)
	must(err)
	t.Cleanup(func() { _ = gate.Rollback() })
	_, err = gate.ExecContext(ctx, "SELECT pg_advisory_xact_lock(42)")
	must(err)
	read := f.start(ctx, p, "read", "SELECT pg_advisory_xact_lock_shared(42)")
	awaitBlockedAgents(t, f, 1)
	change := openTokenTransaction(t, f, p)
	done := make(chan error, 1)
	go func() {
		_, err := f.runtime.Execute(ctx, change.Scope, execution.ExecuteRequest{SessionID: change.ID, SQL: "INSERT INTO edits SELECT 2 FROM pg_advisory_xact_lock_shared(42)"})
		done <- err
	}()
	awaitBlockedAgents(t, f, 2)
	return read, change, done
}

func openForeignAgent(t *testing.T, f *targetFixture) execution.SessionInfo {
	ref := f.refs["z"]
	sc := execution.Scope{OrgID: fmt.Sprint(f.orgB), WorkspaceID: fmt.Sprint(ref.WorkspaceID), ConnectionID: fmt.Sprint(ref.ConnectionID), AccountID: fmt.Sprint(f.ownerB), GrantID: "foreign"}
	session, err := f.runtime.Open(t.Context(), execution.OpenRequest{Scope: sc, Ephemeral: true, AgentLimits: execution.AgentSessionLimits{PerGrant: 2, PerAccount: 4, PerConnection: 20}})
	mustFor(t)(err)
	return session
}

func awaitBlockedAgents(t *testing.T, f *targetFixture, want int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for f.count(t, "SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND NOT granted AND objid=42") != want {
		if time.Now().After(deadline) {
			t.Fatalf("expected %d blocked actions", want)
		}
	}
}

type gatedAgentCleanup struct {
	execution.Runtime
	entered, release chan struct{}
}

func (r gatedAgentCleanup) RevokeAgents(context.Context, string, bool) (int, error) {
	close(r.entered)
	<-r.release
	return 1, execution.ErrStillClosing
}

func TestMCPPolicyCommittedBeforeCleanup(t *testing.T) {
	ctx, must := t.Context(), mustFor(t)
	d := newTestDeps(t)
	f := newDelegationFixture(t, d)
	gate := gatedAgentCleanup{d.Runtime, make(chan struct{}), make(chan struct{})}
	d.Runtime = gate
	g := mcpGraph(t, d)
	issued, err := g.newIdentity().CreatePersonalAccessToken(ctx, tokenOwner(f.alice), tokenInput(f))
	must(err)
	done := make(chan revocation.Status, 1)
	go func() {
		status, err := g.settings.UpdateMCPPolicy(ctx, accountPrincipal(f.ownerA), f.orgA, settings.MCPChanges{Enabled: new(false)})
		if err != nil {
			t.Error(err)
		}
		done <- status.Revocation
	}()
	select {
	case <-gate.entered:
	case <-done:
		t.Fatal("missed cleanup")
	case <-time.After(10 * time.Second):
		t.Fatal("cleanup not started")
	}
	_, err = authenticateToken(ctx, d, issued.Token)
	close(gate.release)
	if err == nil {
		t.Fatal("authenticated while disabling")
	}
	if status := <-done; status != (revocation.Status{Pending: true, Revoked: 1}) {
		t.Fatal(status)
	}
}
