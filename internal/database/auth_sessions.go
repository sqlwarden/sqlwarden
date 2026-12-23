package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/sqlwarden/internal/pagination"
	"github.com/uptrace/bun"
)

const sessionLastSeenUpdateInterval = 5 * time.Minute

// AuthSession is one sign-in of an account. It is usable while RevokedAt is nil
// and ExpiresAt is in the future.
type AuthSession struct {
	ID                 string     `bun:",pk"       json:"id"`
	AccountID          int64      `bun:",notnull"  json:"account_id"`
	UserAgent          string     `bun:",nullzero" json:"user_agent,omitempty"`
	IPAddress          string     `bun:",nullzero" json:"ip_address,omitempty"`
	CreatedAt          time.Time  `bun:",notnull"  json:"created_at"`
	LastSeenAt         time.Time  `bun:",notnull"  json:"last_seen_at"`
	ExpiresAt          time.Time  `bun:",notnull"  json:"expires_at"`
	RevokedAt          *time.Time `bun:",nullzero" json:"revoked_at,omitempty"`
	RevokedByAccountID *int64     `bun:",nullzero" json:"revoked_by_account_id,omitempty"`
	RevocationReason   string     `bun:",nullzero" json:"revocation_reason,omitempty"`
	AuthMethod         string     `bun:",notnull" json:"auth_method"`
	Assurance          string     `bun:",notnull"  json:"assurance"`
}

// SessionAuth records how the sign-in session's primary credential was
// established.
type SessionAuth struct {
	Method    string
	Assurance string
}

// OrgAccessSession records that a sign-in session entered an organization, so
// an organization can end a member's access without ending the sign-in.
type OrgAccessSession struct {
	ID                 string     `bun:",pk"       json:"id"`
	AuthSessionID      string     `bun:",notnull"  json:"auth_session_id"`
	OrgID              int64      `bun:",notnull"  json:"org_id"`
	AccountID          int64      `bun:",notnull"  json:"account_id"`
	CreatedAt          time.Time  `bun:",notnull"  json:"created_at"`
	LastSeenAt         time.Time  `bun:",notnull"  json:"last_seen_at"`
	ExpiresAt          time.Time  `bun:",notnull"  json:"expires_at"`
	RevokedAt          *time.Time `bun:",nullzero" json:"revoked_at,omitempty"`
	RevokedByAccountID *int64     `bun:",nullzero" json:"revoked_by_account_id,omitempty"`
	RevocationReason   string     `bun:",nullzero" json:"revocation_reason,omitempty"`
}

// ListAuthSessionsParams selects one page of an account's sign-in sessions.
type ListAuthSessionsParams struct {
	AccountID int64
	Page      int
	PageSize  int
}

// InsertAuthSession starts a sign-in session without a refresh token;
// CreateAuthSessionWithRefreshToken creates both atomically.
func (db *DB) InsertAuthSession(ctx context.Context, accountID int64, expiresAt time.Time, userAgent, ipAddress string, auth SessionAuth) (AuthSession, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.InsertAuthSessionWithExecutor(ctx, db.DB, accountID, expiresAt, userAgent, ipAddress, auth)
}

// InsertAuthSessionWithExecutor inserts a sign-in session using exec for transaction composition.
func (db *DB) InsertAuthSessionWithExecutor(ctx context.Context, exec bun.IDB, accountID int64, expiresAt time.Time, userAgent, ipAddress string, auth SessionAuth) (AuthSession, error) {
	if auth.Method == "" {
		return AuthSession{}, errors.New("database: auth session method is required")
	}
	now := time.Now()
	session := AuthSession{
		ID:         newID(),
		AccountID:  accountID,
		UserAgent:  userAgent,
		IPAddress:  ipAddress,
		CreatedAt:  now,
		LastSeenAt: now,
		ExpiresAt:  expiresAt,
		AuthMethod: auth.Method,
		Assurance:  auth.Assurance,
	}
	_, err := exec.NewInsert().Model(&session).Exec(ctx)
	if err != nil {
		return AuthSession{}, err
	}
	return session, nil
}

// GetAuthSession returns the sign-in session if it belongs to the account. It
// also returns revoked and expired sessions, so callers must check them.
func (db *DB) GetAuthSession(ctx context.Context, id string, accountID int64) (AuthSession, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var session AuthSession
	err := db.NewSelect().
		Model(&session).
		Where("id = ? AND account_id = ?", id, accountID).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return AuthSession{}, false, nil
	}
	if err != nil {
		return AuthSession{}, false, err
	}
	return session, true, nil
}

