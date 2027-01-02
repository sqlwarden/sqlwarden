package mcp

import (
	"context"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/query"
)

// gatedTools are listed only if a visible connection supports them.
var gatedTools = []string{runQueryName, analyzeName, applyName, applyBatchName, applyChangeName, explainName, openSessionName, nativeName}

// withDiscovery filters tools/list without changing registration or authorizing
// calls. Tool must be registered for every principal that can list connections.
func withDiscovery(c *catalog.Service, q *query.Service, tool Tool) Tool {
	register := tool.register
	tool.register = func(ctx context.Context, server *sdk.Server, p access.Principal) {
		register(ctx, server, p)
		server.AddReceivingMiddleware(toolDiscovery(c, q, p))
	}
	return tool
}

func toolDiscovery(c *catalog.Service, q *query.Service, p access.Principal) sdk.Middleware {
	return func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			result, err := next(ctx, method, req)
			if method != "tools/list" || err != nil {
				return result, err
			}
			list := result.(*sdk.ListToolsResult)
			listed := func(name string) bool {
				return slices.ContainsFunc(list.Tools, func(t *sdk.Tool) bool { return t.Name == name })
			}
			if !slices.ContainsFunc(gatedTools, listed) {
				return list, nil
			}
			labels, err := c.DiscoverDelegatedConnections(ctx, p)
			if err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "Could not list tools."}
			}
			available, canOpenManaged := availableTools(labels)
			canOpen := available[openSessionName]
			canFindCleanup := canOpen || q.HasOwnedAgentSession(ctx, p)
			list.Tools = slices.DeleteFunc(list.Tools, func(t *sdk.Tool) bool {
				switch t.Name {
				case openSessionName:
					return !canOpen
				case "execute_in_session", "commit":
					return !canOpenManaged
				case "list_sessions", "rollback", "close_session":
					return !canFindCleanup
				default:
					return slices.Contains(gatedTools, t.Name) && !available[t.Name]
				}
			})
			return list, nil
		}
	}
}

func availableTools(labels []catalog.ConnectionLabel) (available map[string]bool, canOpenManaged bool) {
	available = map[string]bool{}
	for _, label := range labels {
		tools := query.DelegatedTools(label.Driver, label.Operations).WithNative(label.Driver, label.Operations, label.NativeExecution)
		for name, support := range map[string]query.Support{
			runQueryName: tools.RunQuery, explainName: tools.ExplainQuery, analyzeName: tools.AnalyzeQuery,
			applyChangeName: tools.ApplyChange, applyName: tools.ApplyChange, applyBatchName: tools.ApplyBatch,
			nativeName: tools.ExecuteNative,
		} {
			available[name] = available[name] || support != query.ToolUnavailable
		}
		canOpenManaged = canOpenManaged || tools.OpenSession.ReadOnly != query.ToolUnavailable ||
			tools.OpenSession.WriteAuto != query.ToolUnavailable || tools.OpenSession.WriteManual != query.ToolUnavailable ||
			query.CanOpenLegacyWritableSession(label.Driver, label.Operations)
		available[openSessionName] = available[openSessionName] || canOpenManaged || tools.OpenSession.Native != query.ToolUnavailable
	}
	return available, canOpenManaged
}
