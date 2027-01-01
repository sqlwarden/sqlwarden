package transaction

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
)

// ErrNativeStatement rejects input before any statement reaches the database.
var ErrNativeStatement = errors.New("SQL does not meet the native execution requirements")

// ErrNativeOutcome marks a native request whose outcome the driver could not
// confirm. The connection must be discarded and the request must not be retried.
var ErrNativeOutcome = errors.New("native statement outcome unknown")

// ErrNativeTarget marks a confirmed statement or batch error. Its error text is safe to log.
var ErrNativeTarget = errors.New("native target reported an error")

// MaxStatementDiagnosticBytes is the maximum unencoded diagnostic size.
const MaxStatementDiagnosticBytes = 8 << 10

type nativeTargetError struct{ message string }

func (*nativeTargetError) Error() string { return ErrNativeTarget.Error() }

func (*nativeTargetError) Unwrap() error { return ErrNativeTarget }

// NativeTargetError records the target's primary message after the driver
// confirms statement failure. An empty or oversized message is not retained.
// Do not use it for setup, cleanup or an unconfirmed outcome.
func NativeTargetError(message string) error {
	if len(message) == 0 || len(message) > MaxStatementDiagnosticBytes {
		return ErrNativeTarget
	}
	return &nativeTargetError{message: message}
}

// NativeTargetDiagnostic extracts a confirmed message for the authorized response only.
func NativeTargetDiagnostic(err error) (string, bool) {
	var target *nativeTargetError
	if errors.As(err, &target) {
		return target.message, true
	}
	return "", false
}

// ErrNativeBatchBudget refuses submission when even an empty batch result cannot fit.
var ErrNativeBatchBudget = errors.New("native result budget is too small")

// Native pins a private connection without managing its transactions.
// Only a native executor may use the connection between PinNative and Close.
type Native interface {
	// CheckNative validates the engine's native SQL boundary without a connection.
	CheckNative(context.Context, string) error
	// PinNative reserves one physical connection. The driver's Close must
	// discard it without running SQL or handing it to another operation.
	PinNative(context.Context) error
}

// NativeStatement opts a registered engine into executing one native statement.
type NativeStatement interface {
	Native
	// ExecuteNative validates the single-statement boundary again. It returns
	// the result or an error, without retrying or returning a cursor.
	ExecuteNative(context.Context, string, cursor.ScanOptions) (*result.ResultSet, error)
}

// NativeBatch opts a registered engine into submitting one intact batch instead
// of enforcing a single-statement boundary.
type NativeBatch interface {
	Native
	// ExecuteNativeBatch validates the boundary again, submits once, and
	// returns ordered bounded output, including output before a later error.
	ExecuteNativeBatch(context.Context, string, cursor.ScanOptions) (*result.NativeBatch, error)
}

// NativeSession also opts a registered engine into reuse across native calls,
// preserving the target's transaction and session state between calls.
type NativeSession interface {
	Native
	// PersistentNative marks an executor that keeps the same target session across calls.
	PersistentNative()
}

// NativeSSH opts a registered native executor into using the session-owned SSH
// tunnel for the requested lifetime. PinNative must retain the tunnel's dialer
// and execution must unwind if the tunnel is closed underneath it.
type NativeSSH interface {
	Native
	// SupportsNativeSSH reports whether native execution can use a verified
	// SSH tunnel for the requested session lifetime.
	SupportsNativeSSH(persistent bool) bool
}

// NativeCapability returns the driver's native executor if it supports the requested lifetime.
func NativeCapability(d any, persistent bool) Native {
	if _, ok := d.(NativeSession); persistent && !ok {
		return nil
	}
	if batch, ok := d.(NativeBatch); ok {
		return batch
	}
	statement, _ := d.(NativeStatement)
	return statement
}
