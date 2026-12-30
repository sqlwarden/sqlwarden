package query

import (
	"context"
	"fmt"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/explain"
)

// ErrEstimateUnavailable refuses an estimated plan. The query did not run.
var ErrEstimateUnavailable = fmt.Errorf("estimated plan unavailable: %w", ErrForbidden)

// estimatedPlan is the engine's request for the plan of one bare read.
type estimatedPlan struct {
	driver, sql string
	// native selects [engine.ReadOnlyPlanner] instead of a plan statement.
	native bool
}

// estimate builds the plan request for sql, which the caller has classified as
// one read. It does not use the target.
func (s *Service) estimate(ctx context.Context, driver, sql string, analyzer classifier.Classifier) (estimatedPlan, error) {
	if _, ok := analyzer.(engine.ReadOnlyDriver); !ok {
		return estimatedPlan{}, ErrEstimateUnavailable
	}
	if planner, ok := analyzer.(engine.ReadOnlyPlanner); ok {
		if planner.CheckPlainPlan(ctx, sql) != nil {
			return estimatedPlan{}, ErrEstimateUnavailable
		}
		return estimatedPlan{driver: driver, sql: sql, native: true}, nil
	}
	agent, ok := analyzer.(classifier.AgentClassifier)
	if !ok || !agent.AgentStatements().PlainExplain {
		return estimatedPlan{}, ErrEstimateUnavailable
	}
	explainer, ok := s.deps.Analyzers.Explainer(driver)
	if !ok {
		return estimatedPlan{}, ErrEstimateUnavailable
	}
	plan, err := explainer.Explain(sql, explain.ModePlain)
	// The read-only runner takes one statement, so it cannot run setup work.
	if err != nil || len(plan.Setup) != 0 || len(plan.Teardown) != 0 {
		return estimatedPlan{}, ErrEstimateUnavailable
	}
	cl, err := analyzer.Classify(ctx, classifier.Request{SQL: plan.Statement})
	if err != nil {
		return estimatedPlan{}, err
	}
	if cl.StatementCount != 1 || cl.Kind != classifier.KindDQL {
		return estimatedPlan{}, ErrEstimateUnavailable
	}
	return estimatedPlan{driver: driver, sql: plan.Statement}, nil
}
