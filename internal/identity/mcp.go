package identity

import (
	"context"
	"slices"
	"time"

	"github.com/sqlwarden/internal/access"
)

// VerifiedToken contains only verified, non-secret access token data. ID identifies
// the credential, not its grant. Operations limits permissions; nil adds no limit, empty permits none.
type VerifiedToken struct {
	AccountID  int64
	Kind       access.CredentialKind
	ID         string
	GrantID    string
	ClientID   string
	Resource   string
	ExpiresAt  time.Time
	Operations []string

	// Failed audience, binding and account checks must not count as use.
	recordUse func(context.Context)
}

// TokenVerifier verifies a personal access token or OAuth access token, never
// an ID token. Only an unrecognized header returns false with no error.
type TokenVerifier interface {
	// Verify rejects recognized invalid credentials without exposing the header.
	Verify(ctx context.Context, authorization string) (VerifiedToken, bool, error)
}

// GrantBinding identifies the account, resource and client a token must match.
type GrantBinding struct {
	AccountID          int64
	Resource, ClientID string
}

// GrantLookup resolves a verified grant ID without deciding permissions.
type GrantLookup interface {
	// LookupGrant returns false for an unknown grant.
	LookupGrant(ctx context.Context, id string) (GrantBinding, bool, error)
}

// MCPAuthentication binds a server-configured resource to its access token verifiers.
// Accounts, Grants, and Now must be non-nil when verifiers are configured.
type MCPAuthentication struct {
	Resource  string
	Accounts  SessionStore
	Grants    GrantLookup
	Now       func() time.Time
	Verifiers []TokenVerifier
}

// ForMCP keeps request policies and posture providers but excludes browser
// authenticators and instance administrator rights. No verifiers means no access.
func (c Chain) ForMCP(config MCPAuthentication) Chain {
	chain := Chain{Posture: c.Posture, Policies: c.Policies, mcp: true}
	for _, v := range config.Verifiers {
		chain.Authenticators = append(chain.Authenticators, mcpAuthenticator{config, v})
	}
	return chain
}

type mcpAuthenticator struct {
	config   MCPAuthentication
	verifier TokenVerifier
}

// Authenticate implements [Authenticator].
func (a mcpAuthenticator) Authenticate(ctx context.Context, p Presented) (Authenticated, bool, error) {
	if p.Authorization == "" {
		return Authenticated{}, false, nil
	}
	v, ok, err := a.verifier.Verify(ctx, p.Authorization)
	if err != nil || !ok {
		return Authenticated{}, ok, err
	}
	reject := func(reason string) error {
		return &CredentialError{Reason: reason, AccountID: v.AccountID, CredentialID: v.ID}
	}
	if v.AccountID <= 0 || v.ID == "" || v.GrantID == "" || v.Resource == "" || v.Resource != a.config.Resource ||
		!v.Kind.Delegated() ||
		(v.Kind == access.CredentialOAuthToken && v.ClientID == "") || !a.config.Now().Before(v.ExpiresAt) {
		return Authenticated{}, true, reject("token_invalid")
	}
	binding, found, err := a.config.Grants.LookupGrant(ctx, v.GrantID)
	if err != nil {
		return Authenticated{}, true, err
	}
	if !found || binding != (GrantBinding{AccountID: v.AccountID, Resource: v.Resource, ClientID: v.ClientID}) {
		return Authenticated{}, true, reject("token_invalid")
	}
	account, found, err := a.config.Accounts.GetAccount(ctx, v.AccountID)
	if err != nil {
		return Authenticated{}, true, err
	}
	if !found || account.ID != v.AccountID {
		return Authenticated{}, true, reject("account_not_found")
	}
	if !account.IsActive {
		return Authenticated{}, true, reject("account_inactive")
	}
	if v.recordUse != nil {
		v.recordUse(ctx)
	}
	return Authenticated{Account: account, Principal: access.Principal{
		Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: account.ID},
		Credential: access.CredentialInfo{
			Kind: v.Kind, ID: v.ID, GrantID: v.GrantID, Resource: v.Resource, ClientID: v.ClientID,
			ExpiresAt: v.ExpiresAt, Operations: slices.Clone(v.Operations),
		},
	}}, true, nil
}
