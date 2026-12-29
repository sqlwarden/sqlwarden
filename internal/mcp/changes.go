package mcp

import (
	"context"
	"errors"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/query"
)

const applyName = "apply_changes"

func applyChanges(c *catalog.Service, q *query.Service) Tool {
	type input struct {
		ID            int64    `json:"connection_id"`
		Statements    []string `json:"statements"`
		ConfirmUnsafe bool     `json:"confirm_unsafe,omitempty"`
	}
	const description = `Apply one change per entry in statements. One entry uses native auto-commit. Multiple entries require one atomic transaction. Unsupported batches return not_started; never split them. Set confirm_unsafe only if all unfiltered updates and deletes are intended. If the outcome is unknown or the request is interrupted, check the target with a read if allowed; do not retry automatically.`
	permissions := []string{access.PermConnDML, access.PermConnDDL}
	tool := Define(applyName, description, permissions, false, true, func(ctx context.Context, p access.Principal, in input) (any, error) {
		if in.ID <= 0 || len(in.Statements) == 0 {
			return nil, errInvalidArguments
		}
		result, err := q.RunDelegatedChange(ctx, p, query.RunDelegatedChangeInput{ConnectionID: in.ID, Statements: in.Statements, ConfirmUnsafe: in.ConfirmUnsafe})
		if err != nil {
			return result, err
		}
		return map[string]any{"outcome": result.Outcome, "rows_affected": result.RowsAffected}, nil
	})
	register := tool.register
	tool.register = func(ctx context.Context, server *sdk.Server, p access.Principal) {
		register(ctx, server, p)
		server.AddReceivingMiddleware(changeDiscovery(c, p, permissions))
	}
	return tool
}

func changeDiscovery(c *catalog.Service, p access.Principal, permissions []string) sdk.Middleware {
	return func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			result, err := next(ctx, method, req)
			if method != "tools/list" || err != nil {
				return result, err
			}
			labels, err := c.DiscoverDelegatedConnections(ctx, p)
			if err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "Could not list tools."}
			}
			var visible, analyze bool
			for _, label := range labels {
				visible = visible || slices.ContainsFunc(permissions, func(perm string) bool { return slices.Contains(label.Operations, perm) })
				analyze = analyze || query.DelegatedCapabilities(label.Driver, label.Operations).AnalyzeQuery
			}
			if visible && analyze {
				return result, nil
			}
			list := result.(*sdk.ListToolsResult)
			reads := slices.ContainsFunc(list.Tools, func(t *sdk.Tool) bool { return t.Name == "run_query" })
			list.Tools = slices.DeleteFunc(list.Tools, func(t *sdk.Tool) bool {
				switch t.Name {
				case analyzeName:
					return !analyze
				case applyName:
					return !visible
				case "open_session", "commit", "rollback", "execute_in_session", "list_sessions", "close_session":
					return !reads && !visible
				}
				return false
			})
			return list, nil
		}
	}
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
