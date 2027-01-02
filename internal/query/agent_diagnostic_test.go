package query

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/execution"
)

func TestAgentStatementDiagnostic(t *testing.T) {
	const detail = "column feedback_detail does not exist"
	native := &execution.TargetError{Err: &pgconn.PgError{Code: "42703", Message: detail}}
	s := &Service{deps: Deps{Analyzers: EngineAnalyzers{}}}
	session := agentSession{info: execution.SessionInfo{Driver: "postgres"}, limits: execution.Limits{MaxBytes: 1024}}
	got := s.agentStatementError(session, native)
	if text, ok := AgentStatementDiagnostic(got); !ok || !strings.Contains(text, detail) || strings.Contains(got.Error(), detail) {
		t.Fatal("native error is not confined to the client diagnostic")
	}
	for _, err := range []error{
		&execution.TargetError{Err: errors.New(detail)},
		native.Err,
		errors.Join(context.Canceled, native),
		errors.Join(engine.ErrStatementProtection, native),
		errors.Join(execution.ErrStopUnconfirmed, native),
		&execution.Failure{Code: execution.FailureExecutionOutcomeUnknown, Err: native},
	} {
		if _, ok := AgentStatementDiagnostic(s.agentStatementError(session, err)); ok {
			t.Errorf("internal error %T became a statement diagnostic", err)
		}
	}
	session.limits.MaxBytes = 12
	if _, ok := AgentStatementDiagnostic(s.agentStatementError(session, native)); ok {
		t.Fatal("diagnostic exceeded the configured byte limit")
	}
}
