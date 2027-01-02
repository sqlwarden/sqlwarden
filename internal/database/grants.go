package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/sqlwarden/internal/access"
)

// MCPResource returns the instance's persistent personal access token audience,
// independent of the public URL and shared by all processes using this database.
func (db *DB) MCPResource(ctx context.Context) (string, error) {
	var id string
	if err := db.NewSelect().Table("instance_identity").Column("instance_id").Where("singleton = 1").Scan(ctx, &id); err != nil {
		return "", err
	}
	return "urn:sqlwarden:mcp:" + id, nil
}

// GetGrant implements [access.GrantStore].
func (db *DB) GetGrant(ctx context.Context, id string) (access.Grant, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	var grant access.Grant
	err := db.QueryRowContext(ctx, `
		SELECT g.id, g.account_id, g.org_id, g.resource, g.client_id, g.expires_at, g.revoked_at,
		       g.max_rows, g.max_bytes, g.max_duration_ns, g.created_at,
		       COALESCE(s.mcp_enabled, FALSE), COALESCE(s.mcp_read_only, FALSE),
		       COALESCE(s.mcp_native_execution, FALSE), COALESCE(s.mcp_max_lifetime_days, ?)
		FROM access_grants g LEFT JOIN organization_runtime_settings s ON s.org_id = g.org_id
		WHERE g.id = ?`, access.MaxGrantLifetimeDays, id).Scan(
		&grant.ID, &grant.AccountID, &grant.OrgID, &grant.Resource, &grant.ClientID,
		&grant.ExpiresAt, &grant.RevokedAt, &grant.MaxRows, &grant.MaxBytes, &grant.MaxDuration,
		&grant.CreatedAt, &grant.Policy.Enabled, &grant.Policy.ReadOnly, &grant.Policy.NativeExecution, &grant.Policy.MaxLifetimeDays)
	if errors.Is(err, sql.ErrNoRows) {
		return access.Grant{}, false, nil
	}
	if err != nil {
		return access.Grant{}, false, err
	}
	var selections []struct {
		Kind       string
		ResourceID int64
	}
	err = db.NewSelect().Table("grant_selections").Column("kind", "resource_id").
		Where("grant_id = ?", id).Order("resource_id").Scan(ctx, &selections)
	if err != nil {
		return access.Grant{}, false, err
	}
	for _, s := range selections {
		if s.Kind != "connection" {
			// An unsupported selection invalidates the whole grant, including known connections.
			grant.ConnectionIDs = nil
			return grant, true, nil
		}
		grant.ConnectionIDs = append(grant.ConnectionIDs, s.ResourceID)
	}
	err = db.NewSelect().Table("grant_permissions").Column("permission").
		Where("grant_id = ?", id).Order("permission").Scan(ctx, &grant.Operations)
	if err != nil {
		return access.Grant{}, false, err
	}
	return grant, true, nil
}

// PersonalAccessToken contains the non-secret fields needed for verification.
// Expiry, revocation and ownership come from the grant.
type PersonalAccessToken struct {
	ID, GrantID, Resource, ClientID string
	AccountID                       int64
	ExpiresAt                       time.Time
	RevokedAt, LastUsedAt           *time.Time
}

// PersonalAccessTokenByHash reads the token and its grant together. An unknown
// digest returns false without an error.
func (db *DB) PersonalAccessTokenByHash(ctx context.Context, hash string) (PersonalAccessToken, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	var t PersonalAccessToken
	// Keep even the digest out of Bun's opt-in query trace.
	err := db.DB.DB.QueryRowContext(ctx, `
		SELECT t.id, t.grant_id, t.last_used_at, g.account_id, g.resource, g.client_id, g.expires_at, g.revoked_at
		FROM personal_access_tokens t JOIN access_grants g ON g.id = t.grant_id
		WHERE t.token_hash = $1`, hash).Scan(
		&t.ID, &t.GrantID, &t.LastUsedAt, &t.AccountID, &t.Resource, &t.ClientID, &t.ExpiresAt, &t.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return PersonalAccessToken{}, false, nil
	}
	if err != nil {
		return PersonalAccessToken{}, false, err
	}
	return t, true, nil
}

// RecordTokenUse advances last use at most once per minute across processes.
// It returns whether this call wrote the timestamp.
func (db *DB) RecordTokenUse(ctx context.Context, id string, now time.Time) (bool, error) {
	return updatedOne(db.ExecContext(ctx, `
		UPDATE personal_access_tokens SET last_used_at = ?
		WHERE id = ? AND (last_used_at IS NULL OR last_used_at <= ?)`, now, id, now.Add(-time.Minute)))
}
