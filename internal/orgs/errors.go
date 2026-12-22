package orgs

import (
	"errors"

	"github.com/sqlwarden/internal/access"
)

// Errors the service returns for callers to match with errors.Is.
var (
	ErrForbidden  = access.ErrForbidden
	ErrNotFound   = access.ErrNotFound
	ErrValidation = errors.New("orgs: validation failed")
	// ErrLastOwner reports that the change would leave the organization
	// without an owner.
	ErrLastOwner = errors.New("orgs: organization must keep an owner")
)

// ValidationError carries field-safe validation messages. Values supplied by
// callers are never copied into these messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return ErrValidation.Error() }
func (e *ValidationError) Unwrap() error { return ErrValidation }
