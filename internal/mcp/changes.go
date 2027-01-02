package mcp

import (
	"context"
	"errors"
	"strings"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/query"
)

const (
	applyName       = "apply_changes"
	applyChangeName = "apply_change"
	applyBatchName  = "apply_batch"
)

func applyChange(q *query.Service) Tool {
	type input struct {
		ID            int64  `json:"connection_id"`
		SQL           string `json:"sql"`
		ConfirmUnsafe bool   `json:"confirm_unsafe,omitempty"`
	}
	const description = `Run and save one data or schema change. It commits at once and cannot be rolled back. Refuses reads, plans, scripts and transaction commands. Set confirm_unsafe only if an unfiltered update or delete is intended. If the outcome is unknown, check the target; do not retry automatically.`
	return Define(applyChangeName, description, []string{access.PermConnDML, access.PermConnDDL}, false, true, func(ctx context.Context, p access.Principal, in input) (any, error) {
		if in.ID <= 0 || strings.TrimSpace(in.SQL) == "" {
			return nil, errInvalidArguments
		}
		return runChange(ctx, q, p, query.RunDelegatedChangeInput{ConnectionID: in.ID, Statements: []string{in.SQL}, ConfirmUnsafe: in.ConfirmUnsafe})
	})
}

type changeList struct {
	ID            int64    `json:"connection_id"`
	Statements    []string `json:"statements"`
	ConfirmUnsafe bool     `json:"confirm_unsafe,omitempty"`
}

func applyBatch(q *query.Service) Tool {
	const description = `Run row changes in one transaction and commit only if all succeed. Requires conn:dql and conn:dml. Pass one INSERT, UPDATE or DELETE per entry. Refuses reads, schema changes and connections without support before anything runs; it never splits the batch or retries. Set confirm_unsafe only if all unfiltered updates and deletes are intended. If the outcome is unknown, check the target.`
	return Define(applyBatchName, description, []string{access.PermConnDML}, false, true, func(ctx context.Context, p access.Principal, in changeList) (any, error) {
		if in.ID <= 0 || len(in.Statements) == 0 {
			return nil, errInvalidArguments
		}
		return runChange(ctx, q, p, query.RunDelegatedChangeInput{ConnectionID: in.ID, Statements: in.Statements, ConfirmUnsafe: in.ConfirmUnsafe, Atomic: true})
	})
}

func applyChanges(q *query.Service) Tool {
	const description = `Earlier form. Prefer apply_change for one change and apply_batch for several row changes. Apply one change per entry in statements. One entry uses native auto-commit. Multiple entries require one atomic transaction. Unsupported batches return not_started; never split them. Set confirm_unsafe only if all unfiltered updates and deletes are intended. If the outcome is unknown or the request is interrupted, check the target with a read if allowed; do not retry automatically.`
	return Define(applyName, description, []string{access.PermConnDML, access.PermConnDDL}, false, true, func(ctx context.Context, p access.Principal, in changeList) (any, error) {
		if in.ID <= 0 || len(in.Statements) == 0 {
			return nil, errInvalidArguments
		}
		return runChange(ctx, q, p, query.RunDelegatedChangeInput{ConnectionID: in.ID, Statements: in.Statements, ConfirmUnsafe: in.ConfirmUnsafe})
	})
}

func runChange(ctx context.Context, q *query.Service, p access.Principal, in query.RunDelegatedChangeInput) (any, error) {
	result, err := q.RunDelegatedChange(ctx, p, in)
	if err != nil {
		return result, err
	}
	return map[string]any{"outcome": result.Outcome, "rows_affected": result.RowsAffected}, nil
}

func changeError(result query.ChangeResult, err error) string {
	problem := actionError(err)
	switch {
	case result.Outcome == "unknown":
		problem = actionProblem{Code: "unknown", Message: "Check the target with a read if allowed; do not retry automatically."}
	case errors.Is(err, query.ErrUnsafeConfirmation):
		problem = actionProblem{Code: "confirmation_required", Message: "Set confirm_unsafe to true only if all unfiltered updates and deletes are intended."}
	case errors.Is(err, query.ErrUnsupportedChange):
		problem = actionProblem{Code: "unsupported_change", Message: "Use supported changes only. Do not split an unsupported batch."}
	case problem.Code == "failed":
		problem.Message = "The change failed."
	}
	problem.Outcome = result.Outcome
	if problem.Code != "not_available" {
		problem.FailedStatement = result.FailedStatement
	}
	return problem.encode()
}
