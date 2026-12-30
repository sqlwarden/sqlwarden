package mcp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/query"
)

// Tool registers a typed service call for requests with a matching permission.
type Tool struct {
	permissions []string
	register    func(context.Context, *sdk.Server, access.Principal)
}

// Define derives the input schema from In. Permissions filter discovery only;
// call must authorize the principal on every invocation.
func Define[In any](name, description string, permissions []string, readOnly, destructive bool, call func(context.Context, access.Principal, In) (any, error)) Tool {
	return define(sdk.Tool{Name: name, Description: description, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: readOnly, DestructiveHint: &destructive}}, permissions, call)
}

func define[In any](tool sdk.Tool, permissions []string, call func(context.Context, access.Principal, In) (any, error)) Tool {
	return Tool{permissions: permissions, register: func(request context.Context, s *sdk.Server, p access.Principal) {
		// Requests run at the same time, so each gets its own definition.
		def := tool
		sdk.AddTool(s, &def, func(ctx context.Context, _ *sdk.CallToolRequest, in In) (*sdk.CallToolResult, any, error) {
			// The November protocol detaches the tool context from its HTTP request.
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(request, cancel)
			defer stop()
			out, err := call(ctx, p, in)
			if session, ok := out.(query.AgentResult); ok && err != nil {
				return failure(sessionError(session, err)), nil, nil
			}
			if change, ok := out.(query.ChangeResult); ok && err != nil {
				return failure(changeError(change, err)), nil, nil
			}
			if err != nil {
				return failure(toolError(err)), nil, nil
			}
			if rows, ok := out.(*query.ResultSet); ok && rows.Truncated {
				return &sdk.CallToolResult{Meta: sdk.Meta{"sqlwarden/next_step": "Add a filter for the row limit or select fewer columns for the byte limit."}}, out, nil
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

var errInvalidArguments = errors.New("invalid tool arguments")

func toolError(err error) string {
	var schema *query.AgentSchemaRateError
	switch {
	case errors.Is(err, query.ErrStopUnconfirmed):
		return `{"code":"stop_unconfirmed","message":"The database did not confirm a stop."}`
	case errors.As(err, &schema):
		code := "schema_request_rate"
		if schema.Live {
			code = "schema_live_rate"
		}
		return fmt.Sprintf(`{"code":"%s","retry_after_seconds":%.0f}`, code, math.Ceil(schema.RetryAfter.Seconds()))
	case errors.Is(err, query.ErrAnalyzeUnavailable):
		return `{"code":"analyze_unavailable","message":"No actual plan available. Use one supported bare SELECT. Do not retry automatically."}`
	case errors.Is(err, query.ErrEstimateUnavailable):
		return `{"code":"explain_unavailable","message":"No estimated plan available. Use one supported read without EXPLAIN. The query did not run."}`
	case errors.Is(err, query.ErrReadRequired):
		return `{"code":"read_required","message":"run_query only runs reads. For one change, use apply_change (or apply_changes if that is the available tool). Your grant must allow the change."}`
	case errors.Is(err, query.ErrUnsupportedRead):
		return `{"code":"unsupported_read","message":"Use one supported read. If you requested a plan, this connection does not support that EXPLAIN form."}`
	case errors.Is(err, query.ErrReadOnlyUnsupported):
		return `{"code":"read_unsupported","message":"This connection does not support agent reads."}`
	case errors.Is(err, query.ErrRowTooLarge):
		return `{"code":"result_too_large","rows_returned":0,"message":"Byte limit reached. Select fewer columns."}`
	case errors.Is(err, query.ErrBrowseInput):
		return `{"code":"invalid_arguments","message":"Use an exact navigator path and a folder returned by browse_schema. Set offset only for a folder."}`
	case errors.Is(err, errSessionArguments):
		return `{"code":"invalid_arguments","message":"Set either mode, or access with an optional commit_mode."}`
	case errors.Is(err, query.ErrTableInput), errors.Is(err, errInvalidArguments):
		return `{"code":"invalid_arguments","message":"Check the tool input schema."}`
	case errors.Is(err, query.ErrSchemaNavigatorUnsupported), errors.Is(err, query.ErrSchemaUnsupported), errors.Is(err, query.ErrRelationshipsUnsupported), errors.Is(err, query.ErrDefinitionUnsupported):
		return `{"code":"unsupported_schema","message":"The database does not support this schema lookup."}`
	default:
		return actionError(err).encode()
	}
}

type actionProblem struct {
	Code            string `json:"code"`
	Message         string `json:"message,omitempty"`
	RetryAfter      int    `json:"retry_after_seconds,omitempty"`
	Outcome         string `json:"outcome,omitempty"`
	FailedStatement int    `json:"failed_statement,omitempty"`
}

func (p actionProblem) encode() string {
	body, _ := json.Marshal(p)
	return string(body)
}

func actionError(err error) actionProblem {
	var rate *query.AgentActionRateError
	switch {
	case errors.As(err, &rate):
		return actionProblem{Code: "action_rate", RetryAfter: int(math.Ceil(rate.RetryAfter.Seconds()))}
	case errors.Is(err, query.ErrAgentSessionLimit):
		return actionProblem{Code: "agent_session_limit", Message: "Wait for another agent action to finish, then retry."}
	case errors.Is(err, access.ErrNotFound), errors.Is(err, access.ErrForbidden):
		return actionProblem{Code: "not_available", Message: "Check your grant and connection access."}
	case errors.Is(err, context.DeadlineExceeded):
		return actionProblem{Code: "timed_out", Message: "Try a smaller request."}
	case errors.Is(err, context.Canceled):
		return actionProblem{Code: "cancelled", Message: "The call was cancelled."}
	default:
		if message, ok := query.AgentStatementDiagnostic(err); ok {
			return actionProblem{Code: "statement_error", Message: message}
		}
		return actionProblem{Code: "failed", Message: "Try again later."}
	}
}

// Tools binds MCP calls to the application's authorized services.
func Tools(c *catalog.Service, q *query.Service) []Tool {
	return append([]Tool{withDiscovery(c, q, ListConnections(c.ListDelegatedConnections)), browseSchema(q), findTables(q), describeTables(q), runQuery(q), explainQuery(q), analyzeQuery(q), applyChange(q), applyBatch(q), applyChanges(q)}, sessionTools(q)...)
}

// ListConnections adds planning hints only to labels selected by the authorized list service.
func ListConnections(list func(context.Context, access.Principal) ([]catalog.ConnectionLabel, error)) Tool {
	return Define("list_connections", "Choose a connection and a tool. support lists each tool and open_session mode: supported, conditional (the call checks a target prerequisite) or unavailable (the engine or your permissions rule it out). Each call rechecks access and statements. Never replace an unavailable tool with a weaker one. capabilities is the earlier form. Example: {}.", access.ListableConnectionPermissions, true, false, func(ctx context.Context, p access.Principal, _ struct{}) (any, error) {
		labels, err := list(ctx, p)
		if err != nil {
			return nil, err
		}
		type connection struct {
			ID           int64                   `json:"id"`
			Name         string                  `json:"name"`
			Workspace    string                  `json:"workspace"`
			Environment  string                  `json:"environment"`
			Driver       string                  `json:"driver"`
			Operations   []string                `json:"operations"`
			Capabilities query.AgentCapabilities `json:"capabilities"`
			Support      query.ToolSupport       `json:"support"`
		}
		items := make([]connection, len(labels))
		for i, label := range labels {
			items[i] = connection{
				ID: label.ID, Name: label.Name, Workspace: label.WorkspaceName, Environment: label.EnvironmentName,
				Driver: label.Driver, Operations: label.Operations,
				Capabilities: query.DelegatedCapabilities(label.Driver, label.Operations),
				Support:      query.DelegatedTools(label.Driver, label.Operations),
			}
		}
		return map[string]any{"items": items}, nil
	})
}

func browseSchema(s *query.Service) Tool {
	return Define("browse_schema", `List folder choices with {"connection_id":1}. Set folder to list children. Append a child's kind and name to its scope to browse that node. Continue the same folder with offset=next_offset. Pass table or view items directly to describe_tables.`, access.ListableConnectionPermissions, true, false, func(ctx context.Context, p access.Principal, in query.BrowseInput) (any, error) {
		if in.ConnectionID <= 0 || in.Offset < 0 || in.Folder == "" && in.Offset != 0 {
			return nil, errInvalidArguments
		}
		return s.BrowseSchema(ctx, p, in)
	})
}

func findTables(s *query.Service) Tool {
	type input struct {
		ID   int64  `json:"connection_id"`
		Name string `json:"name"`
	}
	return Define("find_tables", `Find tables and views by part of a name. Example: {"connection_id":1,"name":"invoice"}.`, access.ListableConnectionPermissions, true, false, func(ctx context.Context, p access.Principal, in input) (any, error) {
		if in.ID <= 0 || strings.TrimSpace(in.Name) == "" {
			return nil, errInvalidArguments
		}
		return s.FindTables(ctx, p, in.ID, in.Name)
	})
}

func describeTables(s *query.Service) Tool {
	type input struct {
		ID     int64            `json:"connection_id"`
		Refs   []query.TableRef `json:"refs"`
		Source bool             `json:"source,omitempty"`
	}
	return Define("describe_tables", `Inspect up to 20 find_tables results before writing SQL. Example: {"connection_id":1,"refs":[{"scope":[{"kind":"schema","name":"public"}],"kind":"table","name":"orders"}],"source":true}.`, access.ListableConnectionPermissions, true, false, func(ctx context.Context, p access.Principal, in input) (any, error) {
		if in.ID <= 0 || len(in.Refs) == 0 || len(in.Refs) > 20 {
			return nil, errInvalidArguments
		}
		return s.DescribeTables(ctx, p, in.ID, in.Refs, in.Source)
	})
}

// An explicit null or empty mode must not turn a plan request into a read.
type planMode string

// UnmarshalJSON accepts only an explicit non-executing plan request.
func (m *planMode) UnmarshalJSON(data []byte) error {
	var mode string
	if json.Unmarshal(data, &mode) != nil || mode != "plain" {
		return errInvalidArguments
	}
	*m = planMode(mode)
	return nil
}

const runQueryName = "run_query"

func runQuery(s *query.Service) Tool {
	type input struct {
		ID      int64    `json:"connection_id"`
		SQL     string   `json:"sql"`
		MaxRows *int     `json:"max_rows,omitempty"`
		Explain planMode `json:"explain,omitempty"`
	}
	return Define(runQueryName, `Run one read and return its rows. Refuses changes and scripts. For an estimated plan use explain_query. The earlier plan forms still work: explain set to plain on SQL Server, a plain EXPLAIN prefix elsewhere. If truncated, add a filter or select fewer columns.`, []string{access.PermConnDQL}, true, false, func(ctx context.Context, p access.Principal, in input) (any, error) {
		if in.ID <= 0 || strings.TrimSpace(in.SQL) == "" || in.MaxRows != nil && *in.MaxRows <= 0 {
			return nil, errInvalidArguments
		}
		read := query.RunDelegatedReadInput{RequestID: rand.Text(), ConnectionID: in.ID, SQL: in.SQL, PlainPlan: in.Explain != ""}
		if in.MaxRows != nil {
			read.MaxRows = *in.MaxRows
		}
		return s.RunDelegatedRead(ctx, p, read)
	})
}
