package query

import (
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sqlwarden/internal/access"
)

func listedAgent(t *testing.T, h *delegatedHarness, p access.Principal) AgentStatus {
	t.Helper()
	out, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "list_sessions"})
	if err != nil || out.Sessions == nil || len(*out.Sessions) != 1 {
		t.Fatalf("list: %+v %v", out, err)
	}
	return (*out.Sessions)[0]
}

func checkDeadlines(t *testing.T, v AgentStatus, last time.Time, session, tx time.Duration) {
	t.Helper()
	body, err := json.Marshal(v)
	var fields map[string]json.RawMessage
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	for key, d := range map[string]time.Duration{"session_idle_deadline_at": session, "transaction_idle_deadline_at": tx} {
		want := ""
		if d != 0 {
			want = `"` + last.Add(d).UTC().Format(time.RFC3339Nano) + `"`
		}
		if string(fields[key]) != want {
			t.Fatalf("want %s=%s, got %s", key, want, body)
		}
	}
}

func TestAgentListDeadlines(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, id := stagedAgent(t, h)
		last := time.Now()
		checkDeadlines(t, listedAgent(t, h, p), last, 600*time.Second, 120*time.Second)
		<-time.After(1701 * time.Millisecond)
		checkDeadlines(t, listedAgent(t, h, p), last, 600*time.Second, 120*time.Second)
		out, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "execute_in_session", ID: id, SQL: "INSERT INTO edits VALUES (2)"})
		if err != nil {
			t.Fatal(err)
		}
		checkDeadlines(t, *out.AgentStatus, last, 0, 0)
		last = time.Now()
		<-time.After(530 * time.Millisecond)
		for _, tc := range []struct{ limit, want time.Duration }{
			{50 * time.Second, 0}, {51 * time.Second, 0}, {49 * time.Second, 49 * time.Second},
		} {
			setIdleLimits(h, p, id, 50*time.Second, tc.limit)
			checkDeadlines(t, listedAgent(t, h, p), last, 50*time.Second, tc.want)
		}
		if r.executed != 2 || r.rollbacks != 0 || len(r.closed) != 0 {
			t.Fatal("listing changed target state")
		}
	})
}

func TestAgentListBusyDeadlines(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, id := stagedAgent(t, h)
		entered, release := make(chan struct{}), make(chan struct{})
		r.atCommit = func() { close(entered); <-release }
		done := make(chan error, 1)
		go func() {
			_, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "commit", ID: id})
			done <- err
		}()
		<-entered
		<-time.After(1234 * time.Millisecond)
		busy := listedAgent(t, h, p)
		if !busy.Busy || !busy.Open {
			t.Fatal("missing busy transaction")
		}
		checkDeadlines(t, busy, time.Now(), 0, 0)
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		checkDeadlines(t, listedAgent(t, h, p), time.Now(), 10*time.Minute, 0)
	})
}

// Synchronize writes to the fake settings with the cleanup callback's policy read.
func setIdleLimits(h *delegatedHarness, p access.Principal, id string, session, tx time.Duration) {
	value, _ := h.svc.agents.Load(readKeyOf(p, id))
	a := value.(*interactive)
	a.Lock()
	defer a.Unlock()
	h.policy.policy.AgentSessionIdle = session
	h.policy.policy.AgentTransactionIdle = tx
}

func TestAgentListRelaxedRollback(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, id := stagedAgent(t, h)
		last := time.Now()
		// A check before the rollback can still adopt a longer limit.
		setIdleLimits(h, p, id, 10*time.Minute, 3*time.Minute)
		checkDeadlines(t, listedAgent(t, h, p), last, 10*time.Minute, 3*time.Minute)
		setIdleLimits(h, p, id, 10*time.Minute, 2*time.Minute)
		<-time.After(119 * time.Second)
		synctest.Wait()
		setIdleLimits(h, p, id, 10*time.Minute, 3*time.Minute)
		checkDeadlines(t, listedAgent(t, h, p), last, 10*time.Minute, 2*time.Minute)
		setIdleLimits(h, p, id, 2*time.Minute, 3*time.Minute)
		checkDeadlines(t, listedAgent(t, h, p), last, 2*time.Minute, 0)
		setIdleLimits(h, p, id, 10*time.Minute, 3*time.Minute)
		<-time.After(time.Second)
		synctest.Wait()
		if r.rollbacks != 1 || listedAgent(t, h, p).Open {
			t.Fatal("expected rollback before policy refresh")
		}
	})
}

