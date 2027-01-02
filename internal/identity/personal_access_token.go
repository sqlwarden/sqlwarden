package identity

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/token"
)

const (
	personalAccessTokenPrefix = "sqlw_pat_"
	personalAccessTokenBytes  = 24
)

// GeneratePersonalAccessToken returns an unregistered secret. It creates no
// grant or database entry and by itself gives no access.
func GeneratePersonalAccessToken() string {
	var secret [personalAccessTokenBytes]byte
	rand.Read(secret[:])
	body := hex.EncodeToString(secret[:])
	return personalAccessTokenPrefix + body + tokenChecksum(body)
}

// The checksum catches typos before a database lookup. It is not authentication.
func tokenChecksum(body string) string { return fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(body))) }

// PersonalAccessTokens reads fresh token and grant state for MCP authentication.
// DB and Now must be non-nil.
type PersonalAccessTokens struct {
	DB  *database.DB
	Now func() time.Time
}

// Verify implements [TokenVerifier].
func (s PersonalAccessTokens) Verify(ctx context.Context, authorization string) (VerifiedToken, bool, error) {
	scheme, raw, _ := strings.Cut(authorization, " ")
	raw = strings.TrimLeft(raw, " ")
	value, ok := strings.CutPrefix(raw, personalAccessTokenPrefix)
	if !strings.EqualFold(scheme, "Bearer") || !ok {
		return VerifiedToken{}, false, nil
	}
	invalid := &CredentialError{Reason: "token_invalid"}
	size := hex.EncodedLen(personalAccessTokenBytes)
	if len(value) != size+8 || tokenChecksum(value[:size]) != value[size:] {
		return VerifiedToken{}, true, invalid
	}
	if _, err := hex.DecodeString(value[:size]); err != nil {
		return VerifiedToken{}, true, invalid
	}
	// SHA-256 needs no password stretching for 192 uniformly random bits.
	stored, found, err := s.DB.PersonalAccessTokenByHash(ctx, token.Hash(raw))
	if err != nil {
		return VerifiedToken{}, true, err
	}
	now := s.Now()
	if !found || stored.ClientID != "" || stored.RevokedAt != nil || !now.Before(stored.ExpiresAt) {
		return VerifiedToken{}, true, invalid
	}
	v := VerifiedToken{
		Kind: access.CredentialAPIKey, ID: stored.ID, GrantID: stored.GrantID,
		AccountID: stored.AccountID, Resource: stored.Resource, ExpiresAt: stored.ExpiresAt,
	}
	if stored.LastUsedAt == nil || now.Sub(*stored.LastUsedAt) >= time.Minute {
		v.recordUse = func(ctx context.Context) {
			ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			_, _ = s.DB.RecordTokenUse(ctx, stored.ID, now)
		}
	}
	return v, true, nil
}

// LookupGrant implements [GrantLookup].
func (s PersonalAccessTokens) LookupGrant(ctx context.Context, id string) (GrantBinding, bool, error) {
	g, found, err := s.DB.GetGrant(ctx, id)
	if err != nil || !found {
		return GrantBinding{}, false, err
	}
	if g.RevokedAt != nil || !s.Now().Before(g.ExpiresAt) {
		return GrantBinding{}, false, nil
	}
	if reason := g.Policy.Refusal(g.CreatedAt, g.ExpiresAt); reason != "" {
		return GrantBinding{}, false, &CredentialError{Reason: reason, AccountID: g.AccountID}
	}
	return GrantBinding{AccountID: g.AccountID, Resource: g.Resource, ClientID: g.ClientID}, true, nil
}
