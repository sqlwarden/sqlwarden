package access

import (
	"context"
	"time"
)

// Reasons an organization access session is not honored. They double as
// denial reason codes.
const (
	OrgSessionNotFound = "org_access_session_not_found"
	OrgSessionRevoked  = "org_access_session_revoked"
	OrgSessionExpired  = "org_access_session_expired"
)

// OrgSession is the state of the organization access session bound to one
// sign-in session.
type OrgSession struct {
	RevokedAt *time.Time
	ExpiresAt time.Time
}

// OrgSessionRejection returns the reason a found organization access session
// must not be honored at now, or "" when it is usable.
func OrgSessionRejection(s OrgSession, now time.Time) string {
	switch {
	case s.RevokedAt != nil:
		return OrgSessionRevoked
	case now.After(s.ExpiresAt):
		return OrgSessionExpired
	}
	return ""
}

// OrgSessions looks up the organization access session that a sign-in session
// holds for an organization. Enforced reports whether session revocation is
// on; when it is off no organization access session is checked.
type OrgSessions interface {
	// OrgSession returns the organization access session that the given sign-in
	// session holds for the account. Found is false when there is none; s is
	// then the zero value.
	OrgSession(ctx context.Context, authSessionID string, orgID, accountID int64) (s OrgSession, found, enforced bool, err error)
}

// OrgSessionRejectedError is the ErrForbidden the Requirer returns when the
// principal's organization access session is revoked or expired. Reason is
// safe to log.
type OrgSessionRejectedError struct {
	Reason string
}

func (e *OrgSessionRejectedError) Error() string { return ErrForbidden.Error() }
func (e *OrgSessionRejectedError) Unwrap() error { return ErrForbidden }

// WithOrgSessions makes the Requirer refuse a session principal whose
// organization access session is revoked or expired. A session that does not
// exist yet is not refused here: entering the organization creates it.
func WithOrgSessions(s OrgSessions) RequirerOption {
	return func(r *Requirer) { r.sessions = s }
}

// orgSession returns the rejection reason for the principal's organization
// access session, or "" when it is usable or not applicable.
func (r *Requirer) orgSession(ctx context.Context, p Principal, orgID int64) (string, error) {
	if r.sessions == nil || p.Credential.Kind != CredentialSession || p.Credential.ID == "" {
		return "", nil
	}
	s, found, enforced, err := r.sessions.OrgSession(ctx, p.Credential.ID, orgID, p.Subject.ID)
	if err != nil || !enforced || !found {
		return "", err
	}
	return OrgSessionRejection(s, r.now()), nil
}
