package query

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution"
)

type agentStatementError struct {
	cause   error
	message string
}

func (e *agentStatementError) Error() string { return e.cause.Error() }

func (e *agentStatementError) Unwrap() error { return e.cause }

// AgentStatementDiagnostic returns the target's SQL error for the authorized
// agent response only. The error's ordinary text is safe to log.
func AgentStatementDiagnostic(err error) (string, bool) {
	var diagnostic *agentStatementError
	if errors.As(err, &diagnostic) {
		return diagnostic.message, true
	}
	return "", false
}

func (s *Service) agentStatementError(session agentSession, err error) error {
	var target *execution.TargetError
	var failure *execution.Failure
	if err == nil || errors.As(err, &failure) || errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, execution.ErrStopUnconfirmed) ||
		errors.Is(err, engine.ErrStatementProtection) || !errors.As(err, &target) {
		return err
	}
	// TargetError alone also wraps transport and driver-internal failures.
	extractor, ok := s.deps.Analyzers.ErrorCodes(session.info.Driver)
	if !ok {
		return err
	}
	if _, ok = extractor.ErrorCode(target); !ok {
		return err
	}
	message := target.Error()
	if len(message) == 0 || int64(len(message)) > min(transaction.MaxStatementDiagnosticBytes, session.limits.MaxBytes) {
		return err
	}
	return &agentStatementError{cause: ErrChangeFailed, message: message}
}
