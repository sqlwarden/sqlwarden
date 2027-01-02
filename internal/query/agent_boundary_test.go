package query

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/execution"
)

type sessionPolicy struct{ source *fakeSettings }

func (p sessionPolicy) ForWorkspace(context.Context, access.Workspace) (Policy, error) {
	return p.source.policy, nil
}

type sessionRuntime struct {
	*changeRuntime
	ended func(bool, bool, string)
}

func (r *sessionRuntime) Open(ctx context.Context, req execution.OpenRequest) (execution.SessionInfo, error) {
	r.ended = req.AgentEnded
	return r.fakeRuntime.Open(ctx, req)
}
func (r *sessionRuntime) Close(ctx context.Context, sc execution.Scope, id execution.SessionID) error {
	if r.ended != nil {
		r.ended(false, false, "")
		r.ended = nil
	}
	return r.fakeRuntime.Close(ctx, sc, id)
}
func (r *sessionRuntime) Status(context.Context, execution.Scope, execution.SessionID) (execution.TxStatus, error) {
	return execution.TxStatus{Mode: execution.TxModeManual, Open: true, PendingStatements: 1}, nil
}

func stagedAgent(t *testing.T, h *delegatedHarness) (*sessionRuntime, access.Principal, string) {
	t.Helper()
	fake, p := changeHarness(h)
	r := &sessionRuntime{changeRuntime: fake}
	h.svc.deps.Runtime = r
	h.svc.deps.Settings = sessionPolicy{h.policy}
	h.policy.policy.AgentSessionIdle = 10 * time.Minute
	h.policy.policy.AgentTransactionIdle = 2 * time.Minute
	out, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "open_session", ConnectionID: testConn, Access: "read_write", Mode: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	out, err = h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "execute_in_session", ID: out.ID, SQL: "INSERT INTO edits VALUES (1)"})
	if err != nil || !out.Open {
		t.Fatalf("stage: %v", err)
	}
	return r, p, out.ID
}

func TestAgentIdleDisclosure(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
			r, p, id := stagedAgent(t, h)
			if !automatic {
				value, _ := h.svc.agents.Load(readKeyOf(p, id))
				value.(*interactive).timer.Load().Stop()
			}
			<-time.After(10 * time.Minute)
			synctest.Wait()
			call := func(actor access.Principal, id string) AgentResult {
				t.Helper()
				out, err := h.svc.AgentSession(t.Context(), actor, AgentRequest{Operation: "commit", ID: id})
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("expected unavailable, got %v", err)
				}
				return out
			}
			valid := h.grants["g"]
			valid.Operations = []string{access.PermConnDML, access.PermConnDQL}
			h.grants["g"] = valid
			valid.ID = "h"
			h.grants["h"] = valid
			if call(p, "missing").AgentStatus != nil {
				t.Fatal("missing session got a reason")
			}
			for _, field := range []string{"grant", "client", "account", "token"} {
				other := p
				switch field {
				case "grant":
					other.Credential.GrantID = "h"
				case "client":
					other.Credential.ClientID = "other"
				case "account":
					other.Subject.ID++
				case "token":
					other.Credential.Operations = []string{access.PermConnDQL}
				}
				if call(other, id).AgentStatus != nil {
					t.Fatal("idle cause disclosed to", field)
				}
			}
			out := call(p, id)
			if out.AgentStatus == nil || out.Reason != "idle_timeout" || out.Idle != 600 || out.Open || out.Pending != 0 || len(r.closed) != 1 || r.commits != 0 {
				t.Fatalf("owner idle result=%+v automatic=%v", out.AgentStatus, automatic)
			}
			list, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "list_sessions"})
			if err != nil || list.Sessions == nil || len(*list.Sessions) != 0 {
				t.Fatal("ended session appeared in live list")
			}
			g := h.grants["g"]
			g.ConnectionIDs = []int64{testConn + 1}
			h.grants["g"] = g
			if call(p, id).AgentStatus != nil {
				t.Fatal("removed connection disclosed a reason")
			}
			g.ConnectionIDs = []int64{testConn}
			h.grants["g"] = g
			<-time.After(10 * time.Minute)
			synctest.Wait()
			if call(p, id).AgentStatus != nil {
				t.Fatal("expiry notice not discarded")
			}
		})
	}
}

