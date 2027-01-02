package identity

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/revocation"
	"github.com/sqlwarden/internal/token"
)

// CreatePersonalAccessTokenInput selects one organization's connections and
// the permissions on each. A nil LifetimeDays means 30 days.
type CreatePersonalAccessTokenInput struct {
	Label         string
	OrgID         int64
	ConnectionIDs []int64
	Permissions   []string
	LifetimeDays  *int
}

// CreatedPersonalAccessToken is the only result that carries the secret.
type CreatedPersonalAccessToken struct{ ID, Token string }

// ErrTokenLimit means the account has 50 active personal access tokens.
var ErrTokenLimit = database.ErrTokenLimit

func (s *Service) tokenOwner(ctx context.Context, p access.Principal) error {
	if p.Credential.Kind != access.CredentialSession {
		return ErrForbidden
	}
	a, err := s.GetAccount(ctx, p)
	if err != nil {
		return err
	}
	if !a.IsActive {
		return ErrForbidden
	}
	return nil
}

func (in CreatePersonalAccessTokenInput) lifetime() (time.Duration, error) {
	days := 30
	if in.LifetimeDays != nil {
		days = *in.LifetimeDays
	}
	fields := map[string]string{}
	if strings.TrimSpace(in.Label) == "" || utf8.RuneCountInString(in.Label) > 40 {
		fields["label"] = "Enter a label of 1 to 40 characters."
	}
	if days < 1 || days > access.MaxGrantLifetimeDays {
		fields["lifetime_days"] = "Choose 1 to 366 days."
	}
	if in.OrgID <= 0 {
		fields["org_id"] = "Choose an organization."
	}
	if len(in.ConnectionIDs) == 0 {
		fields["connection_ids"] = "Choose at least one connection."
	}
	if len(in.Permissions) == 0 {
		fields["permissions"] = "Choose at least one permission."
	}
	seen := make(map[int64]bool, len(in.ConnectionIDs))
	for i, id := range in.ConnectionIDs {
		if id <= 0 || seen[id] {
			fields["connection_ids"] = fmt.Sprintf("Connection %d is invalid or selected twice.", i+1)
			break
		}
		seen[id] = true
	}
	for i, perm := range in.Permissions {
		if !slices.Contains(access.ListableConnectionPermissions, perm) || slices.Contains(in.Permissions[:i], perm) {
			fields["permissions"] = fmt.Sprintf("Permission %d is unknown or selected twice.", i+1)
			break
		}
	}
	if len(fields) > 0 {
		return 0, &ValidationError{Fields: fields}
	}
	return time.Duration(days) * 24 * time.Hour, nil
}

// CreatePersonalAccessToken returns a secret only after the signed-in account's
// entire selection has been authorized and stored with its grant.
func (s *Service) CreatePersonalAccessToken(ctx context.Context, p access.Principal, in CreatePersonalAccessTokenInput) (CreatedPersonalAccessToken, error) {
	if err := s.tokenOwner(ctx, p); err != nil {
		return CreatedPersonalAccessToken{}, err
	}
	lifetime, err := in.lifetime()
	if err != nil {
		return CreatedPersonalAccessToken{}, err
	}
	if err := s.requirer.AuthorizeGrant(ctx, p, in.OrgID, in.ConnectionIDs, in.Permissions); err != nil {
		return CreatedPersonalAccessToken{}, err
	}
	resource, err := s.store.MCPResource(ctx)
	if err != nil {
		return CreatedPersonalAccessToken{}, err
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	g := access.Grant{
		ID: ulid.Make().String(), AccountID: p.Subject.ID, OrgID: in.OrgID,
		ConnectionIDs: in.ConnectionIDs, Operations: in.Permissions,
		Resource: resource, ExpiresAt: now.Add(lifetime),
	}
	id, raw := ulid.Make().String(), GeneratePersonalAccessToken()
	if err := s.store.InsertPersonalAccessToken(ctx, g, id, in.Label, token.Hash(raw), raw[len(raw)-4:], now); err != nil {
		return CreatedPersonalAccessToken{}, err
	}
	s.emitTokenCreated(ctx, p, g, id, now)
	return CreatedPersonalAccessToken{ID: id, Token: raw}, nil
}

// TokenHistory exposes token metadata without the secret, digest or suffix.
type TokenHistory = database.TokenHistory

// ListPersonalAccessTokens returns the signed-in account's history without secrets or digests.
func (s *Service) ListPersonalAccessTokens(ctx context.Context, p access.Principal) ([]TokenHistory, error) {
	if err := s.tokenOwner(ctx, p); err != nil {
		return nil, err
	}
	return s.store.ListPersonalAccessTokens(ctx, p.Subject.ID, s.now().UTC())
}

// OrganizationTokens returns all owners' token history to a holder of org:write.
func (s *Service) OrganizationTokens(ctx context.Context, p access.Principal, orgID int64) ([]TokenHistory, error) {
	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return nil, err
	}
	return s.store.OrganizationTokens(ctx, orgID, s.now().UTC())
}

