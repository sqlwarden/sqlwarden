package services

import (
	"bytes"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/token"
)

func seedPersonalAccessToken(t *testing.T, f *delegationFixture, now time.Time) (string, access.Grant) {
	resource, err := f.deps.DB.MCPResource(t.Context())
	mustFor(t)(err)
	g := f.grant(access.CredentialAPIKey)
	g.Resource, g.ExpiresAt = resource, now.Add(time.Hour)
	f.table.put(g)
	raw := identity.GeneratePersonalAccessToken()
	f.table.exec(`INSERT INTO personal_access_tokens (id, grant_id, label, token_hash, suffix, created_at)
		VALUES ('script', ?, 'nightly', ?, ?, ?)`, g.ID, token.Hash(raw), raw[len(raw)-4:], now)
	return raw, g
}

func testPersonalAccessToken(t *testing.T, f *delegationFixture) {
	ctx, db := t.Context(), f.deps.DB
	now := time.Now().UTC().Truncate(time.Second)
	raw, g := seedPersonalAccessToken(t, f, now)
	resource := g.Resource
	store := identity.PersonalAccessTokens{DB: db, Now: func() time.Time { return now }}
	fallback := fixedVerifier{identity.VerifiedToken{ID: "fallback", Kind: access.CredentialAPIKey, GrantID: g.ID, AccountID: g.AccountID, Resource: resource, ExpiresAt: now.Add(2 * time.Hour)}}
	config := identity.MCPAuthentication{Resource: resource, Accounts: db, Grants: store, Now: store.Now, Verifiers: []identity.TokenVerifier{store, fallback}}
	auth := func(value string) (access.Principal, error) {
		result, err := identity.Chain{}.ForMCP(config).Authenticate(ctx, identity.Presented{Authorization: "Bearer " + value})
		return result.Principal, err
	}
	p, err := auth("other")
	if err != nil || p.Credential.ID != "fallback" {
		t.Fatal("other credential not declined")
	}
	reject := func(value, reason string) {
		t.Helper()
		_, err := auth(value)
		var ce *identity.CredentialError
		if !errors.As(err, &ce) || ce.Reason != reason || strings.Contains(err.Error(), value) {
			t.Fatal("expected safe rejection:", reason)
		}
	}
	reject("sqlw_pat_", "token_invalid")
	typo := []byte(raw)
	typo[len(typo)-1] ^= 1
	reject(string(typo), "token_invalid")
	reject(identity.GeneratePersonalAccessToken(), "token_invalid")
	config.Resource = "other"
	reject(raw, "token_invalid")
	stored, found, err := db.PersonalAccessTokenByHash(ctx, token.Hash(raw))
	if err != nil || !found || stored.LastUsedAt != nil {
		t.Fatal("rejected token must remain unused")
	}
	config.Resource = resource
	p, err = auth(raw)
	if err != nil || p.Subject.ID != f.alice || p.Credential.ID != "script" || p.Credential.GrantID != g.ID || p.Credential.Operations != nil || !p.Credential.ExpiresAt.Equal(g.ExpiresAt) {
		t.Fatal("wrong token identity or scope")
	}
	_, err = f.list(t, p)
	mustFor(t)(err)
	testTokenUse(t, f, &now, auth, raw)
	now = g.ExpiresAt
	reject(raw, "token_invalid")
	now = now.Add(-time.Minute)
	f.table.exec("UPDATE access_grants SET client_id='client' WHERE id=?", g.ID)
	reject(raw, "token_invalid")
	f.table.exec("UPDATE access_grants SET client_id='',revoked_at=? WHERE id=?", now, g.ID)
	reject(raw, "token_invalid")
	f.table.exec("UPDATE access_grants SET revoked_at=NULL WHERE id=?", g.ID)
	mustFor(t)(db.DeactivateAccount(ctx, f.alice))
	reject(raw, "account_inactive")
}

func testTokenUse(t *testing.T, f *delegationFixture, now *time.Time, auth func(string) (access.Principal, error), raw string) {
	initial := *now
	check := func(want time.Time) {
		t.Helper()
		_, err := auth(raw)
		mustFor(t)(err)
		var used time.Time
		mustFor(t)(f.deps.DB.NewSelect().Table("personal_access_tokens").Column("last_used_at").Scan(t.Context(), &used))
		if !used.Equal(want) {
			t.Fatal("unexpected last use")
		}
	}
	*now = initial.Add(59 * time.Second)
	check(initial)
	*now = initial.Add(time.Minute)
	check(*now)
	attempts := make(chan bool, 8)
	for range cap(attempts) {
		go func() {
			updated, err := f.deps.DB.RecordTokenUse(t.Context(), "script", initial.Add(2*time.Minute))
			if err != nil {
				t.Error("last use failed")
			}
			attempts <- updated
		}()
	}
	writes := 0
	for range cap(attempts) {
		if <-attempts {
			writes++
		}
	}
	if writes != 1 {
		t.Fatalf("concurrent updates = %d", writes)
	}
	f.table.exec("ALTER TABLE personal_access_tokens ADD COLUMN guard INTEGER CHECK (last_used_at <= ?)", initial.Add(2*time.Minute))
	*now = initial.Add(3 * time.Minute)
	check(initial.Add(2 * time.Minute))
}