func TestIdleNoticeUnknownCleanup(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, id := stagedAgent(t, h)
		state, _ := h.svc.agents.Load(readKeyOf(p, id))
		a := state.(*interactive)
		a.Lock()
		ended := r.ended
		r.ended = func(bool, bool, string) { ended(true, true, "") }
		h.policy.policy.AgentSessionIdle = time.Minute
		a.Unlock()
		<-time.After(time.Minute)
		synctest.Wait()
		out, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (3)"})
		if !errors.Is(err, ErrAgentUnknown) || out.Outcome != "unknown" || out.AgentStatus == nil || out.Reason != "idle_timeout" || out.Open || r.executed != 1 {
			t.Fatalf("unconfirmed cleanup: %+v %v", out, err)
		}
	})
}

func TestAgentNextStatementAfterIdleRollback(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
			r, p, id := stagedAgent(t, h)
			if !automatic {
				value, _ := h.svc.agents.Load(readKeyOf(p, id))
				value.(*interactive).timer.Load().Stop()
			}
			<-time.After(2 * time.Minute)
			synctest.Wait()
			out, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (2)"})
			if err != nil || out.AgentStatus == nil || out.Reason != "transaction_idle_timeout" || !out.Open || out.Mode != "manual" || out.Pending != 1 || out.Outcome != "" || r.rollbacks != 1 || r.executed != 2 {
				t.Fatalf("next execute: %+v %v", out.AgentStatus, err)
			}
			out, err = h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "commit", ID: id})
			if err != nil || out.Reason != "" || out.Outcome != "committed" || r.commits != 1 {
				t.Fatal("previous transaction reason persisted")
			}
		})
	}
}

func TestAgentPublicIdleExpiry(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, id := stagedAgent(t, h)
		<-time.After(2 * time.Minute)
		synctest.Wait()
		out, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "commit", ID: id})
		if !errors.Is(err, ErrAgentIdle) || out.Outcome != "rolled_back" || out.AgentStatus == nil || out.Reason != "transaction_idle_timeout" || out.Open || out.Pending != 0 || r.rollbacks != 1 || r.commits != 0 {
			t.Fatalf("unexpected idle status %+v: %v", out, err)
		}
		missing, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "commit", ID: "missing"})
		if !errors.Is(err, ErrNotFound) || missing.AgentStatus != nil {
			t.Fatal("missing session disclosed a reason")
		}
		<-time.After(10 * time.Minute)
		synctest.Wait()
		if len(r.closed) != 1 {
			t.Fatal("idle session not closed")
		}
	})
}

type boundarySettings struct {
	Settings
	reached, release chan struct{}
	calls            int
}

func (g *boundarySettings) ForWorkspace(ctx context.Context, w access.Workspace) (Policy, error) {
	g.calls++
	if g.calls == 2 {
		close(g.reached)
		<-g.release
		g.reached = nil
	}
	return g.Settings.ForWorkspace(ctx, w)
}

func TestIdleAuthorityCleanup(t *testing.T) {
	for _, reason := range []string{"grant_expired", "access_lost", "idle_timeout"} {
		t.Run(reason, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				if reason == "grant_expired" {
					g := h.grants["g"]
					g.ExpiresAt = time.Now().Add(10 * time.Second)
					h.grants["g"] = g
				}
				r, p, id := stagedAgent(t, h)
				value, _ := h.svc.agents.Load(readKeyOf(p, id))
				session := value.(*interactive)
				session.Lock()
				if reason == "access_lost" {
					g := h.grants["g"]
					g.Operations = []string{access.PermConnRead}
					h.grants["g"] = g
				}
				if reason == "idle_timeout" {
					h.policy.policy.AgentSessionIdle = time.Minute
				}
				session.Unlock()
				<-time.After(time.Minute)
				synctest.Wait()
				if len(r.closed) != 1 {
					t.Fatal("session not released without a client call")
				}
				_, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES(2)"})
				if err == nil || r.executed != 1 {
					t.Fatal("expired session accepted more work")
				}
			})
		})
	}
}

func TestAgentPendingAuthority(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, id := stagedAgent(t, h)
		value, _ := h.svc.agents.Load(readKeyOf(p, id))
		a := value.(*interactive)
		a.Lock()
		a.pending = append(a.pending, access.PermConnDQL)
		a.Unlock()
		_, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES(2)"})
		if err == nil || r.executed != 1 || len(r.closed) != 1 {
			t.Fatal("pending work lost authority before the next statement")
		}
	})
}

