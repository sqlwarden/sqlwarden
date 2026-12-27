package mcp

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/catalog"
)

// Tool registers a typed service call for requests with a matching permission.
type Tool struct {
	permissions []string
	register    func(context.Context, *sdk.Server, access.Principal)
}

// Define derives the input schema from In. Permissions filter discovery only;
// call must authorize the principal on every invocation.
func Define[In any](name, description string, permissions []string, readOnly, destructive bool, call func(context.Context, access.Principal, In) (any, error)) Tool {
	return Tool{permissions: permissions, register: func(request context.Context, s *sdk.Server, p access.Principal) {
		def := &sdk.Tool{Name: name, Description: description, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: readOnly, DestructiveHint: &destructive}}
		sdk.AddTool(s, def, func(ctx context.Context, _ *sdk.CallToolRequest, in In) (*sdk.CallToolResult, any, error) {
			// The November protocol detaches the tool context from its HTTP request.
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(request, cancel)
			defer stop()
			out, err := call(ctx, p, in)
			if err != nil {
				return failure(toolError(err)), nil, nil
			}
			return nil, out, nil
		})
	}}
}

// SDK errors can echo unknown tool names and invalid arguments. The service
// errors below already have public messages and do not carry a Go error.
func safeToolErrors(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		result, err := next(ctx, method, req)
		if method != "tools/call" {
			return result, err
		}
		if err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "Check the tool name and arguments."}
		}
		if call, ok := result.(*sdk.CallToolResult); ok && call.GetError() != nil {
			return failure(`{"code":"invalid_arguments","message":"Check the tool input schema."}`), nil
		}
		return result, nil
	}
}

func failure(message string) *sdk.CallToolResult {
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: message}}}
}

func toolError(err error) string {
	switch {
	case errors.Is(err, access.ErrNotFound), errors.Is(err, access.ErrForbidden):
		return `{"code":"not_available","message":"Check your grant and connection access."}`
	case errors.Is(err, context.DeadlineExceeded):
		return `{"code":"timed_out","message":"Try a smaller request."}`
	case errors.Is(err, context.Canceled):
		return `{"code":"cancelled","message":"The call was cancelled."}`
	default:
		return `{"code":"failed","message":"Try again later."}`
	}
}

// ListConnections exposes only labels selected by the authorized list service.
func ListConnections(list func(context.Context, access.Principal) ([]catalog.ConnectionLabel, error)) Tool {
	return Define("list_connections", "List accessible connections with their IDs, workspaces and environments.", access.ListableConnectionPermissions, true, false, func(ctx context.Context, p access.Principal, _ struct{}) (any, error) {
		labels, err := list(ctx, p)
		if err != nil {
			return nil, err
		}
		type connection struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			Workspace   string `json:"workspace"`
			Environment string `json:"environment"`
		}
		items := make([]connection, len(labels))
		for i, label := range labels {
			items[i] = connection{label.ID, label.Name, label.WorkspaceName, label.EnvironmentName}
		}
		return map[string]any{"items": items}, nil
	})
}
