package exports

import (
	"context"
	"errors"
	"strings"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/resultstream"
	"github.com/sqlwarden/internal/jobs"
	"github.com/sqlwarden/internal/settings"
)

var (
	// ErrClassifierUnavailable reports an engine without a registered SQL
	// classifier. Exports must prove a statement is a single read query, so
	// there is no heuristic fallback.
	ErrClassifierUnavailable = errors.New("exports: sql classification is unavailable for this driver")
	// ErrSessionRequired reports a synchronous download without a database session
	// id.
	ErrSessionRequired = errors.New("exports: session id is required")
	// ErrValidation is the error every ValidationError matches.
	ErrValidation = errors.New("exports: validation failed")
)

var (
	errNotReadQuery   = errors.New("exports: statement is not a read query")
	errMultiStatement = errors.New("exports: more than one statement")
)

const (
	messageClassifierUnavailable = "SQL export is unavailable for this database because reliable SQL classification is not implemented."
	messageNotReadQuery          = "Only read queries can be exported."
	messageMultiStatement        = "Only a single query can be exported. Multi-query export isn't supported yet."
)

// ClassifierUnavailableMessage is the user-facing text for ErrClassifierUnavailable.
const ClassifierUnavailableMessage = messageClassifierUnavailable

// ValidationError reports input the export cannot accept, keyed by field.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Fields))
	for field, message := range e.Fields {
		parts = append(parts, field+": "+message)
	}
	return "exports: invalid input: " + strings.Join(parts, "; ")
}

func (e *ValidationError) Unwrap() error { return ErrValidation }

func validationError(field, message string) *ValidationError {
	return &ValidationError{Fields: map[string]string{field: message}}
}

// openError classifies a failure to open the export's database session.
// Credential and unexpected errors are returned as-is so the job fails without
// echoing them.
func openError(err error) error {
	var tunnelErr *execution.TunnelError
	var connectErr *execution.ConnectError
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, settings.ErrTargetDenied):
		return jobs.Permanent("export_target_blocked", settings.TargetDeniedMessage(err))
	case errors.Is(err, credentials.ErrNotFound):
		return jobs.Permanent("connection_not_found", "Connection was not found.")
	case errors.Is(err, execution.ErrTooManyClosing):
		return jobs.Permanent("too_many_closing_sessions", "Too many database sessions are still closing on this connection. Start the export again after one finishes closing.")
	case errors.Is(err, execution.ErrOpenRevoked):
		return jobs.Retryable("export_failed", "Export failed.")
	case errors.As(err, &tunnelErr), errors.As(err, &connectErr):
		return jobs.Retryable("export_connect_failed", "Could not connect to the target database.")
	default:
		return err
	}
}

func streamError(err error) error {
	switch {
	case errors.Is(err, resultstream.ErrByteLimitExceeded):
		return jobs.Permanent("export_too_large", "Export exceeded the configured size limit.")
	case errors.Is(err, resultstream.ErrCursorUnsupported):
		return jobs.Permanent("export_unsupported_driver", "This database does not support streaming exports.")
	case errors.Is(err, context.Canceled):
		return err
	default:
		return jobs.Retryable("export_failed", "Export failed.")
	}
}

// ErrorCategory names a stream failure for logs without echoing target text.
func ErrorCategory(err error) string {
	switch {
	case errors.Is(err, resultstream.ErrByteLimitExceeded):
		return "byte_limit_exceeded"
	case errors.Is(err, resultstream.ErrCursorUnsupported):
		return "unsupported_driver"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "target_error"
	}
}
