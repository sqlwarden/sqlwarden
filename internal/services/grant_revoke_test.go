package services

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/jobs"
	"github.com/sqlwarden/internal/revocation"
)

// closingDriver does not finish closing until release is closed.
type closingDriver struct {
	engine.Driver
	release <-chan struct{}
}

func (closingDriver) Connect(context.Context, engine.ConnectionConfig) error { return nil }

func (d closingDriver) Close() error {
	<-d.release
	return nil
}

// closingRelease is what the sessions of the "slow-close" engine wait for. The
// tests that use it do not run in parallel.
var closingRelease chan struct{}

func init() {
	engine.Register(engine.Registration{
		ID: "slow-close", DisplayName: "Slow close", Dialect: engine.DialectSQLite,
		New: func() engine.Driver { return closingDriver{release: closingRelease} },
	})
}

type closingCredentials struct{}

func (closingCredentials) Resolve(context.Context, credentials.ConnectionRef) (credentials.Credentials, error) {
	return credentials.Credentials{Driver: "slow-close", DSN: "x"}, nil
}

// grantSessions opens a session for grants g and h and one without a grant, all
// for one account on one connection.
func grantSessions(t *testing.T) (rt *execution.LocalRuntime, open func() []string) {
	t.Helper()
	rt = execution.NewLocal(execution.LocalConfig{Credentials: closingCredentials{}, Policy: anyTarget{}, IdleTimeout: time.Hour})
	sessions := map[string]execution.SessionInfo{}
	for _, grant := range []string{"", "g", "h"} {
		scope := execution.Scope{OrgID: "1", WorkspaceID: "2", AccountID: "3", ConnectionID: "4", GrantID: grant}
		info, err := rt.Open(t.Context(), execution.OpenRequest{Scope: scope, AgentLimits: execution.AgentSessionLimits{PerGrant: 2, PerAccount: 2, PerConnection: 20}})
		mustFor(t)(err)
		sessions[grant] = info
	}
	return rt, func() []string {
		names := []string{}
		for name, info := range sessions {
			if _, err := rt.Get(t.Context(), info.Scope, info.ID); err == nil {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		return names
	}
}

// The session goes on closing without a retry, like for every other revocation.
func TestGrantRevocationIsPendingWhileASessionCloses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		closingRelease = make(chan struct{})
		rt, open := grantSessions(t)
		defer rt.Shutdown()
		defer close(closingRelease)
		// Without a queue, an attempt to queue a retry panics.
		revoker := queuedRevoker{revoker: rt, logger: slog.New(slog.DiscardHandler)}
		start := time.Now()
		status := revocation.Revoke(t.Context(), revoker, nil, revocation.Grant("g"))
		if want := (revocation.Status{Revoked: 1, Pending: true}); status != want || time.Since(start) != jobs.SessionRevokeSyncTimeout {
			t.Fatalf("status = %+v after %v, want %+v after %v", status, time.Since(start), want, jobs.SessionRevokeSyncTimeout)
		}
		scope := execution.Scope{OrgID: "1", WorkspaceID: "2", AccountID: "3", ConnectionID: "4", GrantID: "h"}
		_, err := rt.Open(t.Context(), execution.OpenRequest{Scope: scope, AgentLimits: execution.AgentSessionLimits{PerGrant: 2, PerAccount: 2, PerConnection: 20}})
		if !errors.Is(err, execution.ErrAgentSessionLimit) {
			t.Fatalf("open while revoked session closes = %v, want account limit", err)
		}
		if got := open(); !slices.Equal(got, []string{"", "h"}) {
			t.Fatalf("usable sessions = %q, want those of the account and of h", got)
		}
	})
}

type failingGrantRevoker struct {
	execution.Revoker
	err error
}

func (r failingGrantRevoker) RevokeGrant(context.Context, string) (int, error) { return 0, r.err }

func TestFailedGrantRevocationIsRetriedForThatGrantOnly(t *testing.T) {
	closingRelease = make(chan struct{})
	close(closingRelease)
	rt, open := grantSessions(t)
	t.Cleanup(rt.Shutdown)
	deps := newTestDeps(t)
	store := jobs.NewStore(deps.DB)
	failing := queuedRevoker{revoker: failingGrantRevoker{rt, errors.New("runtime unavailable")}, queue: store, logger: deps.Logger}
	for range 2 {
		if status := revocation.Revoke(t.Context(), failing, nil, revocation.Grant("g")); !status.Pending || status.Revoked != 0 {
			t.Fatalf("status = %+v, want pending", status)
		}
	}
	if n := sessionRevokeJobs(t, deps); n != 1 {
		t.Fatalf("retry jobs = %d, want one for both attempts", n)
	}
	if got := open(); len(got) != 3 {
		t.Fatalf("usable sessions = %q before the retry, want all", got)
	}
	job, found, err := store.ActiveBySingletonKey(t.Context(), jobs.SessionRevokeInput{Kind: jobs.SessionRevokeGrant, GrantID: "g"}.UniqueKey())
	if err != nil || !found || job.InputJSON != `{"kind":"grant","grant_id":"g"}` || job.Visibility != jobs.VisibilityInternal {
		t.Fatalf("retry job = %+v, %v, %v", job, found, err)
	}

	registry, err := (&Infra{contents: &stubReaper{}, exports: &stubExports{}, revoker: rt, logger: deps.Logger}).JobRegistry()
	mustFor(t)(err)
	retry, _ := registry.Definition(job.Type)
	for range 2 {
		_, err = retry.Handler.Handle(t.Context(), jobs.Runtime{Job: job})
		mustFor(t)(err)
	}
	if got := open(); !slices.Equal(got, []string{"", "h"}) {
		t.Fatalf("usable sessions = %q after the retry, want those of the account and of h", got)
	}

	revocation.Revoke(t.Context(), failing, nil, revocation.Grant("h"))
	if n := sessionRevokeJobs(t, deps); n != 2 {
		t.Fatalf("retry jobs = %d, want one more for another grant", n)
	}
}