func TestAgentListRelaxedClose(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, id := stagedAgent(t, h)
		last := time.Now()
		setIdleLimits(h, p, id, 65*time.Second, 2*time.Minute)
		<-time.After(62 * time.Second)
		synctest.Wait()
		for _, limit := range []time.Duration{64 * time.Second, 65 * time.Second, 66 * time.Second} {
			setIdleLimits(h, p, id, 5*time.Minute, limit)
			checkDeadlines(t, listedAgent(t, h, p), last, 65*time.Second, 0)
		}
		<-time.After(3 * time.Second)
		synctest.Wait()
		if len(r.closed) != 1 || r.rollbacks != 0 {
			t.Fatal("scheduled close must own rollback")
		}
	})
}

func TestAgentListDoesNotDelayCleanup(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, _ := stagedAgent(t, h)
		last := time.Now()
		<-time.After(2*time.Minute - time.Nanosecond)
		checkDeadlines(t, listedAgent(t, h, p), last, 10*time.Minute, 2*time.Minute)
		<-time.After(time.Nanosecond)
		synctest.Wait()
		if r.rollbacks != 1 || listedAgent(t, h, p).Open {
			t.Fatal("listing delayed rollback")
		}
		<-time.After(8*time.Minute - time.Nanosecond)
		checkDeadlines(t, listedAgent(t, h, p), last, 10*time.Minute, 0)
		<-time.After(time.Nanosecond)
		synctest.Wait()
		if len(r.closed) != 1 {
			t.Fatal("listing delayed close")
		}
	})
}

func TestAgentListExpiredDeadlines(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, p, id := stagedAgent(t, h)
		a, _ := h.svc.agents.Load(readKeyOf(p, id))
		a.(*interactive).timer.Load().Stop()
		last := time.Now()
		<-time.After(2 * time.Minute)
		checkDeadlines(t, listedAgent(t, h, p), last, 10*time.Minute, 0)
		setIdleLimits(h, p, id, 10*time.Minute, 3*time.Minute)
		checkDeadlines(t, listedAgent(t, h, p), last, 10*time.Minute, 0)
		<-time.After(8 * time.Minute)
		synctest.Wait()
		setIdleLimits(h, p, id, 11*time.Minute, 3*time.Minute)
		out, err := h.svc.AgentSession(t.Context(), p, AgentRequest{Operation: "list_sessions"})
		if err != nil || out.Sessions == nil || len(*out.Sessions) != 0 || r.rollbacks != 0 || len(r.closed) != 0 {
			t.Fatal("listed or cleaned up expired session")
		}
	})
}

func TestAgentListDeadlineAuthority(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		_, p, _ := stagedAgent(t, h)
		g := h.grants["g"]
		g.ID = "h"
		h.grants["h"] = g
		foreign := p
		foreign.Credential.GrantID = "h"
		narrowed := p
		narrowed.Credential.Operations = []string{access.PermConnDQL}
		expired := p
		expired.Credential.ExpiresAt = time.Now()
		otherClient := p
		otherClient.Credential.ClientID = "other"
		if out, err := h.svc.AgentSession(t.Context(), expired, AgentRequest{Operation: "list_sessions"}); !errors.Is(err, ErrForbidden) || out.Sessions != nil {
			t.Fatalf("expired credential: %+v %v", out, err)
		}
		for _, actor := range []access.Principal{foreign, narrowed, otherClient} {
			out, err := h.svc.AgentSession(t.Context(), actor, AgentRequest{Operation: "list_sessions"})
			if err != nil && !errors.Is(err, ErrForbidden) || out.Sessions != nil && len(*out.Sessions) != 0 {
				t.Fatal("disclosed session or unexpected error", err)
			}
		}
	})
}
