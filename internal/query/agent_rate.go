package query

import (
	"sync"
	"time"
)

// AgentActionRateError reports how long until the grant's next action window.
type AgentActionRateError struct{ RetryAfter time.Duration }

// Error includes the delay before retrying an agent action.
func (e *AgentActionRateError) Error() string {
	return "Agent action limit reached. Retry after " + e.RetryAfter.String() + "."
}

type agentActionRate struct {
	mu     sync.Mutex
	grants map[string]*actionWindow
}

type actionWindow struct {
	end   time.Time
	count int
}

func (r *agentActionRate) take(grant string, limit int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.grants == nil {
		r.grants = make(map[string]*actionWindow)
	}
	now := time.Now()
	w := r.grants[grant]
	if w == nil || !now.Before(w.end) {
		w = &actionWindow{end: now.Add(time.Minute)}
		r.grants[grant] = w
		time.AfterFunc(time.Minute, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.grants[grant] == w {
				delete(r.grants, grant)
			}
		})
	}
	if w.count >= limit {
		return &AgentActionRateError{RetryAfter: w.end.Sub(now)}
	}
	w.count++
	return nil
}
