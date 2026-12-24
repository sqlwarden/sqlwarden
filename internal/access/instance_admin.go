package access

// IsInstanceAdmin reports whether p is an account the authentication chain
// flagged as an instance administrator. A delegated credential never is one.
func IsInstanceAdmin(p Principal) bool {
	return p.Subject.Kind == SubjectAccount && p.Subject.ID != 0 && p.InstanceAdmin && !p.Credential.Kind.Delegated()
}

// RequireInstanceAdmin refuses every principal IsInstanceAdmin rejects with
// ErrForbidden. Instance administration is not org-scoped, so there is no
// resource to hide behind ErrNotFound.
func RequireInstanceAdmin(p Principal) error {
	if !IsInstanceAdmin(p) {
		return ErrForbidden
	}
	return nil
}
