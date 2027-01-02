package identity

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
)

type fakeTokenVerifier struct {
	header string
	token  VerifiedToken
	err    error
	calls  int
}

func (v *fakeTokenVerifier) Verify(_ context.Context, header string) (VerifiedToken, bool, error) {
	v.calls++
	if header != v.header {
		return VerifiedToken{}, false, nil
	}
	return v.token, true, v.err
}

type fakeGrants map[string]GrantBinding

func (g fakeGrants) LookupGrant(_ context.Context, id string) (GrantBinding, bool, error) {
	b, ok := g[id]
	return b, ok, nil
}

func mcpFixture() (MCPAuthentication, *fakeTokenVerifier, *fakeTokenVerifier) {
	now := time.Unix(1700000000, 0)
	pat := &fakeTokenVerifier{header: "Bearer fake-pat", token: VerifiedToken{
		AccountID: 42, Kind: access.CredentialAPIKey, ID: "pat-1", GrantID: "g1",
		Resource: "reporting", ExpiresAt: now.Add(time.Hour),
	}}
	oauth := &fakeTokenVerifier{header: "Bearer fake-oauth", token: VerifiedToken{
		AccountID: 42, Kind: access.CredentialOAuthToken, ID: "access-1", GrantID: "g2",
		Resource: "reporting", ClientID: "client", ExpiresAt: now.Add(time.Hour), Operations: []string{access.PermConnDQL}}}
	return MCPAuthentication{
		Resource: "reporting", Accounts: newFakeSessionStore(now), Now: func() time.Time { return now },
		Verifiers: []TokenVerifier{pat, oauth},
		Grants: fakeGrants{
			"g1": {AccountID: 42, Resource: "reporting"},
			"g2": {AccountID: 42, Resource: "reporting", ClientID: "client"},
		}}, pat, oauth
}

func TestMCPPrincipals(t *testing.T) {
	config, pat, oauth := mcpFixture()
	admins := &adminLookup{admins: map[int64]bool{42: true}}
	browser := Chain{
		InstanceAdmins: admins,
		Posture:        []PostureProvider{postureFunc(func(s *access.Signals) { s.DeviceID = &access.Signal[string]{Value: "device"} })},
	}
	rotated := *oauth
	rotated.header = "Bearer rotated"
	rotated.token.ID = "access-2"
	rotated.token.Operations = []string{}
	config.Verifiers = append(config.Verifiers, &rotated)
	chain := browser.ForMCP(config)
	for _, v := range []*fakeTokenVerifier{pat, oauth, &rotated} {
		got, err := chain.Authenticate(t.Context(), Presented{Authorization: v.header, Request: access.RequestAttributes{UserAgent: "test"}})
		if err != nil {
			t.Fatal(err)
		}
		p := got.Principal
		if got.Account.ID != 42 || got.AuthSession != nil || p.Subject != (access.SubjectRef{Kind: access.SubjectAccount, ID: 42}) ||
			p.InstanceAdmin || admins.calls != 0 || access.RequireInstanceAdmin(p) == nil {
			t.Fatalf("actor: %+v", p)
		}
		c, want := p.Credential, v.token
		if c.Kind != want.Kind || c.ID != want.ID || c.ClientID != want.ClientID || c.GrantID != want.GrantID ||
			c.Resource != "reporting" || !c.ExpiresAt.Equal(want.ExpiresAt) ||
			!slices.Equal(c.Operations, want.Operations) || (c.Operations == nil) != (want.Operations == nil) {
			t.Fatalf("credential: %+v", c)
		}
		if p.Request.UserAgent != "test" || p.Request.Signals.DeviceID == nil || p.Request.Signals.DeviceID.Value != "device" {
			t.Fatalf("request: %+v", p.Request)
		}
	}
}

func TestBrowserRejectsVerifiedDelegatedCredentials(t *testing.T) {
	config, pat, oauth := mcpFixture()
	browser := Chain{Authenticators: Chain{}.ForMCP(config).Authenticators}
	for _, v := range []*fakeTokenVerifier{pat, oauth} {
		_, err := browser.Authenticate(t.Context(), Presented{Authorization: v.header})
		requireCredentialReason(t, err, "token_invalid")
	}
}

