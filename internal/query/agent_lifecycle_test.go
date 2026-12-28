package query

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sqlwarden/internal/execution"
)

type idleRuntime struct {
	Runtime
	rollbacks, closes int
}

func (r *idleRuntime) Rollback(context.Context, execution.Scope, execution.SessionID) (execution.TxStatus, error) {
	r.rollbacks++
	return execution.TxStatus{}, nil
}
func (r *idleRuntime) Close(context.Context, execution.Scope, execution.SessionID) error {
	r.closes++
	return nil
}

func TestAgentIdleLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &idleRuntime{}
		s := New(Deps{Runtime: r})
		a := &interactive{last: time.Now(), status: AgentStatus{Open: true, Pending: 1, Mode: "manual"}, idleAuth: agentAuthorization{sessionIdle: 10 * time.Minute, transactionIdle: 2 * time.Minute, Deadline: time.Now().Add(time.Hour)}}
		a.schedule(s)
		<-time.After(2*time.Minute - time.Nanosecond)
		synctest.Wait()
		a.Lock()
		if r.rollbacks != 0 || r.closes != 0 {
			t.Fatal("early cleanup")
		}
		a.Unlock()
		<-time.After(time.Nanosecond)
		synctest.Wait()
		a.Lock()
		if r.rollbacks != 1 || r.closes != 0 || a.status.Open || a.status.Pending != 0 || a.status.Mode != "manual" {
			t.Fatal("transaction timeout did not preserve the session")
		}
		a.Unlock()
		<-time.After(8 * time.Minute)
		synctest.Wait()
		if r.rollbacks != 1 || r.closes != 1 {
			t.Fatal("idle timeout did not release the session")
		}
	})
}
