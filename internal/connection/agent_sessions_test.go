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
				got := int(calls.Load())
				close(gate)
				if got != limit {
					t.Fatalf("%d connects started, want %d", got, limit)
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
				start := time.Now()
				accepted := 0
				for _, result := range results {
					r := <-result
					if r.err == nil {
						accepted++
					} else if !errors.Is(r.err, ErrAgentSessionLimit) {
						t.Fatal(r.err)
					}
				}
				if accepted != limit || int(calls.Load()) != limit || time.Since(start) != 3*time.Second {
					t.Fatalf("%d sessions, %d connects after %v", accepted, calls.Load(), time.Since(start))
				}
				m.Close()
				if len(m.agents) != 0 {
					t.Fatal("shutdown retained slots")
				}
			})
		})
	}
}

func TestAgentSessionWaitEnds(t *testing.T) {
	for reason, want := range map[string]error{"cancel": context.Canceled, "deadline": context.DeadlineExceeded, "revoke": ErrOpeningRevoked, "shutdown": ErrManagerClosed} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := New(time.Hour)
				defer m.Close()
				owner := agentOwner
				owner.AgentLimits.PerGrant = 1
				if r := <-openInBackground(t.Context(), m, owner, agentTarget); r.err != nil {
					t.Fatal(r.err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				start := time.Now()
				waiting := openInBackground(ctx, m, owner, func(context.Context) (Target, error) {
					t.Error("waiter reached target")
					return Target{}, errors.New("unexpected connect")
				})
				synctest.Wait()
				var elapsed time.Duration
				switch reason {
				case "cancel":
					cancel()
				case "deadline":
					elapsed = time.Second
				case "revoke":
					if _, err := m.RemoveForGrant(t.Context(), owner.GrantID); err != nil {
						t.Fatal(err)
					}
				case "shutdown":
					m.Close()
				}
				if r := <-waiting; !errors.Is(r.err, want) || time.Since(start) != elapsed {
					t.Fatalf("wait ended after %v with %v, want %v after %v", time.Since(start), r.err, want, elapsed)
				}
				m.Close()
				if len(m.agents) != 0 {
					t.Fatal("slot retained")
				}
			})
		})
	}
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
		start := time.Now()
		var calls atomic.Int32
		waiting := openInBackground(t.Context(), m, owner, func(ctx context.Context) (Target, error) { calls.Add(1); return agentTarget(ctx) })
		synctest.Wait()
		if calls.Load() != 0 {
			t.Error("reused slot during revoked connect")
		}
		close(gate.release)
		synctest.Wait()
		if calls.Load() != 0 {
			t.Error("reused slot during late close")
		}
		close(finish)
		if r := <-waiting; r.err != nil || time.Since(start) != 0 {
			t.Fatalf("after late close: %v after %v", r.err, time.Since(start))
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
		owner := agentOwner
		owner.AgentLimits.PerConnection = 1
		release := closeSlowly(t, m, owner)
		owner.AccountID, owner.GrantID = "bob", "another"
		waiting := openInBackground(t.Context(), m, owner, agentTarget)
		synctest.Wait()
		start := time.Now()
		closed := inBackground(m.Close)
		if r := <-waiting; !errors.Is(r.err, ErrManagerClosed) || time.Since(start) != 0 {
			t.Fatalf("shutdown wait = %v after %v", r.err, time.Since(start))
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
		next := openInBackground(t.Context(), m, owner, agentTarget)
		synctest.Wait()
		select {
		case <-next:
			t.Fatal("admitted before close")
		default:
		}
		release()
		if r := <-next; r.err != nil {
			t.Fatal(r.err)
		}
		m.Close()
		if len(m.agents) != 0 {
			t.Fatal("slot retained")
		}
	})
}
