package catalog

import (
	"errors"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
)

// Errors the service returns for callers to match with errors.Is.
var (
	ErrForbidden      = access.ErrForbidden
	ErrNotFound       = access.ErrNotFound
	ErrValidation     = errors.New("catalog: validation failed")
	ErrActiveSessions = errors.New("catalog: connection has active sessions")
	// ErrConnectionChanged reports a connection update that was not applied
	// because the connection is no longer in the state the caller edited, or
	// because concurrent changes to it kept racing the update.
	ErrConnectionChanged = errors.New("catalog: connection changed concurrently")
	// ErrEnvironmentHasConnections refuses deleting an environment that still
	// holds connections.
	ErrEnvironmentHasConnections = database.ErrEnvironmentHasConnections
)

// Values of ErrReveal.Code. NotRevealable means that no stored value can be
// read back, Disabled that the reveal policy forbids it.
const (
	RevealCodeNotRevealable = "secret_not_revealable"
	RevealCodeDisabled      = "reveal_disabled"
)

// ErrReveal is a stable reveal denial that handlers can translate without
// inspecting provider or policy errors.
type ErrReveal struct {
	Code string
}

func (e *ErrReveal) Error() string { return e.Code }

// ValidationError carries field-safe validation messages. Values supplied by
// callers are never copied into these messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return ErrValidation.Error() }
func (e *ValidationError) Unwrap() error { return ErrValidation }

func validationError(field, message string) error {
	return &ValidationError{Fields: map[string]string{field: message}}
}
