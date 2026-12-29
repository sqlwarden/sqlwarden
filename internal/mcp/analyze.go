package mcp

import (
	"context"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/query"
)

const analyzeName = "analyze_query"

func analyzeQuery(q *query.Service) Tool {
	type input struct {
		ID      int64  `json:"connection_id"`
		SQL     string `json:"sql"`
		Confirm bool   `json:"confirm_execute"`
	}
	const description = "Executes one bare nonlocking SELECT for an actual plan on supported PostgreSQL or MySQL. Requires conn:dql and conn:dml. Set confirm_execute to true only if execution is intended. Read-only transactions cannot prevent all side effects. Use a restricted target login. Output limits do not bound work. Never retry automatically."
	return Define(analyzeName, description, []string{access.PermConnDML}, false, true, func(ctx context.Context, p access.Principal, in input) (any, error) {
		if !in.Confirm || in.ID <= 0 || in.SQL == "" {
			return nil, errInvalidArguments
		}
		return q.AnalyzeDelegated(ctx, p, query.AnalyzeInput{ConnectionID: in.ID, SQL: in.SQL, ConfirmExecute: in.Confirm})
	})
}
