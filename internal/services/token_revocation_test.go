package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/token"
)

type gatedTokenRevoker struct {
	execution.Revoker
	entered chan string
	release chan struct{}
}

func (r gatedTokenRevoker) RevokeGrant(ctx context.Context, id string) (int, error) {
	r.entered <- id
	select {
	case <-r.release:
		return 1, execution.ErrStillClosing
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func TestPersonalAccessTokenConcurrentRevocation(t *testing.T) {
	d := newTestDeps(t)
	f := newDelegationFixture(t, d)
	p := tokenOwner(f.alice)
	ctx := t.Context()
	gate := gatedTokenRevoker{d.Runtime, make(chan string, 2), make(chan struct{})}
	d.Revoker = gate
	var logs bytes.Buffer
	d.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	events := make(chan audit.Event, 4)
	d.Audit = audit.WriterFunc(func(_ context.Context, e audit.Event) error { events <- e; return errors.New("private audit error") })
	s := tokenService(t, d)
	issued, err := s.CreatePersonalAccessToken(ctx, p, tokenInput(f))
	mustFor(t)(err)
	principal, err := authenticateToken(ctx, d, issued.Token)
	mustFor(t)(err)
	done := make(chan error, 2)
	for range 2 {
		go func() {
			status, err := s.RevokePersonalAccessToken(ctx, p, issued.ID)
			if err == nil && (!status.Pending || status.Revoked != 1) {
				err = errors.New("lost pending cleanup")
			}
			done <- err
		}()
	}
	for range 2 {
		select {
		case grant := <-gate.entered:
			if grant != principal.Credential.GrantID {
				t.Fatal("wrong target")
			}
		case err := <-done:
			t.Fatal("missed cleanup", err)
		case <-time.After(10 * time.Second):
			t.Fatal("cleanup not started")
		}
	}
	_, err = authenticateToken(ctx, d, issued.Token)
	close(gate.release)
	mustFor(t)(<-done)
	mustFor(t)(<-done)
	var ce *identity.CredentialError
	if !errors.As(err, &ce) || ce.Reason != "token_invalid" {
		t.Fatal("revocation not durable before cleanup")
	}
	if len(events) != 2 {
		t.Fatal("wrong event count", len(events))
	}
	for _, name := range []string{"created", "revoked"} {
		e := <-events
		if e.Action != "personal_access_token."+name || e.Resource != "personal_access_token" || e.ResourceID != issued.ID || e.Actor.CredentialID != p.Credential.ID || e.Actor.SubjectID == nil || *e.Actor.SubjectID != f.alice || e.OrgID == nil || *e.OrgID != f.orgA || e.Metadata["grant_id"] != principal.Credential.GrantID || e.Outcome != audit.OutcomeSuccess || e.OccurredAt.IsZero() {
			t.Fatal("wrong token event", name)
		}
		if name == "created" && (e.Metadata["connection_count"] != "1" || e.Metadata["permission_count"] != "1") {
			t.Fatal("missing counts")
		}
		b, err := json.Marshal(e)
		mustFor(t)(err)
		for _, private := range []string{issued.Token, token.Hash(issued.Token), "Nightly", "private audit error"} {
			if strings.Contains(string(b)+logs.String(), private) {
				t.Fatal("private data recorded")
			}
		}
	}
	if strings.Count(logs.String(), "audit write failed") != 2 {
		t.Fatal("missing audit failure logs")
	}
}

func TestPersonalAccessTokenStopsOnlyOwnedActions(t *testing.T) {
	ctx, must := t.Context(), mustFor(t)
	d := newTestDeps(t)
	f := newTargetFixture(t, d, startTarget(t))
	d.Revoker = f.runtime
	s := tokenService(t, d)
	owner := tokenOwner(f.alice)
	issue := func() (identity.CreatedPersonalAccessToken, access.Principal) {
		issued, err := s.CreatePersonalAccessToken(ctx, owner, tokenInput(f.delegationFixture))
		must(err)
		p, err := authenticateToken(ctx, d, issued.Token)
		must(err)
		return issued, p
	}
	issued, p := issue()
	_, other := issue()
	gate, err := f.admin.BeginTx(ctx, nil)
	must(err)
	defer func() { _ = gate.Rollback() }()
	_, err = gate.ExecContext(ctx, "SELECT pg_advisory_xact_lock(42)")
	must(err)
	first := f.start(ctx, p, "first", "SELECT pg_advisory_xact_lock_shared(42)")
	second := f.start(ctx, other, "second", "SELECT pg_advisory_xact_lock_shared(42)")
	deadline := time.Now().Add(15 * time.Second)
	for f.count(t, "SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND NOT granted AND objid=42") != 2 {
		if time.Now().After(deadline) {
			t.Fatal("reads did not reach gate")
		}
	}
	openTokenTransaction(t, f, p)
	status, err := s.RevokePersonalAccessToken(ctx, owner, issued.ID)
	must(err)
	if status.Pending || status.Revoked != 2 {
		t.Fatal("wrong cleanup", status)
	}
	requireConfirmedStop(t, awaitRead(t, first).err, context.Canceled)
	must(gate.Rollback())
	must(awaitRead(t, second).err)
	if f.count(t, "SELECT count(*) FROM edits") != 0 || f.count(t, "SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND state='idle in transaction'") != 0 {
		t.Fatal("uncommitted change survived")
	}
}

func openTokenTransaction(t *testing.T, f *targetFixture, p access.Principal) execution.SessionInfo {
	ctx, must := t.Context(), mustFor(t)
	ref := f.refs["x"]
	sc := execution.Scope{OrgID: fmt.Sprint(ref.OrgID), ConnectionID: fmt.Sprint(ref.ConnectionID), WorkspaceID: fmt.Sprint(ref.WorkspaceID), AccountID: fmt.Sprint(f.alice), GrantID: p.Credential.GrantID}
	session, err := f.runtime.Open(ctx, execution.OpenRequest{Scope: sc, Ephemeral: true, AgentLimits: execution.AgentSessionLimits{PerGrant: 2, PerAccount: 4, PerConnection: 20}})
	must(err)
	_, err = f.runtime.SetMode(ctx, sc, session.ID, execution.TxModeManual)
	must(err)
	out, err := f.runtime.Execute(ctx, sc, execution.ExecuteRequest{SessionID: session.ID, SQL: "INSERT INTO edits VALUES (1)"})
	must(err)
	if !out.Transaction.Open || out.Transaction.PendingStatements != 1 {
		t.Fatal("missing unsaved change")
	}
	return session
}
