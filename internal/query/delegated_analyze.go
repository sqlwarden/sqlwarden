package query

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/execution"
)

// ErrAnalyzeUnavailable hides target details when a protected actual plan is unavailable.
var ErrAnalyzeUnavailable = errors.New("actual plan unavailable")

// AnalyzeInput requests execution of one bare SELECT, not an estimate.
type AnalyzeInput struct {
	ConnectionID   int64
	SQL            string
	ConfirmExecute bool
}

// AnalyzeDelegated requires explicit confirmation and both effective read and data
// change permissions. It runs one protected statement in a private agent session
// and returns a complete actual plan or an error, never the SELECT rows.
func (s *Service) AnalyzeDelegated(ctx context.Context, p access.Principal, in AnalyzeInput) (engine.ActualPlan, error) {
	start := time.Now()
	if !in.ConfirmExecute || in.ConnectionID <= 0 || validateExecute(ExecuteInput{SQL: in.SQL}) != nil {
		return engine.ActualPlan{}, ErrAnalyzeUnavailable
	}
	action := agentAction{operation: "queries:analyze", analyze: true, ref: access.ConnRef{ConnectionID: in.ConnectionID}, readOnly: true, countRate: true,
		authorize: func(ctx context.Context, p access.Principal, ref access.ConnRef) (agentAuthorization, error) {
			return s.authorizeAnalyze(ctx, p, ref, in.SQL)
		}}
	var plan engine.ActualPlan
	err := s.runAgentAction(ctx, p, action, start, func(ctx context.Context, session agentSession) (int, bool, error) {
		out, err := s.deps.Runtime.Query(ctx, session.scope, execution.QueryRequest{SessionID: session.info.ID, SQL: in.SQL, Limits: session.limits, Analyze: true})
		if errors.Is(err, execution.ErrStopUnconfirmed) {
			return 0, false, ErrStopUnconfirmed
		}
		if err == nil && (!out.Exhausted || out.CursorID != "" || out.Result != nil || out.ActualPlan.Format == "" || out.ActualPlan.Plan == "") {
			return 0, false, ErrAnalyzeUnavailable
		}
		if errors.Is(err, engine.ErrPlanTooLarge) {
			return 0, false, ErrRowTooLarge
		}
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return 0, false, err
			}
			return 0, false, ErrAnalyzeUnavailable
		}
		body, err := json.Marshal(out.ActualPlan)
		if err != nil || int64(len(body)) > session.limits.MaxBytes {
			return 0, false, ErrRowTooLarge
		}
		if ctx.Err() != nil {
			return 0, false, ctx.Err()
		}
		if end, ok := ctx.Deadline(); ok && !time.Now().Before(end) {
			return 0, false, context.DeadlineExceeded
		}
		plan = out.ActualPlan
		return 1, false, nil
	})
	if err != nil {
		return engine.ActualPlan{}, err
	}
	return plan, nil
}

func (s *Service) authorizeAnalyze(ctx context.Context, p access.Principal, ref access.ConnRef, sql string) (agentAuthorization, error) {
	ctx = access.BeginOperation(ctx)
	var none agentAuthorization
	read, err := s.deps.Requirer.Delegate(ctx, p, access.PermConnDQL)
	if err != nil {
		return none, err
	}
	grant, ok := read.Grant()
	if !ok {
		return none, ErrForbidden
	}
	if ref.WorkspaceID == 0 {
		ref, err = s.deps.Requirer.GrantedConnection(ctx, read, ref.ConnectionID)
		if err != nil {
			return none, err
		}
	}
	conn, ws, err := s.deps.Requirer.Connection(ctx, read, ref, access.PermConnDQL)
	if err != nil {
		return none, err
	}
	change, err := s.deps.Requirer.Delegate(ctx, p, access.PermConnDML)
	if err != nil {
		return none, err
	}
	if err = s.deps.Requirer.Authorize(ctx, change, ref.OrgID, ws.OwnerType, "connection", conn.ID, access.PermConnDML); err != nil {
		return none, err
	}
	planner, ok := s.deps.Analyzers.Classifier(conn.Driver).(engine.ActualPlanner)
	if !ok || planner.CheckAnalyze(ctx, sql) != nil {
		return none, ErrAnalyzeUnavailable
	}
	return s.agentBounds(ctx, read, ref, conn, ws, grant, false)
}
