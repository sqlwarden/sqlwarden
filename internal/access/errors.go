package access

import "errors"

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

type RoleInUseError struct {
	BindingCount int
}

func (e RoleInUseError) Error() string {
	return ErrRoleInUse.Error()
}

func (e RoleInUseError) Unwrap() error {
	return ErrRoleInUse
}
