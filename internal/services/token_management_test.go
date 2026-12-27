package services

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/token"
)

func tokenService(t *testing.T, d Deps) *identity.Service {
	d, err := d.withDefaults()
	mustFor(t)(err)
	return newGraph(d).newIdentity()
}

func tokenOwner(id int64) access.Principal {
	p := accountPrincipal(id)
	p.Credential = access.CredentialInfo{Kind: access.CredentialSession, ID: "signed-in"}
	return p
}

func tokenInput(f *delegationFixture) identity.CreatePersonalAccessTokenInput {
	return identity.CreatePersonalAccessTokenInput{Label: "Nightly", OrgID: f.orgA, ConnectionIDs: []int64{f.refs["x"].ConnectionID}, Permissions: []string{access.PermConnDQL}}
}

func authenticateToken(ctx context.Context, d Deps, raw string) (access.Principal, error) {
	resource, err := d.DB.MCPResource(ctx)
	if err != nil {
		return access.Principal{}, err
	}
	store := identity.PersonalAccessTokens{DB: d.DB, Now: time.Now}
	chain := identity.Chain{}.ForMCP(identity.MCPAuthentication{Resource: resource, Accounts: d.DB, Grants: store, Now: store.Now, Verifiers: []identity.TokenVerifier{store}})
	got, err := chain.Authenticate(ctx, identity.Presented{Authorization: "Bearer " + raw})
	return got.Principal, err
}

func TestPersonalAccessTokenManagement(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			dsn := filepath.Join(t.TempDir(), "instance.db")
			if driver == "postgres" {
				dsn = delegationDSN(t)
			}
			var p access.Principal
			var issued identity.CreatedPersonalAccessToken
			t.Run("create", func(t *testing.T) {
				d := newTestDepsOver(t, driver, dsn)
				f := newDelegationFixture(t, d)
				s := tokenService(t, d)
				p = tokenOwner(f.alice)
				var err error
				issued, err = s.CreatePersonalAccessToken(t.Context(), p, tokenInput(f))
				mustFor(t)(err)
				testTokenAccessChanges(t, f, issued.Token)
			})
			for _, revoked := range []bool{false, true} {
				t.Run(map[bool]string{false: "use and revoke", true: "refused"}[revoked], func(t *testing.T) {
					d := newTestDepsOver(t, driver, dsn)
					s := tokenService(t, d)
					ctx := t.Context()
					principal, err := authenticateToken(ctx, d, issued.Token)
					if revoked {
						var ce *identity.CredentialError
						if !errors.As(err, &ce) || ce.Reason != "token_invalid" {
							t.Fatal("revoked token accepted")
						}
					} else if err != nil || principal.Credential.ID != issued.ID {
						t.Fatal("lost token", err)
					}
					list, err := s.ListPersonalAccessTokens(ctx, p)
					mustFor(t)(err)
					b, err := json.Marshal(list)
					mustFor(t)(err)
					if strings.Contains(string(b), issued.Token) || strings.Contains(string(b), token.Hash(issued.Token)) {
						t.Fatal("secret in history")
					}
					if len(list) != 1 {
						t.Fatal("wrong history size")
					}
					item := list[0]
					if item.Label != "Nightly" || item.LastUsedAt == nil || item.ExpiresAt.Sub(item.CreatedAt) != 30*24*time.Hour || item.State != map[bool]string{true: "revoked", false: "active"}[revoked] || len(item.ConnectionIDs) != 1 || len(item.Permissions) != 1 || item.Permissions[0] != access.PermConnDQL {
						t.Fatal("wrong history")
					}
					_, err = s.RevokePersonalAccessToken(ctx, p, issued.ID)
					mustFor(t)(err)
				})
			}
		})
	}
}

func testTokenAccessChanges(t *testing.T, f *delegationFixture, raw string) {
	ctx := t.Context()
	check := func(ok bool) {
		t.Helper()
		p, err := authenticateToken(ctx, f.deps, raw)
		if err != nil {
			t.Fatal(err)
		}
		names, err := f.list(t, p)
		if (err == nil && names == "Billing/Production/x") != ok || !ok && names != "" {
			t.Fatal("wrong current access", names, err)
		}
	}
	check(true)
	f.table.exec("UPDATE role_bindings SET expires_at=? WHERE resource_type='connection' AND resource_id=?", time.Now().Add(-time.Hour), f.refs["x"].ConnectionID)
	check(false)
	f.table.exec("UPDATE role_bindings SET expires_at=NULL WHERE resource_type='connection' AND resource_id=?", f.refs["x"].ConnectionID)
	check(true)
	mustFor(t)(f.deps.DB.RemoveOrgMember(ctx, f.orgA, f.alice))
	check(false)
	mustFor(t)(f.deps.DB.AddOrgMember(ctx, f.orgA, f.alice))
	f.bind(t, "x", access.PermConnDQL)
	check(true)
	f.table.exec("UPDATE accounts SET is_active=false WHERE id=?", f.alice)
	if _, err := authenticateToken(ctx, f.deps, raw); err == nil {
		t.Fatal("inactive account accepted")
	}
	f.table.exec("UPDATE accounts SET is_active=true WHERE id=?", f.alice)
	check(true)
}
