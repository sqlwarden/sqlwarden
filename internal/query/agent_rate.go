package query

import (
	"context"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/sqlwarden/internal/access"
)

// AgentActionRateError reports how long until the grant's next action window.
type AgentActionRateError struct{ RetryAfter time.Duration }

// Error includes the delay before retrying an agent action.
func (e *AgentActionRateError) Error() string {
	return "Agent action limit reached. Retry after " + e.RetryAfter.String() + "."
}

func (s *Service) takeAgentAction(ctx context.Context, p access.Principal, connectionID int64) error {
	orgID, err := s.deps.Requirer.AgentActionOrg(ctx, p)
	var policy Policy
	if err == nil {
		var ws access.Workspace
		if orgID != 0 {
			ws.OwnerType, ws.OwnerID = "org", orgID
		}
		policy, err = s.deps.Settings.ForWorkspace(ctx, ws)
	}
	c := p.Credential
	if err != nil {
		// A lookup failure consumes a place even though we cannot decide the limit.
		_ = s.actions.take(c.GrantID, math.MaxInt)
		return err
	}
	if policy.AgentMaxActionsPerMinute <= 0 {
		return ErrForbidden
	}
	if err := s.actions.take(c.GrantID, policy.AgentMaxActionsPerMinute); err != nil {
		s.deps.Logger.InfoContext(ctx, "agent action rate limit reached",
			slog.Int64("connection_id", connectionID), slog.String("grant_id", c.GrantID), slog.String("credential_id", c.ID))
		return err
	}
	return nil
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