// RevokeOrganizationToken requires org:write. It saves revocation before stopping
// the grant's sessions and retries cleanup without duplicating the event.
func (s *Service) RevokeOrganizationToken(ctx context.Context, p access.Principal, orgID int64, id string) (revocation.Status, error) {
	if _, err := s.requirer.OrgPermission(ctx, p, orgID, access.PermOrgWrite); err != nil {
		return revocation.Status{}, err
	}
	now := s.now().UTC()
	g, changed, err := s.store.RevokeOrganizationToken(ctx, orgID, id, now)
	if err != nil {
		return revocation.Status{}, err
	}
	status := revocation.Revoke(ctx, s.revoker, s.logger, revocation.Grant(g.ID))
	if changed {
		s.emitAdminRevoked(ctx, p, g, id, now)
	}
	return status, nil
}

func (s *Service) emitAdminRevoked(ctx context.Context, p access.Principal, g access.Grant, id string, now time.Time) {
	s.emitTokenEvent(ctx, p, g, id, now, "personal_access_token.admin_revoked", map[string]string{"owner_id": strconv.FormatInt(g.AccountID, 10)})
}

// RevokePersonalAccessToken durably revokes an owned grant before stopping its
// database sessions. Repeated calls retry cleanup without repeating the event.
func (s *Service) RevokePersonalAccessToken(ctx context.Context, p access.Principal, id string) (revocation.Status, error) {
	if err := s.tokenOwner(ctx, p); err != nil {
		return revocation.Status{}, err
	}
	now := s.now().UTC()
	g, changed, err := s.store.RevokePersonalAccessToken(ctx, p.Subject.ID, id, now)
	if err != nil {
		return revocation.Status{}, err
	}
	status := revocation.Revoke(ctx, s.revoker, s.logger, revocation.Grant(g.ID))
	if changed {
		s.emitTokenRevoked(ctx, p, g, id, now)
	}
	return status, nil
}

func (s *Service) emitTokenCreated(ctx context.Context, p access.Principal, g access.Grant, id string, now time.Time) {
	s.emitTokenEvent(ctx, p, g, id, now, "personal_access_token.created", map[string]string{"connection_count": strconv.Itoa(len(g.ConnectionIDs)), "permission_count": strconv.Itoa(len(g.Operations))})
}

func (s *Service) emitTokenRevoked(ctx context.Context, p access.Principal, g access.Grant, id string, now time.Time) {
	s.emitTokenEvent(ctx, p, g, id, now, "personal_access_token.revoked", map[string]string{})
}

func (s *Service) emitTokenEvent(ctx context.Context, p access.Principal, g access.Grant, id string, now time.Time, action string, metadata map[string]string) {
	metadata["grant_id"] = g.ID
	event := audit.Event{
		Action: action, OccurredAt: now, Actor: audit.ActorFromPrincipal(p), OrgID: &g.OrgID,
		Resource: "personal_access_token", ResourceID: id, Outcome: audit.OutcomeSuccess, Metadata: metadata,
	}
	if err := audit.Emit(context.WithoutCancel(ctx), s.audit, event); err != nil {
		s.logger.WarnContext(ctx, "audit write failed", "action", action)
	}
}
