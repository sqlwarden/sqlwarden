package identity

import (
	"context"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/pagination"
)

// Store is the persistence port of the identity service.
type Store interface {
	// MCPResource returns the instance audience.
	MCPResource(context.Context) (string, error)
	// InsertPersonalAccessToken saves a token and its grant atomically under the account limit.
	InsertPersonalAccessToken(ctx context.Context, g access.Grant, id, label, hash, suffix string, now time.Time) error
	// OrganizationTokens returns the history of all owners in one organization.
	OrganizationTokens(ctx context.Context, orgID int64, now time.Time) ([]database.TokenHistory, error)
	// RevokeOrganizationToken marks a grant in orgID revoked and reports whether it changed.
	RevokeOrganizationToken(ctx context.Context, orgID int64, id string, now time.Time) (access.Grant, bool, error)
	// ListPersonalAccessTokens returns only the account's token history.
	ListPersonalAccessTokens(ctx context.Context, accountID int64, now time.Time) ([]database.TokenHistory, error)
	// RevokePersonalAccessToken marks an owned grant revoked and reports whether it changed.
	RevokePersonalAccessToken(ctx context.Context, accountID int64, id string, now time.Time) (access.Grant, bool, error)

	// HasAnyInstanceAdmin reports whether the instance is set up.
	HasAnyInstanceAdmin(ctx context.Context) (bool, error)
	// ListInstanceAdminsPage returns a page of instance administrators with their
	// accounts.
	ListInstanceAdminsPage(ctx context.Context, params database.ListInstanceAdminsParams) (pagination.Page[database.InstanceAdmin], error)
	// InsertInstanceAdmin makes the account an instance administrator.
	InsertInstanceAdmin(ctx context.Context, accountID int64) error
	// RemoveInstanceAdmin returns database.ErrLastInstanceAdmin instead of
	// removing the only remaining instance administrator, and reports whether a
	// row was removed.
	RemoveInstanceAdmin(ctx context.Context, accountID int64) (bool, error)

	// ListOrganizationsPage returns a page of all organizations.
	ListOrganizationsPage(ctx context.Context, params database.ListOrganizationsParams) (pagination.Page[database.OrganizationListItem], error)
	// GetOrgBySlug returns the organization, or false when it does not exist.
	GetOrgBySlug(ctx context.Context, slug string) (database.Organization, bool, error)
	// ListAccountsPage returns a page of all accounts.
	ListAccountsPage(ctx context.Context, params database.ListAccountsParams) (pagination.Page[database.Account], error)

	// GetAccount returns the account, or false when it does not exist.
	GetAccount(ctx context.Context, id int64) (database.Account, bool, error)
	// GetAccountByEmail compares emails without regard to case. It returns
	// false when none matches.
	GetAccountByEmail(ctx context.Context, email string) (database.Account, bool, error)
	// InsertAccount creates an active account. The password must already be
	// hashed; nil creates an account without a password.
	InsertAccount(ctx context.Context, email, name string, password *string) (database.Account, error)
	// UpdateAccountName renames the account and returns the updated row.
	UpdateAccountName(ctx context.Context, id int64, name string) (database.Account, error)
	// ChangeAccountPassword stores the hashed password and revokes the
	// account's other sign-in sessions in one transaction. The sign-in session
	// keepSessionID stays valid.
	ChangeAccountPassword(ctx context.Context, accountID int64, hashedPassword, keepSessionID, reason string) error
	// GetAccountOrgs returns every organization the account belongs to.
	GetAccountOrgs(ctx context.Context, accountID int64) ([]database.Organization, error)
	// ListAccountOrgsPage returns a page of the account's organizations with
	// its role in each.
	ListAccountOrgsPage(ctx context.Context, params database.ListAccountOrgsParams) (pagination.Page[database.AccountOrganizationListItem], error)

	// CreateAuthSessionWithRefreshToken creates a sign-in session and its first
	// refresh token in one transaction. Only the token's hash is stored.
	CreateAuthSessionWithRefreshToken(ctx context.Context, accountID int64, expiresAt time.Time, userAgent, ipAddress, tokenHash, family string, auth database.SessionAuth) (database.AuthSession, database.RefreshToken, error)
	// GetAuthSession returns the account's sign-in session, including a revoked or
	// expired one, or false when it does not exist.
	GetAuthSession(ctx context.Context, id string, accountID int64) (database.AuthSession, bool, error)
	// RevokeAuthSession revokes the sign-in session and its refresh tokens.
	// Revoking it again changes nothing.
	RevokeAuthSession(ctx context.Context, id string, revokedBy *int64, reason string) error
	// RevokeAuthSessionsForAccount revokes every active sign-in session and
	// refresh token of the account.
	RevokeAuthSessionsForAccount(ctx context.Context, accountID int64, revokedBy *int64, reason string) error
	// ListAuthSessionsPage returns a page of the account's sign-in sessions,
	// including revoked and expired ones.
	ListAuthSessionsPage(ctx context.Context, params database.ListAuthSessionsParams) (pagination.Page[database.AuthSession], error)

	// GetRefreshTokenByHash returns the token, including a revoked or expired
	// one, so that reuse can be detected.
	GetRefreshTokenByHash(ctx context.Context, hash string) (database.RefreshToken, bool, error)
	// RevokeRefreshToken revokes one token.
	RevokeRefreshToken(ctx context.Context, id string) error
	// RevokeFamilyTokens revokes every token rotated from the same original.
	RevokeFamilyTokens(ctx context.Context, family string) error
	// RotateRefreshToken revokes oldID and stores its successor in one
	// transaction.
	RotateRefreshToken(ctx context.Context, oldID string, accountID int64, authSessionID, tokenHash, family string, expiresAt time.Time, userAgent, ipAddress string) (database.RefreshToken, error)

	// IsOrgMember reports whether the account belongs to the organization.
	IsOrgMember(ctx context.Context, orgID, accountID int64) (bool, error)
	// EnsureOrgAccessSession creates the organization access session or records
	// its use. It does not renew or report a revoked or expired one.
	EnsureOrgAccessSession(ctx context.Context, authSessionID string, orgID, accountID int64, expiresAt time.Time) error
	// GetOrgAccessSession returns the organization access session the sign-in
	// session holds for the organization, including a revoked or expired one.
	GetOrgAccessSession(ctx context.Context, authSessionID string, orgID, accountID int64) (database.OrgAccessSession, bool, error)
	// ListOrgAccessSessionsPage returns a page of the member's organization access
	// sessions, including revoked and expired ones.
	ListOrgAccessSessionsPage(ctx context.Context, orgID, accountID int64, page, pageSize int) (pagination.Page[database.OrgAccessSession], error)
	// GetOrgAccessSessionByID returns the member's organization access session, or
	// false when it does not exist.
	GetOrgAccessSessionByID(ctx context.Context, id string, orgID, accountID int64) (database.OrgAccessSession, bool, error)
	// RevokeOrgAccessSession revokes one organization access session.
	// Revoking it again changes nothing.
	RevokeOrgAccessSession(ctx context.Context, id string, orgID int64, revokedBy *int64, reason string) error
}

// TokenPolicy supplies the access token lifetime in effect for new tokens.
type TokenPolicy interface {
	// AccessTokenTTL returns how long a token issued now stays valid.
	AccessTokenTTL(ctx context.Context) (time.Duration, error)
}
