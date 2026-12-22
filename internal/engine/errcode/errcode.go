// Package errcode defines the target-error code capability: extracting a
// short, data-free identifier (SQLSTATE, errno, result code) from an error a
// target database returned. Error messages from targets can embed row values
// or SQL fragments, so callers that must not log them log this code instead.
// An engine provides it by implementing Extractor.
package errcode

// Extractor reports the engine-specific error code carried anywhere in err's
// chain. The code never contains message text.
type Extractor interface {
	// ErrorCode returns false when err carries no code of this engine.
	ErrorCode(err error) (string, bool)
}
