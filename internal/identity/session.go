package identity

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/platform/invalidate"
	"github.com/sqlwarden/internal/token"
)

// SessionStore loads accounts and sign-in sessions.
type SessionStore interface {
	// GetAccount returns the account, or false when it does not exist.
	GetAccount(ctx context.Context, id int64) (database.Account, bool, error)
	// GetAuthSession returns the account's sign-in session, or false when it does
	// not exist. Revoked and expired sessions are returned too.
	GetAuthSession(ctx context.Context, id string, accountID int64) (database.AuthSession, bool, error)
	// TouchAuthSession records that the sign-in session was used. Implementations
	// may skip frequent updates.
	TouchAuthSession(ctx context.Context, id string) error
}

// AuthStore is the metadata request authentication reads: sign-in sessions for
// the bearer token and the instance administrator flag for the principal.
type AuthStore interface {
	SessionStore
	InstanceAdminLookup
}

// Authentication builds the store-backed parts of a request authentication
// Chain: the bearer session authenticator and the instance administrator
// lookup. It lets a transport assemble the chain without holding the AuthStore.
type Authentication interface {
	InstanceAdminLookup
	// SessionAuthenticator returns an authenticator for bearer tokens signed
	// with secret. It checks the stored sign-in session while revocation reports
	// true.
	SessionAuthenticator(secret string, revocation RevocationSetting, now func() time.Time) Authenticator
}

// NewAuthentication returns the Authentication backed by store. With an
// invalidator, instance administrator lookups are cached for a short TTL and
// dropped on invalidate.TopicInstanceAdmin; with nil, every lookup reads the
// store.
func NewAuthentication(store AuthStore, inv invalidate.Invalidator) Authentication {
	var admins InstanceAdminLookup = store
	if inv != nil {
		admins = newCachedInstanceAdmins(store, inv, time.Now)
	}
	return authentication{store: store, admins: admins}
}

type authentication struct {
	store  AuthStore
	admins InstanceAdminLookup
}

// IsInstanceAdmin implements [InstanceAdminLookup].
func (a authentication) IsInstanceAdmin(ctx context.Context, accountID int64) (bool, error) {
	return a.admins.IsInstanceAdmin(ctx, accountID)
}

// SessionAuthenticator implements [Authentication].
func (a authentication) SessionAuthenticator(secret string, revocation RevocationSetting, now func() time.Time) Authenticator {
	return NewSessionAuthenticator(a.store, secret, revocation, now)
}

// RevocationSetting reports whether sign-in sessions are checked on each
// request.
type RevocationSetting func(ctx context.Context) bool

type sessionAuthenticator struct {
	store      SessionStore
	secret     string
	revocation RevocationSetting
	now        func() time.Time
}

// NewSessionAuthenticator creates an authenticator for the bearer access tokens
// of sign-in sessions.
func NewSessionAuthenticator(store SessionStore, secret string, revocation RevocationSetting, now func() time.Time) Authenticator {
	return sessionAuthenticator{store: store, secret: secret, revocation: revocation, now: now}
}

// Authenticate implements [Authenticator]. It leaves a request without a
// well-formed bearer header to the next authenticator.
func (a sessionAuthenticator) Authenticate(ctx context.Context, p Presented) (Authenticated, bool, error) {
	raw, ok := strings.CutPrefix(p.Authorization, "Bearer ")
	if !ok || raw == "" || strings.Contains(raw, " ") {
		return Authenticated{}, false, nil
	}
	claims, err := token.Verify(raw, a.secret)
	if err != nil {
		return Authenticated{}, true, &CredentialError{Reason: "token_invalid"}
	}
	reject := func(reason string, accountID int64) error {
		return &CredentialError{Reason: reason, AccountID: accountID, CredentialID: claims.AuthSessionID}
	}
	revocation := a.revocation(ctx)
	if revocation && claims.AuthSessionID == "" {
		return Authenticated{}, true, reject("session_binding_missing", 0)
	}
	accountID, err := strconv.ParseInt(claims.AccountID, 10, 64)
	if err != nil {
		return Authenticated{}, true, reject("token_invalid", 0)
	}
	account, found, err := a.store.GetAccount(ctx, accountID)
	if err != nil {
		return Authenticated{}, true, err
	}
	if !found {
		return Authenticated{}, true, reject("account_not_found", accountID)
	}
	if !account.IsActive {
		return Authenticated{}, true, reject("account_inactive", account.ID)
	}

	// Without revocation no sign-in session row is loaded, so the method and
	// assurance fall back to the password defaults.
	result := Authenticated{
		Account: account,
		Principal: access.Principal{
			Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: account.ID},
			Credential: access.CredentialInfo{
				Kind: access.CredentialSession, ID: claims.AuthSessionID,
				Method: MethodPassword, Assurance: access.AAL1,
			},
		},
	}
	if !revocation {
		return result, true, nil
	}
	session, found, err := a.store.GetAuthSession(ctx, claims.AuthSessionID, account.ID)
	if err != nil {
		return Authenticated{}, true, err
	}
	switch {
	case !found:
		return Authenticated{}, true, reject("auth_session_not_found", account.ID)
	case session.RevokedAt != nil:
		return Authenticated{}, true, reject("auth_session_revoked", account.ID)
	case a.now().After(session.ExpiresAt):
		return Authenticated{}, true, reject("auth_session_expired", account.ID)
	}
	if err := a.store.TouchAuthSession(ctx, session.ID); err != nil {
		return Authenticated{}, true, err
	}
	result.AuthSession = &session
	result.Principal.Credential.Method = session.AuthMethod
	result.Principal.Credential.Assurance = access.AAL(session.Assurance)
	result.Principal.Credential.AuthTime = session.CreatedAt
	return result, true, nil
}
