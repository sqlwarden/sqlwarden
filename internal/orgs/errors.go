package orgs

import (
	"errors"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/rbac"
)

// Errors the service returns for callers to match with errors.Is.
var (
	ErrForbidden  = access.ErrForbidden
	ErrNotFound   = access.ErrNotFound
	ErrValidation = errors.New("orgs: validation failed")
	// ErrLastOwner reports that the change would leave the organization
	// without an owner.
	ErrLastOwner = errors.New("orgs: organization must keep an owner")
	// ErrPrivilegedPolicy reports a removal or role change that would take
	// owner-level permissions the caller does not hold from someone else.
	ErrPrivilegedPolicy = rbac.ErrPrivilegedPolicy
)

// ValidationError carries field-safe validation messages. Values supplied by
// callers are never copied into these messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return ErrValidation.Error() }
func (e *ValidationError) Unwrap() error { return ErrValidation }
