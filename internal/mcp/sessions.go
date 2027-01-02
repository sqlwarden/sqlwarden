package mcp

import (
	"context"
	"encoding/json"
	"errors"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/query"
)

const openSessionName = "open_session"

var errSessionArguments = errors.New("conflicting session arguments")

// The inferred schema cannot limit mode or refuse null for optional strings.
const openSchema = `{"type":"object","required":["connection_id"],"additionalProperties":false,"properties":{
"connection_id":{"type":"integer"},
"mode":{"type":"string","enum":["read_only","write_auto","write_manual","native"]},
"access":{"type":"string","description":"Earlier form: read_only or read_write. Do not combine with mode."},
"commit_mode":{"type":"string","description":"Earlier form, with access: auto or manual."}}}`

// Pointers keep an empty argument apart from a missing one.
type openInput struct {
	ID         int64   `json:"connection_id"`
	Mode       *string `json:"mode"`
	Access     *string `json:"access"`
	CommitMode *string `json:"commit_mode"`
}

func (in openInput) request() (query.AgentRequest, error) {
	out := query.AgentRequest{Operation: openSessionName, ConnectionID: in.ID}
	if (in.Mode == nil) == (in.Access == nil) || in.Mode != nil && in.CommitMode != nil {
		return out, errSessionArguments
	}
	if in.Mode != nil {
		out.SessionMode = *in.Mode
		return out, nil
	}
	out.Access = *in.Access
	if in.CommitMode != nil {
		out.Mode = *in.CommitMode
	}
	return out, nil
}

func openSession(q *query.Service, permissions []string, note string) Tool {
	const description = `Open a database session of its own. Set mode: read_only (protected reads; requires conn:dql), write_auto (each change commits at once; no commit or rollback calls) or write_manual (changes wait for commit or rollback). The managed writable modes require conn:dql and conn:dml. Native mode requires exact conn:execute and organization opt-in; use execute_native, including for SQL transaction commands. Check support for each mode in list_connections; an unsupported mode is refused, never replaced. The mode stays fixed. Native mode reports no managed transaction state. A different execution mode never joins the session.`
	destructive := false
	tool := sdk.Tool{Name: openSessionName, Description: description + note, InputSchema: json.RawMessage(openSchema), Annotations: &sdk.ToolAnnotations{DestructiveHint: &destructive}}
	return define(tool, permissions, func(ctx context.Context, p access.Principal, in openInput) (any, error) {
		request, err := in.request()
		if err != nil {
			return nil, err
		}
		return q.AgentSession(ctx, p, request)
	})
}

func sessionTools(q *query.Service) []Tool {
	type id struct {
		ID string `json:"session_id"`
	}
	type statement struct {
		ID      string `json:"session_id"`
		SQL     string `json:"sql"`
		Confirm bool   `json:"confirm_unsafe,omitempty"`
	}
	permissions := []string{access.PermConnDQL, access.PermConnDML, access.PermConnDDL}
	const rollback = " Rollback confirms the database transaction only. It cannot undo nontransactional or external effects, including indirect MySQL writes."
	tools := []Tool{
		openSession(q, permissions, rollback),
		Define("execute_in_session", `Run exactly one statement, never a batch or transaction command. A rollback confirms only the database transaction, not nontransactional or external effects. Set confirm_unsafe only for intended unfiltered updates or deletes. Manual commit mode refuses MySQL DDL and allows only supported PostgreSQL DDL. DML alone cannot run SELECT. Writable SELECT needs both conn:dql and conn:dml. Permissions cover statements, not every effect: functions or triggers can change data or schema even without visible function calls. Use a restricted target login.`, permissions, false, true, func(ctx context.Context, p access.Principal, in statement) (any, error) {
			return q.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: in.ID, SQL: in.SQL, ConfirmUnsafe: in.Confirm})
		}),
		Define("list_sessions", "List your own database sessions under this grant and client. If inactivity continues, session_idle_deadline_at is when the session is due to close and roll back pending work. transaction_idle_deadline_at appears only for an earlier rollback. Both are UTC and omitted while busy. A longer limit does not extend a deadline due at the next cleanup check. Access revocation or expiry can end the session sooner. Listing does not reset idle time.", permissions, true, false, func(ctx context.Context, p access.Principal, _ struct{}) (any, error) {
			return q.AgentSession(ctx, p, query.AgentRequest{Operation: "list_sessions"})
		}),
	}
	for name, desc := range map[string]string{"commit": "Commit the transaction of a session in manual commit mode. Never retry an unknown outcome. The database session stays open. Call close_session when you finish using it.", "rollback": "Roll back the transaction of a session in manual commit mode and keep the session." + rollback, "close_session": "Close the session. In managed modes this rolls back pending work. Native mode discards the connection without reporting rollback." + rollback} {
		tools = append(tools, Define(name, desc, permissions, false, true, func(ctx context.Context, p access.Principal, in id) (any, error) {
			return q.AgentSession(ctx, p, query.AgentRequest{Operation: name, ID: in.ID})
		}))
	}
	return tools
}

func sessionError(out query.AgentResult, err error) string {
	if errors.Is(err, query.ErrNativeUnavailable) || errors.Is(err, query.ErrNativeConfirmation) || errors.Is(err, query.ErrValidation) {
		return toolError(err)
	}
	problem := actionError(err)
	switch {
	case errors.Is(err, query.ErrAgentIdle):
		problem = actionProblem{Code: "transaction_idle_timeout", Message: "The database rolled back the idle transaction. The session remains open."}
	case errors.Is(err, query.ErrRowTooLarge) && out.Outcome == "completed":
		problem = actionProblem{Code: "result_too_large", Message: "The statement completed but its result does not fit. Do not retry automatically."}
	case errors.Is(err, query.ErrRowTooLarge):
		problem = actionProblem{Code: "result_too_large", Message: "Select fewer columns."}
	case errors.Is(err, query.ErrAgentSessionLimit):
		problem = actionProblem{Code: "agent_session_limit", Message: "Close an idle session or wait for a running action to finish."}
	case errors.Is(err, query.ErrAgentBusy):
		problem = actionProblem{Code: "busy", Message: "Wait for the current session action to finish."}
	case errors.Is(err, query.ErrAgentSelect):
		problem = actionProblem{Code: "permission_required", Message: "A writable SELECT requires both conn:dql and conn:dml."}
	case errors.Is(err, query.ErrUnsafeConfirmation):
		problem = actionProblem{Code: "confirmation_required", Message: "Set confirm_unsafe to true only for an intended unfiltered update or delete."}
	case errors.Is(err, query.ErrReadOnlyUnsupported):
		problem = actionProblem{Code: "unsupported", Message: "The connection could not verify protected read-only session support."}
	case errors.Is(err, query.ErrManualCommitUnsupported):
		problem = actionProblem{Code: "unsupported", Message: "The connection could not verify manual commit support. Ask your database administrator to check the target prerequisites."}
	case errors.Is(err, query.ErrUnsupportedChange):
		problem = actionProblem{Code: "unsupported", Message: "Check the access, mode and single statement."}
	case errors.Is(err, query.ErrAgentUnknown):
		problem = actionProblem{Code: "unknown", Message: "Check the target. Do not retry automatically."}
		out.Outcome = "unknown"
	}
	body, _ := json.Marshal(out)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(body, &fields)
	fields["code"], _ = json.Marshal(problem.Code)
	fields["message"], _ = json.Marshal(problem.Message)
	if problem.RetryAfter > 0 {
		fields["retry_after_seconds"], _ = json.Marshal(problem.RetryAfter)
	}
	body, _ = json.Marshal(fields)
	return string(body)
}
