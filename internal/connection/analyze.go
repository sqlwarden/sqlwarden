package connection

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
)

// Analyze executes only a protected actual plan on a private read-only session.
// Cancellation includes rollback and never returns a late plan.
func (s *Session) Analyze(ctx context.Context, query string, opts cursor.ScanOptions) (engine.ActualPlan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touch()
	planner, ok := s.Conn.(engine.ActualPlanner)
	if !ok || !s.private || !s.analyze || s.GrantID == "" || !s.readOnly || s.agentEnded != nil || s.txMode == TxModeManual {
		return engine.ActualPlan{}, engine.ErrReadOnlyUnsupported
	}
	protected, err := planner.ReadOnly()
	if err != nil {
		return engine.ActualPlan{}, err
	}
	var plan engine.ActualPlan
	err = s.runStatement(ctx, "actual plan", true, protected, func(ctx context.Context) error {
		st := s.newStatement(ctx)
		untrack := s.track(st)
		defer untrack()
		var inner error
		plan, inner = planner.Analyze(st.stmtCtx, query, opts, st.ctx.Err)
		if inner == nil {
			inner = st.ctx.Err()
		}
		return st.end(inner)
	})
	if errors.Is(err, engine.ErrPlanStopUnconfirmed) {
		return engine.ActualPlan{}, ErrStopUnconfirmed
	}
	if err != nil {
		return engine.ActualPlan{}, err
	}
	return plan, nil
}