func TestMCPRecognition(t *testing.T) {
	for _, tc := range []struct {
		name, header string
		reject       bool
		secondCalls  int
		reason       string
	}{
		{"decline", "Bearer fake-oauth", false, 1, ""},
		{"stop", "Bearer fake-pat", true, 0, "token_invalid"},
		{"absent", "", false, 0, "credential_unrecognized"},
		{"malformed", "Bearer two words", false, 1, "credential_unrecognized"},
		{"ID token", "Bearer id-token", false, 1, "credential_unrecognized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, pat, oauth := mcpFixture()
			if tc.reject {
				pat.err = &CredentialError{Reason: "token_invalid"}
				oauth.header = pat.header
			}
			chain := Chain{Authenticators: []Authenticator{fakeAuthenticator{claim: true, id: 7}}}.ForMCP(config)
			got, err := chain.Authenticate(t.Context(), Presented{Authorization: tc.header})
			if tc.reason != "" {
				requireCredentialReason(t, err, tc.reason)
			} else if err != nil || got.Principal.Credential.Kind != access.CredentialOAuthToken {
				t.Fatalf("got %+v, %v", got, err)
			}
			if (tc.header != "" && pat.calls != 1) || oauth.calls != tc.secondCalls {
				t.Fatalf("calls %d, %d", pat.calls, oauth.calls)
			}
		})
	}
}

func TestMCPPolicyAndStore(t *testing.T) {
	config, pat, _ := mcpFixture()
	p := Presented{Authorization: pat.header}
	chain := Chain{Policies: []RequestPolicy{denyPolicy{}}}.ForMCP(config)
	_, err := chain.Authenticate(t.Context(), p)
	requireCredentialReason(t, err, "blocked_by_test")
	var ce *CredentialError
	if !errors.As(err, &ce) || ce.AccountID != 42 || ce.CredentialID != "pat-1" {
		t.Fatalf("denial: %#v", err)
	}
	store := newFakeSessionStore(config.Now())
	config.Accounts = store
	store.account.IsActive = false
	_, err = Chain{}.ForMCP(config).Authenticate(t.Context(), p)
	requireCredentialReason(t, err, "account_inactive")
	store.account.IsActive = true
	config.Grants = fakeGrants{"g1": {AccountID: 42, Resource: "elsewhere"}}
	_, err = Chain{}.ForMCP(config).Authenticate(t.Context(), p)
	requireCredentialReason(t, err, "token_invalid")
	config, _, _ = mcpFixture()
	config.Verifiers = nil
	_, err = Chain{}.ForMCP(config).Authenticate(t.Context(), p)
	requireCredentialReason(t, err, "credential_unrecognized")
}

func TestMCPBinding(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*VerifiedToken)
	}{
		{"wrong audience", func(v *VerifiedToken) { v.Resource = "browser" }},
		{"wrong account", func(v *VerifiedToken) { v.AccountID = 7 }},
		{"wrong client", func(v *VerifiedToken) { v.ClientID = "other" }},
		{"missing client", func(v *VerifiedToken) { v.ClientID = "" }},
		{"missing grant", func(v *VerifiedToken) { v.GrantID = "missing" }},
		{"empty grant", func(v *VerifiedToken) { v.GrantID = "" }},
		{"missing reference", func(v *VerifiedToken) { v.ID = "" }},
		{"wrong kind", func(v *VerifiedToken) { v.Kind = access.CredentialSession }},
		{"expired", func(v *VerifiedToken) { v.ExpiresAt = v.ExpiresAt.Add(-time.Hour) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, pat, oauth := mcpFixture()
			tc.change(&oauth.token)
			pat.header = oauth.header
			config.Verifiers = []TokenVerifier{oauth, pat}
			_, err := Chain{}.ForMCP(config).Authenticate(t.Context(), Presented{Authorization: oauth.header})
			var ce *CredentialError
			if !errors.As(err, &ce) || ce.AccountID != oauth.token.AccountID || ce.CredentialID != oauth.token.ID || pat.calls != 0 {
				t.Fatalf("error %#v, fallback calls %d", err, pat.calls)
			}
		})
	}
}
