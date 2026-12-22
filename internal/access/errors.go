package access

import "errors"

// Errors that authorization and role management return. Transport code maps
// them to responses, so callers must keep them reachable for errors.Is.
var (
	ErrForbidden = errors.New("forbidden")
	ErrNotFound  = errors.New("not found")

	ErrBuiltinRole  = errors.New("builtin role")
	ErrRoleNotFound = errors.New("role not found")
	ErrRoleInUse    = errors.New("role has policy bindings")
	// ErrRoleChanged reports a role update whose expected permissions no
	// longer match the stored ones because a concurrent update committed.
	ErrRoleChanged            = errors.New("role changed concurrently")
	ErrUnknownPermission      = errors.New("unknown permission")
	ErrInvalidScopePermission = errors.New("permission is not valid for scope")
)

// RoleInUseError is the ErrRoleInUse that also reports how many bindings still
// use the role.
type RoleInUseError struct {
	BindingCount int
}

func (e RoleInUseError) Error() string {
	return ErrRoleInUse.Error()
}

func (e RoleInUseError) Unwrap() error {
	return ErrRoleInUse
}