func TestAgentCommitInterrupted(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, id := stagedAgent(t, h)
		entered, release := make(chan struct{}), make(chan struct{})
		r.atCommit = func() { close(entered); <-release }
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan AgentResult, 1)
		go func() { out, _ := h.svc.AgentSession(ctx, p, AgentRequest{Operation: "commit", ID: id}); done <- out }()
		<-entered
		cancel()
		synctest.Wait()
		select {
		case out := <-done:
			if out.Outcome != "unknown" {
				t.Fatal("unconfirmed commit reported a durable outcome")
			}
		default:
			close(release)
			t.Fatal("commit did not return on cancellation")
		}
		close(release)
		synctest.Wait()
		if r.commits != 1 || len(r.closed) != 1 {
			t.Fatal("interrupted commit retried or kept its session")
		}
	})
}

func TestAgentAuthorityBoundary(t *testing.T) {
	for _, op := range []string{"commit", "execute_in_session"} {
		t.Run(op, func(t *testing.T) {
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				r, p, id := stagedAgent(t, h)
				gate := &boundarySettings{Settings: h.policy, reached: make(chan struct{}), release: make(chan struct{})}
				h.svc.deps.Settings = gate
				done := make(chan error, 1)
				go func() {
					_, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: op, ID: id, SQL: "INSERT INTO edits VALUES (2)"})
					done <- err
				}()
				<-gate.reached
				grant := h.grants["g"]
				grant.Policy.ReadOnly = true
				h.grants["g"] = grant
				close(gate.release)
				if err := <-done; err == nil || r.commits != 0 || r.executed != 1 {
					t.Fatal("work started after access changed")
				}
				<-time.After(time.Minute)
				synctest.Wait()
				if len(r.closed) != 1 {
					t.Fatal("lost authority did not close the session")
				}
			})
		})
	}
}

type fileCredentials string

func (f fileCredentials) Resolve(context.Context, credentials.ConnectionRef) (credentials.Credentials, error) {
	return credentials.Credentials{Driver: "sqlite", DSN: string(f)}, nil
}

// A protected SQLite session ends by itself and lets go of the file.
func TestReadOnlySessionExpirySQLite(t *testing.T) {
	for _, reason := range []string{"idle_timeout", "grant_expired"} {
		t.Run(reason, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "target.db")
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				h.target.engine = "sqlite"
				h.policy.policy.AgentSessionIdle, h.policy.policy.AgentTransactionIdle = 10*time.Minute, 2*time.Minute
				runtime := execution.NewLocal(execution.LocalConfig{Credentials: fileCredentials(path), Policy: openPolicy{}, IdleTimeout: time.Hour})
				defer runtime.Shutdown()
				h.svc.deps.Runtime, h.svc.deps.Analyzers = runtime, EngineAnalyzers{}
				p := delegatedPrincipal("g", "cred")
				call := func(in AgentRequest) (AgentResult, error) { return h.svc.AgentSession(t.Context(), p, in) }
				out, err := call(AgentRequest{Operation: "open_session", ConnectionID: testConn, Access: "read_only"})
				if err != nil {
					t.Fatal(err)
				}
				read := AgentRequest{Operation: "execute_in_session", ID: out.ID, SQL: "SELECT count(*) FROM sqlite_master"}
				for range 2 {
					// The transaction limit never applies: no transaction stays open.
					<-time.After(9 * time.Minute)
					synctest.Wait()
					if out, err := call(read); err != nil || out.Open || out.Reason != "" {
						t.Fatalf("read within the idle limit: %+v, %v", out.AgentStatus, err)
					}
				}
				if _, err := os.Stat(path + "-wal"); err != nil {
					t.Fatal("open session does not hold the file")
				}
				if reason == "grant_expired" {
					value, _ := h.svc.agents.Load(readKeyOf(p, out.ID))
					session := value.(*interactive)
					session.Lock()
					g := h.grants["g"]
					g.ExpiresAt = time.Now().Add(time.Minute)
					h.grants["g"] = g
					session.Unlock()
				}
				<-time.After(10 * time.Minute)
				synctest.Wait()
				if _, err := os.Stat(path + "-wal"); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("expired session still holds the file")
				}
				out, err = call(read)
				if err == nil || out.Result != nil || (reason == "idle_timeout") != (out.AgentStatus != nil && out.Reason == "idle_timeout") {
					t.Fatalf("read after expiry: %+v, %v", out.AgentStatus, err)
				}
			})
		})
	}
}
