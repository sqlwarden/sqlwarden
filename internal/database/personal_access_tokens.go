package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/uptrace/bun"
)

// ErrTokenLimit means the account already has 50 unexpired, unrevoked personal access tokens.
var ErrTokenLimit = errors.New("account has 50 active personal access tokens")

// InsertPersonalAccessToken saves the grant and token together or returns
// ErrTokenLimit without writing either when the account is at its limit.
func (db *DB) InsertPersonalAccessToken(ctx context.Context, g access.Grant, id, label, hash, suffix string, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	lock, err := db.writeLock()
	if err != nil {
		return err
	}
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lock.AccountTokens(ctx, tx, g.AccountID); err != nil {
			return err
		}
		n, err := tx.NewSelect().TableExpr("personal_access_tokens AS t").
			Join("JOIN access_grants AS g ON g.id = t.grant_id").
			Where("g.account_id = ? AND g.revoked_at IS NULL AND g.expires_at > ?", g.AccountID, now).
			Count(ctx)
		if err != nil {
			return err
		}
		if n >= 50 {
			return ErrTokenLimit
		}
		if err := insertTokenGrant(ctx, tx, g, now); err != nil {
			return err
		}
		// Keep the digest and label out of Bun's opt-in query trace.
		_, err = tx.Tx.ExecContext(ctx, `INSERT INTO personal_access_tokens (id, grant_id, label, token_hash, suffix, created_at)
 VALUES ($1,$2,$3,$4,$5,$6)`, id, g.ID, label, hash, suffix, now)
		return err
	})
}

func insertTokenGrant(ctx context.Context, tx bun.Tx, g access.Grant, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO access_grants (id, account_id, org_id, resource, created_at, expires_at)
 VALUES (?,?,?,?,?,?)`, g.ID, g.AccountID, g.OrgID, g.Resource, now, g.ExpiresAt)
	if err != nil {
		return err
	}
	for _, id := range g.ConnectionIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO grant_selections (grant_id, kind, resource_id)
 VALUES (?, 'connection', ?)`, g.ID, id); err != nil {
			return err
		}
	}
	for _, perm := range g.Operations {
		if _, err := tx.ExecContext(ctx, `INSERT INTO grant_permissions (grant_id,permission) VALUES (?, ?)`, g.ID, perm); err != nil {
			return err
		}
	}
	return nil
}

// TokenHistory contains only owner-visible details, including expired and revoked tokens.
type TokenHistory struct {
	ID, Label             string
	OrgID                 int64
	CreatedAt, ExpiresAt  time.Time
	LastUsedAt, RevokedAt *time.Time
	ConnectionIDs         []int64  `bun:"-"`
	Permissions           []string `bun:"-"`
	State                 string   `bun:"-"`
}

// ListPersonalAccessTokens returns the account's history, newest first, at now.
func (db *DB) ListPersonalAccessTokens(ctx context.Context, accountID int64, now time.Time) ([]TokenHistory, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	var rows []struct {
		TokenHistory
		GrantID string
	}
	err := db.NewSelect().TableExpr("personal_access_tokens AS t").
		Join("JOIN access_grants AS g ON g.id = t.grant_id").
		ColumnExpr("t.id, t.label, t.grant_id, t.created_at, t.last_used_at, g.org_id, g.expires_at, g.revoked_at").
		Where("g.account_id = ?", accountID).
		Order("t.created_at DESC", "t.id DESC").
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	items := make([]TokenHistory, len(rows))
	byGrant := make(map[string]*TokenHistory, len(rows))
	for i, r := range rows {
		item := r.TokenHistory
		switch {
		case item.RevokedAt != nil:
			item.State = "revoked"
		case !now.Before(item.ExpiresAt):
			item.State = "expired"
		default:
			item.State = "active"
		}
		items[i] = item
		byGrant[r.GrantID] = &items[i]
	}
	var selections []struct {
		GrantID    string
		ResourceID int64
	}
	err = db.NewSelect().TableExpr("grant_selections AS s").
		Join("JOIN access_grants AS g ON g.id = s.grant_id").
		ColumnExpr("s.grant_id, s.resource_id").
		Where("g.account_id = ? AND s.kind = 'connection'", accountID).
		Order("s.resource_id").
		Scan(ctx, &selections)
	if err != nil {
		return nil, err
	}
	for _, s := range selections {
		if item := byGrant[s.GrantID]; item != nil {
			item.ConnectionIDs = append(item.ConnectionIDs, s.ResourceID)
		}
	}
	var perms []struct{ GrantID, Permission string }
	err = db.NewSelect().TableExpr("grant_permissions AS p").
		Join("JOIN access_grants AS g ON g.id = p.grant_id").
		ColumnExpr("p.grant_id, p.permission").
		Where("g.account_id = ?", accountID).
		Order("p.permission").
		Scan(ctx, &perms)
	if err != nil {
		return nil, err
	}
	for _, p := range perms {
		if item := byGrant[p.GrantID]; item != nil {
			item.Permissions = append(item.Permissions, p.Permission)
		}
	}
	return items, nil
}

// RevokePersonalAccessToken returns the owned grant and whether this call revoked it.
// A missing token or a different owner returns access.ErrNotFound.
func (db *DB) RevokePersonalAccessToken(ctx context.Context, accountID int64, id string, now time.Time) (access.Grant, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	var g access.Grant
	err := db.QueryRowContext(ctx, `SELECT g.id, g.org_id
 FROM access_grants g
 JOIN personal_access_tokens t ON t.grant_id = g.id
 WHERE g.account_id = ? AND t.id = ?`, accountID, id).
		Scan(&g.ID, &g.OrgID)
	if errors.Is(err, sql.ErrNoRows) {
		return g, false, access.ErrNotFound
	}
	if err != nil {
		return g, false, err
	}
	changed, err := updatedOne(db.ExecContext(ctx, `UPDATE access_grants SET revoked_at = ?
 WHERE id = ? AND account_id = ? AND revoked_at IS NULL`, now, g.ID, accountID))
	return g, changed, err
}