// TouchAuthSession records that the sign-in session was used. It writes at most
// once per update interval, so LastSeenAt is approximate.
func (db *DB) TouchAuthSession(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	_, err := db.NewUpdate().
		Model((*AuthSession)(nil)).
		Set("last_seen_at = ?", time.Now()).
		Where("id = ?", id).
		Where("last_seen_at < ?", time.Now().Add(-sessionLastSeenUpdateInterval)).
		Exec(ctx)
	return err
}

// RevokeAuthSession revokes the sign-in session and its refresh tokens in one
// transaction. A session that is already revoked keeps its original reason. A
// nil revokedBy means that no account requested it.
func (db *DB) RevokeAuthSession(ctx context.Context, id string, revokedBy *int64, reason string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		now := time.Now()
		_, err := tx.NewUpdate().
			Model((*AuthSession)(nil)).
			Set("revoked_at = ?", now).
			Set("revoked_by_account_id = ?", revokedBy).
			Set("revocation_reason = ?", reason).
			Where("id = ? AND revoked_at IS NULL", id).
			Exec(ctx)
		if err != nil {
			return err
		}

		_, err = tx.NewUpdate().
			Model((*RefreshToken)(nil)).
			Set("revoked_at = ?", now).
			Where("auth_session_id = ? AND revoked_at IS NULL", id).
			Exec(ctx)
		return err
	})
}

// RevokeAuthSessionsForAccount revokes every active sign-in session and refresh
// token of the account in one transaction.
func (db *DB) RevokeAuthSessionsForAccount(ctx context.Context, accountID int64, revokedBy *int64, reason string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		now := time.Now()
		_, err := tx.NewUpdate().
			Model((*AuthSession)(nil)).
			Set("revoked_at = ?", now).
			Set("revoked_by_account_id = ?", revokedBy).
			Set("revocation_reason = ?", reason).
			Where("account_id = ? AND revoked_at IS NULL", accountID).
			Exec(ctx)
		if err != nil {
			return err
		}

		_, err = tx.NewUpdate().
			Model((*RefreshToken)(nil)).
			Set("revoked_at = ?", now).
			Where("account_id = ? AND revoked_at IS NULL", accountID).
			Exec(ctx)
		return err
	})
}

// ChangeAccountPassword stores a new password hash and revokes every other
// sign-in session and refresh token of the account in the same transaction, so
// a stolen session cannot outlive the password it was opened with.
// keepSessionID may be empty to revoke all sessions.
func (db *DB) ChangeAccountPassword(ctx context.Context, accountID int64, hashedPassword, keepSessionID, reason string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		now := time.Now()
		_, err := tx.NewUpdate().
			Model((*Account)(nil)).
			Set("password = ?", hashedPassword).
			Set("updated_at = ?", now).
			Where("id = ?", accountID).
			Exec(ctx)
		if err != nil {
			return err
		}

		sessions := tx.NewUpdate().
			Model((*AuthSession)(nil)).
			Set("revoked_at = ?", now).
			Set("revoked_by_account_id = ?", accountID).
			Set("revocation_reason = ?", reason).
			Where("account_id = ? AND revoked_at IS NULL", accountID)
		tokens := tx.NewUpdate().
			Model((*RefreshToken)(nil)).
			Set("revoked_at = ?", now).
			Where("account_id = ? AND revoked_at IS NULL", accountID)
		if keepSessionID != "" {
			sessions = sessions.Where("id <> ?", keepSessionID)
			tokens = tokens.Where("(auth_session_id IS NULL OR auth_session_id <> ?)", keepSessionID)
		}
		if _, err := sessions.Exec(ctx); err != nil {
			return err
		}
		_, err = tokens.Exec(ctx)
		return err
	})
}

// ListAuthSessionsPage returns one page of the account's sign-in sessions,
// newest first, including revoked and expired ones.
func (db *DB) ListAuthSessionsPage(ctx context.Context, params ListAuthSessionsParams) (pagination.Page[AuthSession], error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize < 1 {
		params.PageSize = 25
	}

	var sessions []AuthSession
	err := db.NewSelect().
		Model(&sessions).
		Where("account_id = ?", params.AccountID).
		OrderExpr("created_at DESC, id DESC").
		Scan(ctx)
	if err != nil {
		return pagination.Page[AuthSession]{}, err
	}
	return pagination.PaginateItems(sessions, params.Page, params.PageSize), nil
}

