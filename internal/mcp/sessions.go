package mcp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/query"
)

func sessionTools(q *query.Service) []Tool {
	type open struct {
		ID     int64  `json:"connection_id"`
		Access string `json:"access"`
		Mode   string `json:"commit_mode,omitempty"`
	}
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
		Define("open_session", `Open an independent PostgreSQL or MySQL database session. Choose read_only (protected reads, auto only) or read_write. commit_mode defaults to auto. In manual commit mode the first statement starts a transaction. Access and mode stay fixed. run_query and apply_changes never join.`+rollback, permissions, false, false, func(ctx context.Context, p access.Principal, in open) (any, error) {
			return q.AgentSession(ctx, p, query.AgentRequest{Operation: "open_session", ConnectionID: in.ID, Access: in.Access, Mode: in.Mode})
		}),
		Define("execute_in_session", `Run exactly one statement, never a batch or transaction command. A rollback confirms only the database transaction, not nontransactional or external effects. Set confirm_unsafe only for intended unfiltered updates or deletes. Manual commit mode refuses MySQL DDL and allows only supported PostgreSQL DDL. DML alone cannot run SELECT. Writable SELECT needs both conn:dql and conn:dml. Permissions cover statements, not every effect: functions or triggers can change data or schema even without visible function calls. Use a restricted target login.`, permissions, false, true, func(ctx context.Context, p access.Principal, in statement) (any, error) {
			return q.AgentSession(ctx, p, query.AgentRequest{Operation: "execute_in_session", ID: in.ID, SQL: in.SQL, ConfirmUnsafe: in.Confirm})
		}),
		Define("list_sessions", "List your own database sessions under this grant and client. If inactivity continues, session_idle_deadline_at is when the session is due to close and roll back pending work. transaction_idle_deadline_at appears only for an earlier rollback. Both are UTC and omitted while busy. A longer limit does not extend a deadline due at the next cleanup check. Access revocation or expiry can end the session sooner. Listing does not reset idle time.", permissions, true, false, func(ctx context.Context, p access.Principal, _ struct{}) (any, error) {
			return q.AgentSession(ctx, p, query.AgentRequest{Operation: "list_sessions"})
		}),
	}
	for name, desc := range map[string]string{"commit": "Commit the transaction. Never retry an unknown outcome. The database session stays open. Call close_session when you finish using it.", "rollback": "Roll back the transaction and keep the session." + rollback, "close_session": "Close the session and roll back any open transaction." + rollback} {
		tools = append(tools, Define(name, desc, permissions, false, true, func(ctx context.Context, p access.Principal, in id) (any, error) {
			return q.AgentSession(ctx, p, query.AgentRequest{Operation: name, ID: in.ID})
		}))
	}
	return tools
}

func sessionError(out query.AgentResult, err error) string {
	problem := actionError(err)
	switch {
	case errors.Is(err, query.ErrAgentIdle):
		problem = actionProblem{Code: "transaction_idle_timeout", Message: "The database rolled back the idle transaction. The session remains open."}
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
	case errors.Is(err, query.ErrUnsupportedChange):
		problem = actionProblem{Code: "unsupported", Message: "Check the access, mode and single statement."}
	case errors.Is(err, query.ErrAgentUnknown):
		problem = actionProblem{Code: "unknown", Message: "Check the target. Do not retry automatically."}
		out.Outcome = "unknown"
	}
	body, _ := json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Retry   int    `json:"retry_after_seconds,omitempty"`
		query.AgentResult
	}{problem.Code, problem.Message, problem.RetryAfter, out})
	return string(body)
}
