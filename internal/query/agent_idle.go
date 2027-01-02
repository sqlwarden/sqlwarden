package query

import (
	"context"
	"sync"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/execution"
)

// A burst of idle closes must not retain principals, sessions or an unbounded history.
type idleNotices struct {
	sync.Mutex
	next    int
	entries [256]*idleNotice
}

type idleNotice struct {
	key             readKey
	ref             access.ConnRef
	status          AgentStatus
	driver, outcome string
	timer           *time.Timer
}

func (n *idleNotices) record(key readKey, a *interactive) {
	n.Lock()
	defer n.Unlock()
	slot := &n.entries[n.next]
	n.next = (n.next + 1) % len(n.entries)
	if *slot != nil {
		(*slot).timer.Stop()
	}
	item := &idleNotice{key: key, ref: a.auth.Ref, status: a.publishedStatus(), driver: a.info.Driver, outcome: a.outcome}
	item.status.Open, item.status.Pending, item.status.Reason = false, 0, "idle_timeout"
	*slot = item
	item.timer = time.AfterFunc(2*execution.ReapInterval, func() {
		n.Lock()
		defer n.Unlock()
		if *slot == item {
			*slot = nil
		}
	})
}

func (s *Service) idleResult(ctx context.Context, p access.Principal, key readKey) (AgentResult, error) {
	var item *idleNotice
	n := &s.idleNotices
	n.Lock()
	for _, entry := range n.entries {
		if entry != nil && entry.key == key {
			item = entry
			break
		}
	}
	n.Unlock()
	if item == nil {
		return AgentResult{}, ErrNotFound
	}
	a := &interactive{status: item.status}
	a.info.Driver = item.driver
	if _, _, err := s.authorizeInteractive(ctx, p, item.ref, a, AgentRequest{Operation: "list_sessions"}); err != nil {
		return AgentResult{}, ErrNotFound
	}
	out := AgentResult{AgentStatus: &a.status, Outcome: item.outcome}
	if item.outcome == "unknown" {
		return out, ErrAgentUnknown
	}
	return out, ErrNotFound
}