func TestPersonalAccessTokenRestart(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			dsn := filepath.Join(t.TempDir(), "instance.db")
			if driver == "postgres" {
				dsn = delegationDSN(t)
			}
			now := time.Now().UTC().Truncate(time.Second)
			var raw string
			var grant access.Grant
			t.Run("create", func(t *testing.T) {
				f := newDelegationFixture(t, newTestDepsOver(t, driver, dsn))
				raw, grant = seedPersonalAccessToken(t, f, now)
				f.table.exec("UPDATE instance_settings SET base_url = 'https://moved.example.org/prefix'")
			})
			for _, state := range []string{"after URL change", "after revocation"} {
				t.Run(state, func(t *testing.T) {
					var trace bytes.Buffer
					logger := slog.New(slog.NewTextHandler(&trace, &slog.HandlerOptions{Level: slog.LevelDebug}))
					db, err := database.New(driver, dsn, logger)
					mustFor(t)(err)
					defer assert.Close(t, db)
					db.SetQueryTracing(true)
					resource, err := db.MCPResource(t.Context())
					if err != nil || resource != grant.Resource {
						t.Fatal("changed audience", err)
					}
					store := identity.PersonalAccessTokens{DB: db, Now: func() time.Time { return now }}
					chain := identity.Chain{}.ForMCP(identity.MCPAuthentication{Resource: resource, Accounts: db, Grants: store, Now: store.Now, Verifiers: []identity.TokenVerifier{store}})
					got, err := chain.Authenticate(t.Context(), identity.Presented{Authorization: "Bearer " + raw})
					if strings.Contains(trace.String(), raw) || strings.Contains(trace.String(), token.Hash(raw)) {
						t.Fatal("credential leaked into query trace")
					}
					if state == "after revocation" {
						var ce *identity.CredentialError
						if !errors.As(err, &ce) || ce.Reason != "token_invalid" {
							t.Fatal("revocation lost after restart")
						}
						return
					}
					if err != nil || got.Principal.Credential.GrantID != grant.ID {
						t.Fatal("token lost after restart")
					}
					_, err = db.ExecContext(t.Context(), "UPDATE access_grants SET revoked_at=? WHERE id=?", now, grant.ID)
					mustFor(t)(err)
				})
			}
		})
	}
}

func testGrantCleanup(t *testing.T, f *delegationFixture) {
	ctx, db := t.Context(), f.deps.DB
	p := f.delegate(t, access.CredentialAPIKey)
	id := p.Credential.GrantID
	invalid := func() {
		t.Helper()
		f.refused(t, "invalid grant", access.ErrForbidden, access.DenyReasonGrantInvalid, func() error { _, err := f.list(t, p); return err })
	}
	f.table.exec("INSERT INTO grant_permissions VALUES (?, 'unknown')", id)
	invalid()
	f.table.exec("DELETE FROM grant_permissions WHERE permission='unknown'")
	f.table.exec("UPDATE grant_selections SET kind='unknown' WHERE resource_id=?", f.refs["x"].ConnectionID)
	invalid()
	mustFor(t)(db.DeleteConnection(ctx, f.refs["x"].ConnectionID))
	if ids := f.table.get(id).ConnectionIDs; len(ids) != 1 || ids[0] != f.refs["v"].ConnectionID {
		t.Fatal("wrong remaining connection")
	}
	mustFor(t)(db.DeleteConnection(ctx, f.refs["v"].ConnectionID))
	invalid()
	f.table.exec("UPDATE access_grants SET org_id=? WHERE id=?", f.orgB, id)
	mustFor(t)(db.DeleteOrg(ctx, f.orgB))
	if _, ok, err := db.GetGrant(ctx, id); ok || err != nil {
		t.Fatal("grant survived organization deletion", err)
	}
	f.table.exec("DELETE FROM accounts WHERE id=?", f.alice)
	if _, ok, err := db.GetGrant(ctx, string(access.CredentialOAuthToken)); ok || err != nil {
		t.Fatal("grant survived account deletion", err)
	}
}