// EnsureOrgAccessSession creates the organization access session of a sign-in
// session, or records its use. It never renews a revoked or expired one and
// reports no error for it, so callers must read the session to learn whether
// access is allowed.
func (db *DB) EnsureOrgAccessSession(ctx context.Context, authSessionID string, orgID, accountID int64, expiresAt time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	existing, found, err := db.getOrgAccessSessionWithExecutor(ctx, db.DB, authSessionID, orgID, accountID)
	if err != nil {
		return err
	}
	if found {
		if existing.RevokedAt != nil || time.Now().After(existing.ExpiresAt) || existing.LastSeenAt.After(time.Now().Add(-sessionLastSeenUpdateInterval)) {
			return nil
		}
		_, err = db.NewUpdate().
			Model((*OrgAccessSession)(nil)).
			Set("last_seen_at = ?", time.Now()).
			Where("id = ?", existing.ID).
			Where("last_seen_at < ?", time.Now().Add(-sessionLastSeenUpdateInterval)).
			Exec(ctx)
		return err
	}

	now := time.Now()
	session := OrgAccessSession{
		ID:            newID(),
		AuthSessionID: authSessionID,
		OrgID:         orgID,
		AccountID:     accountID,
		CreatedAt:     now,
		LastSeenAt:    now,
		ExpiresAt:     expiresAt,
	}
	_, err = db.NewInsert().
		Model(&session).
		On("CONFLICT (auth_session_id, org_id) DO NOTHING").
		Exec(ctx)
	return err
}

// GetOrgAccessSession returns the organization access session that a sign-in
// session holds for the organization, including a revoked or expired one.
func (db *DB) GetOrgAccessSession(ctx context.Context, authSessionID string, orgID, accountID int64) (OrgAccessSession, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.getOrgAccessSessionWithExecutor(ctx, db.DB, authSessionID, orgID, accountID)
}

func (db *DB) getOrgAccessSessionWithExecutor(ctx context.Context, executor bun.IDB, authSessionID string, orgID, accountID int64) (OrgAccessSession, bool, error) {
	var session OrgAccessSession
	err := executor.NewSelect().
		Model(&session).
		Where("auth_session_id = ? AND org_id = ? AND account_id = ?", authSessionID, orgID, accountID).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return OrgAccessSession{}, false, nil
	}
	if err != nil {
		return OrgAccessSession{}, false, err
	}
	return session, true, nil
}

// GetOrgAccessSessionByID returns the organization access session if it belongs
// to the account and organization, including a revoked or expired one.
func (db *DB) GetOrgAccessSessionByID(ctx context.Context, id string, orgID, accountID int64) (OrgAccessSession, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var session OrgAccessSession
	err := db.NewSelect().
		Model(&session).
		Where("id = ? AND org_id = ? AND account_id = ?", id, orgID, accountID).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return OrgAccessSession{}, false, nil
	}
	if err != nil {
		return OrgAccessSession{}, false, err
	}
	return session, true, nil
}

// RevokeOrgAccessSession revokes one organization access session. A
// missing or already revoked session is not an error.
func (db *DB) RevokeOrgAccessSession(ctx context.Context, id string, orgID int64, revokedBy *int64, reason string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	_, err := db.NewUpdate().
		Model((*OrgAccessSession)(nil)).
		Set("revoked_at = ?", time.Now()).
		Set("revoked_by_account_id = ?", revokedBy).
		Set("revocation_reason = ?", reason).
		Where("id = ? AND org_id = ? AND revoked_at IS NULL", id, orgID).
		Exec(ctx)
	return err
}

// RevokeOrgAccessSessionsForMember revokes every active organization access
// session the account holds for the organization.
func (db *DB) RevokeOrgAccessSessionsForMember(ctx context.Context, orgID, accountID int64, revokedBy *int64, reason string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	_, err := db.NewUpdate().
		Model((*OrgAccessSession)(nil)).
		Set("revoked_at = ?", time.Now()).
		Set("revoked_by_account_id = ?", revokedBy).
		Set("revocation_reason = ?", reason).
		Where("org_id = ? AND account_id = ? AND revoked_at IS NULL", orgID, accountID).
		Exec(ctx)
	return err
}

// ListOrgAccessSessionsPage returns one page of the member's organization
// access sessions, newest first, including revoked and expired ones.
func (db *DB) ListOrgAccessSessionsPage(ctx context.Context, orgID, accountID int64, page, pageSize int) (pagination.Page[OrgAccessSession], error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 25
	}

	var sessions []OrgAccessSession
	err := db.NewSelect().
		Model(&sessions).
		Where("org_id = ? AND account_id = ?", orgID, accountID).
		OrderExpr("created_at DESC, id DESC").
		Scan(ctx)
	if err != nil {
		return pagination.Page[OrgAccessSession]{}, err
	}
	return pagination.PaginateItems(sessions, page, pageSize), nil
}
