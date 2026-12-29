package connection

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func agentTarget(context.Context) (Target, error) { return Target{Driver: &mockDriver{}}, nil }

func TestAgentSessionCaps(t *testing.T) {
	for kind, limit := range map[string]int{"grant": 2, "account": 4, "connection": 20} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := New(time.Hour)
				defer m.Close()
				var calls atomic.Int32
				gate := make(chan struct{})
				open := func(ctx context.Context) (Target, error) { calls.Add(1); <-gate; return agentTarget(ctx) }
				var results []<-chan openResult
				for i := range 50 {
					owner := agentOwner
					if kind != "grant" {
						owner.GrantID = fmt.Sprint(i / 2)
					}
					if kind == "connection" {
						owner.AccountID = fmt.Sprint(i / 4)
					}
					results = append(results, openInBackground(t.Context(), m, owner, open))
				}
				synctest.Wait()
				got, refused := int(calls.Load()), 0
				for _, result := range results {
					refused += len(result)
				}
				close(gate)
				if got != limit || refused != 50-limit {
					t.Fatalf("%d connects started and %d opens refused at once, want %d and %d", got, refused, limit, 50-limit)
				}
				other := agentOwner
				other.ConnectionID = "other"
				export := probeOwner
				export.Private = true
				for _, owner := range []Owner{other, probeOwner, export} {
					if r := <-openInBackground(t.Context(), m, owner, agentTarget); r.err != nil {
						t.Fatal(r.err)
					}
				}
				accepted := 0
				for _, result := range results {
					r := <-result
					if r.err == nil {
						accepted++
					} else if !errors.Is(r.err, ErrAgentSessionLimit) {
						t.Fatal(r.err)
					}
				}
				if accepted != limit || int(calls.Load()) != limit {
					t.Fatalf("%d sessions, %d connects", accepted, calls.Load())
				}
				m.Close()
				if len(m.agents) != 0 {
					t.Fatal("shutdown retained slots")
				}
			})
		})
	}
}

func TestAgentPolicyWhileOpening(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(time.Hour)
		defer m.Close()
		owner := agentOwner
		owner.AgentLimits.PerGrant = 3
		owner.ReadOnly = false
		writeGate, readGate := newGatedOpen(), newGatedOpen()
		defer close(writeGate.release)
		defer close(readGate.release)
		change := openInBackground(t.Context(), m, owner, writeGate.open)
		owner.ReadOnly = true
		read := openInBackground(t.Context(), m, owner, readGate.open)
		owner.Analyze = true
		analysisGate := newGatedOpen()
		defer close(analysisGate.release)
		analysis := openInBackground(t.Context(), m, owner, analysisGate.open)
		<-analysisGate.started
		<-writeGate.started
		<-readGate.started
		if _, err := m.RemoveAgents(t.Context(), owner.OrgID, true); err != nil {
			t.Fatal(err)
		}
		if r := <-analysis; !errors.Is(r.err, ErrOpeningRevoked) {
			t.Fatal(r.err)
		}
		if r := <-change; !errors.Is(r.err, ErrOpeningRevoked) {
			t.Fatal(r.err)
		}
		synctest.Wait()
		if len(read) != 0 {
			t.Fatal("cap stopped a read")
		}
		if _, err := m.RemoveAgents(t.Context(), owner.OrgID, false); err != nil {
			t.Fatal(err)
		}
		if r := <-read; !errors.Is(r.err, ErrOpeningRevoked) {
			t.Fatal(r.err)
		}
	})
}

func TestAgentSessionLateConnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(time.Hour)
		defer m.Close()
		owner := agentOwner
		owner.AgentLimits.PerAccount = 1
		gate := newGatedOpen()
		finish := make(chan struct{})
		gate.driver.onClose = func() { <-finish }
		first := openInBackground(t.Context(), m, owner, gate.open)
		<-gate.started
		if _, err := m.RemoveForGrant(t.Context(), owner.GrantID); err != nil {
			t.Fatal(err)
		}
		if r := <-first; !errors.Is(r.err, ErrOpeningRevoked) {
			t.Fatal(r.err)
		}
		owner.GrantID = "another"
		var calls atomic.Int32
		next := func() error {
			return (<-openInBackground(t.Context(), m, owner, func(ctx context.Context) (Target, error) { calls.Add(1); return agentTarget(ctx) })).err
		}
		if err := next(); !errors.Is(err, ErrAgentSessionLimit) {
			t.Errorf("during the revoked connect: %v", err)
		}
		close(gate.release)
		synctest.Wait()
		if err := next(); !errors.Is(err, ErrAgentSessionLimit) || calls.Load() != 0 {
			t.Errorf("during the late close: %v after %d connects", err, calls.Load())
		}
		close(finish)
		synctest.Wait()
		if err := next(); err != nil {
			t.Fatalf("after the late close: %v", err)
		}
		m.Close()
		if len(m.agents) != 0 {
			t.Fatal("slot retained")
		}
	})
}

func TestAgentSessionShutdownWhileClosing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(time.Hour)
		release := closeSlowly(t, m, agentOwner)
		closed := inBackground(m.Close)
		synctest.Wait()
		if r := <-openInBackground(t.Context(), m, agentOwner, agentTarget); !errors.Is(r.err, ErrManagerClosed) {
			t.Fatalf("open during shutdown = %v", r.err)
		}
		release()
		<-closed
		if len(m.agents) != 0 {
			t.Fatal("shutdown retained a closing slot")
		}
	})
}

func TestAgentSessionCloseAndFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(time.Hour)
		t.Cleanup(m.Close)
		owner := agentOwner
		owner.AgentLimits = AgentSessionLimits{}
		if r := <-openInBackground(t.Context(), m, owner, agentTarget); !errors.Is(r.err, ErrAgentSessionLimit) {
			t.Fatalf("without limits: %v", r.err)
		}
		owner.AgentLimits = AgentSessionLimits{1, 1, 1}
		for _, open := range []func(context.Context) (Target, error){
			func(context.Context) (Target, error) { panic("connect") },
			func(context.Context) (Target, error) { return Target{}, errors.New("failed") },
		} {
			if r := <-openInBackground(t.Context(), m, owner, open); r.err == nil {
				t.Fatal("expected connect failure")
			}
		}
		r := <-openInBackground(t.Context(), m, owner, func(context.Context) (Target, error) {
			return Target{Driver: &probeDriver{onClose: func() { panic("close") }}}, nil
		})
		if r.err != nil {
			t.Fatal(r.err)
		}
		m.Remove(r.sess.ID)
		release := closeSlowly(t, m, owner)
		if r := <-openInBackground(t.Context(), m, owner, agentTarget); !errors.Is(r.err, ErrAgentSessionLimit) {
			t.Fatalf("open before the close ended = %v", r.err)
		}
		release()
		synctest.Wait()
		if r := <-openInBackground(t.Context(), m, owner, agentTarget); r.err != nil {
			t.Fatal(r.err)
		}
		m.Close()
		if len(m.agents) != 0 {
			t.Fatal("slot retained")
		}
	})
}
