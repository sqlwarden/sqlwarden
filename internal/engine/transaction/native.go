package transaction

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
)

// ErrNativeStatement rejects input before any statement reaches the database.
var ErrNativeStatement = errors.New("native execution requires one parsed statement")

// ErrNativeOutcome marks a submitted statement whose outcome the driver could
// not confirm. Its connection must be discarded and never retried.
var ErrNativeOutcome = errors.New("native statement outcome unknown")

// NativeStatement opts a registered engine into one-shot execution on a private
// physical connection. SQLWarden does not manage transactions on that connection.
// Only this interface may use the connection between PinNative and Close.
type NativeStatement interface {
	// CheckNative validates the single-statement boundary without a connection.
	CheckNative(context.Context, string) error
	// PinNative reserves one physical connection. The driver's Close must
	// discard it without running SQL or handing it to another operation.
	PinNative(context.Context) error
	// ExecuteNative validates the boundary again and returns only after the
	// target reports a result or failure. It never retries or returns a cursor.
	ExecuteNative(context.Context, string, cursor.ScanOptions) (*result.ResultSet, error)
}

// NativeSession also opts a registered engine into reuse across native calls,
// including preserving the target's transaction state between statements.
type NativeSession interface {
	NativeStatement
	PersistentNative()
}

// NativeCapability returns the driver's native executor if it supports the requested lifetime.
func NativeCapability(d any, persistent bool) NativeStatement {
	if persistent {
		native, _ := d.(NativeSession)
		return native
	}
	native, _ := d.(NativeStatement)
	return native
}
