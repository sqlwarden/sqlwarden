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
	if retry := s.actions.take(c.GrantID, policy.AgentMaxActionsPerMinute); retry > 0 {
		s.deps.Logger.InfoContext(ctx, "agent action rate limit reached",
			slog.Int64("connection_id", connectionID), slog.String("grant_id", c.GrantID), slog.String("credential_id", c.ID))
		return &AgentActionRateError{RetryAfter: retry}
	}
	return nil
}

// AgentSchemaRateError reports the wait for a schema request slot, or a load
// slot if Live is true. Only the latter limit permits cached answers.
type AgentSchemaRateError struct {
	Live       bool
	RetryAfter time.Duration
}

// Error includes the delay before retrying a schema lookup.
func (e *AgentSchemaRateError) Error() string {
	return "Agent schema limit reached. Retry after " + e.RetryAfter.String() + "."
}

func (s *Service) takeSchemaSlot(ctx context.Context, p access.Principal, connectionID int64, live bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rate, limit := &s.schemaRequests, s.deps.SchemaRequestsPerMinute
	if live {
		rate, limit = &s.schemaLiveLoads, s.deps.SchemaLiveLoadsPerMinute
	}
	c := p.Credential
	if retry := rate.take(c.GrantID, limit); retry > 0 {
		s.deps.Logger.InfoContext(ctx, "agent schema rate limit reached",
			slog.Bool("live", live), slog.Int64("connection_id", connectionID), slog.String("grant_id", c.GrantID), slog.String("credential_id", c.ID))
		return &AgentSchemaRateError{Live: live, RetryAfter: retry}
	}
	return nil
}

type grantRate struct {
	mu     sync.Mutex
	grants map[string]*actionWindow
}

type actionWindow struct {
	end   time.Time
	count int
}

// take returns zero on admission or the remaining wait on refusal.
func (r *grantRate) take(grant string, limit int) time.Duration {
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
		return w.end.Sub(now)
	}
	w.count++
	return 0
}
