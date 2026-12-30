package execution

import (
	"errors"

	"github.com/sqlwarden/internal/engine"
)

// ErrAgentSessionLimit means the agent action may retry when a session ends.
var ErrAgentSessionLimit = errors.New("agent session limit reached")

// ErrReadOnlyUnsupported means the requested action cannot run in read-only mode.
var ErrReadOnlyUnsupported = engine.ErrReadOnlyUnsupported

// ErrReadOnlyViolation means the engine or database refused a change in read-only mode.
var ErrReadOnlyViolation = engine.ErrReadOnlyViolation

// FailureCode is stable across local errors and future remote status mapping.
type FailureCode string

// The failure codes a runtime reports.
const (
	FailureSessionNotFound         FailureCode = "session_not_found"
	FailureCursorLost              FailureCode = "cursor_lost"
	FailureTransactionLost         FailureCode = "transaction_lost"
	FailureExecutionOutcomeUnknown FailureCode = "execution_outcome_unknown"
	FailureLimitExceeded           FailureCode = "limit_exceeded"
)

// Failure carries a stable machine-readable runtime failure code while
// retaining the underlying error for errors.Is and errors.As checks.
type Failure struct {
	Code      FailureCode
	Retryable bool
	Err       error
}

func (e *Failure) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return string(e.Code)
}

// Unwrap exposes the underlying local or transport error.
func (e *Failure) Unwrap() error { return e.Err }

// TargetError is an error the target database or its driver returned for a
// statement or read. Its message originates from the target and is meant for
// the user who issued the statement; errors without this type are internal.
type TargetError struct {
	Err error
}

func (e *TargetError) Error() string { return e.Err.Error() }

func (e *TargetError) Unwrap() error { return e.Err }

// ConnectError reports that the driver could not be built or the target
// refused or failed the connection attempt. Like TargetError its message is
// meant for the user; credential and policy-store failures never carry it.
type ConnectError struct {
	Err    error
	Driver string
}

func (e *ConnectError) Error() string { return e.Err.Error() }

func (e *ConnectError) Unwrap() error { return e.Err }

// InterruptedError reports what the interrupt of a statement or fetch ended
// besides the statement. It wraps the error of the statement, and is used only
// when at least one field is true.
type InterruptedError struct {
	Err error
	// SessionClosed reports that the database session is gone.
	SessionClosed bool
	// TransactionRolledBack reports that a transaction from before the statement
	// is gone. A closed session rolls it back when it ends on the target.
	TransactionRolledBack bool
}

func (e *InterruptedError) Error() string { return e.Err.Error() }

// Unwrap returns the error of the statement.
func (e *InterruptedError) Unwrap() error { return e.Err }

// CursorStoppedError reports a fetch from a cursor that was stopped by other
// work in its transaction. It matches ErrCursorLost.
type CursorStoppedError struct {
	Reason StopReason
}

func (e *CursorStoppedError) Error() string {
	return ErrCursorLost.Error() + ": stopped by a " + string(e.Reason)
}

// Is matches ErrCursorLost.
func (e *CursorStoppedError) Is(target error) bool { return target == ErrCursorLost }

// Errors a runtime returns for callers to match with errors.Is. A database
// session outside the caller's scope is reported as ErrSessionNotFound. An
// interrupted statement's error also matches ErrStopUnconfirmed when the target
// is not known to have stopped it, so it may still be running there.
// ErrNotStarted means that a statement or commit was cancelled while it waited
// for a cursor to end: it changed nothing, and the session and its transaction
// are kept. ErrOpenRevoked means that a revocation ended the session while it was
// being opened: the caller must authorize again before it retries. ErrStillClosing
// means that revoked sessions can no longer be used but had not all ended when the
// caller's context did; they go on closing without a retry. ErrTooManyClosing means
// the account must wait for a database session of the same kind (editor, export, or
// grant) on the connection to finish closing before opening another one.
var (
	ErrSessionNotFound = errors.New("execution session not found")
	ErrOpenRevoked     = errors.New("execution session was ended while it was being opened")
	ErrStillClosing    = errors.New("execution sessions are still closing")
	ErrTooManyClosing  = errors.New("too many execution sessions are still closing")
	ErrCursorLost      = errors.New("execution cursor is no longer available")
	ErrTransactionLost = errors.New("execution transaction is no longer available")
	// ErrAgentRolledBack reports a confirmed full rollback after failed savepoint
	// recovery. The error of an interrupted statement also matches its context error.
	ErrAgentRolledBack          = errors.New("agent transaction rolled back")
	ErrOutcomeUnknown           = errors.New("execution outcome is unknown")
	ErrStopUnconfirmed          = errors.New("execution stop is not confirmed by the target")
	ErrNotStarted               = errors.New("execution was cancelled before it started")
	ErrLimitExceeded            = errors.New("execution limit exceeded")
	ErrTransactionOpen          = errors.New("execution transaction is open")
	ErrNoOpenTransaction        = errors.New("execution has no open transaction")
	ErrCursorsUnsupported       = errors.New("execution cursors are not supported by this driver")
	ErrSchemaUnsupported        = errors.New("execution schema inspection is not supported by this driver")
	ErrRelationshipsUnsupported = errors.New("execution relationship inspection is not supported by this driver")
	ErrDefinitionUnsupported    = errors.New("execution definition inspection is not supported by this driver")
	ErrDDLRequiresApply         = errors.New("execution structured DDL must be applied through ApplyDDL")
	ErrInvalidTxMode            = errors.New("execution transaction mode must be auto or manual")
	// ErrManualCommitUnsupported means a manual agent session could not be verified on the target.
	ErrManualCommitUnsupported = errors.New("execution manual commit session is unsupported")
	ErrUnknownFolder           = errors.New("execution navigator folder is not defined for this node")
	ErrInvalidDDL              = errors.New("execution DDL request is invalid")
	ErrDDLUnsupported          = errors.New("execution DDL is not supported by this driver")
)
