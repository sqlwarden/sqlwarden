package services

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/token"
)

func TestPersonalAccessTokenRefusals(t *testing.T) {
	d := newTestDeps(t)
	f := newDelegationFixture(t, d)
	s := tokenService(t, d)
	p := tokenOwner(f.alice)
	ctx := t.Context()
	hidden := f.connection(t, "private", "Billing")
	grantCount := func() int { n, err := d.DB.NewSelect().Table("access_grants").Count(ctx); mustFor(t)(err); return n }
	before := grantCount()
	for name, change := range map[string]func(*identity.CreatePersonalAccessTokenInput){
		"long":           func(in *identity.CreatePersonalAccessTokenInput) { in.Label = strings.Repeat("é", 41) },
		"no connections": func(in *identity.CreatePersonalAccessTokenInput) { in.ConnectionIDs = nil },
		"no permissions": func(in *identity.CreatePersonalAccessTokenInput) { in.Permissions = nil },
		"foreign": func(in *identity.CreatePersonalAccessTokenInput) {
			in.ConnectionIDs = append(in.ConnectionIDs, f.refs["z"].ConnectionID)
		},
		"hidden":  func(in *identity.CreatePersonalAccessTokenInput) { in.ConnectionIDs = append(in.ConnectionIDs, hidden) },
		"unknown": func(in *identity.CreatePersonalAccessTokenInput) { in.Permissions = append(in.Permissions, "unknown") },
		"missing permission": func(in *identity.CreatePersonalAccessTokenInput) {
			in.ConnectionIDs = append(in.ConnectionIDs, f.refs["y"].ConnectionID)
		},
		"duplicate": func(in *identity.CreatePersonalAccessTokenInput) {
			in.ConnectionIDs = append(in.ConnectionIDs, in.ConnectionIDs[0])
		},
		"no membership": func(in *identity.CreatePersonalAccessTokenInput) {
			in.OrgID = f.orgB
			in.ConnectionIDs = []int64{f.refs["z"].ConnectionID}
		},
		"zero":     func(in *identity.CreatePersonalAccessTokenInput) { in.LifetimeDays = new(0) },
		"negative": func(in *identity.CreatePersonalAccessTokenInput) { in.LifetimeDays = new(-1) },
		"too long": func(in *identity.CreatePersonalAccessTokenInput) { in.LifetimeDays = new(367) },
	} {
		in := tokenInput(f)
		change(&in)
		if got, err := s.CreatePersonalAccessToken(ctx, p, in); err == nil || got.Token != "" || strings.Contains(err.Error(), "private") {
			t.Errorf("%s not refused safely", name)
		}
	}
	limited := p
	limited.Ceiling = &access.ScopeSet{Permissions: []string{access.PermConnDML}}
	if _, err := s.CreatePersonalAccessToken(ctx, limited, tokenInput(f)); !errors.Is(err, access.ErrForbidden) {
		t.Fatal("ignored ceiling", err)
	}
	d.Policy = denyingPolicy{d.Enforcer, map[int64]bool{f.refs["x"].ConnectionID: true}}
	if _, err := tokenService(t, d).CreatePersonalAccessToken(ctx, p, tokenInput(f)); !errors.Is(err, access.ErrNotFound) {
		t.Fatal("ignored decorator", err)
	}
	if list, err := s.ListPersonalAccessTokens(ctx, p); err != nil || len(list) != 0 || grantCount() != before {
		t.Fatal("refusal left records", err)
	}
}

func TestPersonalAccessTokenOwnership(t *testing.T) {
	d := newTestDeps(t)
	f := newDelegationFixture(t, d)
	s := tokenService(t, d)
	p := tokenOwner(f.alice)
	ctx := t.Context()
	issued, err := s.CreatePersonalAccessToken(ctx, p, tokenInput(f))
	mustFor(t)(err)
	bob := tokenOwner(seedBenchMember(t, d, f.orgA, "bob").Subject.ID)
	if list, err := s.ListPersonalAccessTokens(ctx, bob); err != nil || len(list) != 0 {
		t.Fatal("another account saw token", err)
	}
	for _, id := range []string{issued.ID, "missing"} {
		if _, err := s.RevokePersonalAccessToken(ctx, bob, id); !errors.Is(err, access.ErrNotFound) {
			t.Fatal("ownership leaked", err)
		}
	}
	for _, kind := range []access.CredentialKind{"", access.CredentialAPIKey, access.CredentialOAuthToken, access.CredentialJob, access.CredentialSCIMToken, access.CredentialLocal} {
		other := p
		other.Credential.Kind = kind
		_, createErr := s.CreatePersonalAccessToken(ctx, other, tokenInput(f))
		_, listErr := s.ListPersonalAccessTokens(ctx, other)
		_, revokeErr := s.RevokePersonalAccessToken(ctx, other, issued.ID)
		for _, err := range []error{createErr, listErr, revokeErr} {
			if !errors.Is(err, access.ErrForbidden) {
				t.Fatalf("credential %q: %v", kind, err)
			}
		}
	}
	if list, err := s.ListPersonalAccessTokens(ctx, p); err != nil || len(list) != 1 || list[0].State != "active" {
		t.Fatal("unauthorized change", err)
	}
}

func TestPersonalAccessTokenLimit(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			dsn := filepath.Join(t.TempDir(), "instance.db")
			if driver == "postgres" {
				dsn = delegationDSN(t)
			}
			d := newTestDepsOver(t, driver, dsn)
			f := newDelegationFixture(t, d)
			p := tokenOwner(f.alice)
			ctx := t.Context()
			must := mustFor(t)
			now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
			service := func(d Deps) *identity.Service {
				d, err := d.withDefaults()
				must(err)
				g := newGraph(d)
				return identity.New(identity.Deps{Store: d.DB, Requirer: g.requirer, Revoker: g.revoker, Now: func() time.Time { return now }})
			}
			s, other := service(d), service(newTestDepsOver(t, driver, dsn))
			in := tokenInput(f)
			in.LifetimeDays = new(1)
			in.Label = strings.Repeat("é", 40)
			expired, err := s.CreatePersonalAccessToken(ctx, p, in)
			must(err)
			now = now.Add(24 * time.Hour)
			in.LifetimeDays = new(366)
			revoked, err := s.CreatePersonalAccessToken(ctx, p, in)
			must(err)
			_, err = s.RevokePersonalAccessToken(ctx, p, revoked.ID)
			must(err)
			for range 49 {
				_, err = s.CreatePersonalAccessToken(ctx, p, in)
				must(err)
			}
			start, ready, done := make(chan struct{}), make(chan struct{}, 2), make(chan error, 2)
			for _, svc := range []*identity.Service{s, other} {
				go func() { ready <- struct{}{}; <-start; _, err := svc.CreatePersonalAccessToken(ctx, p, in); done <- err }()
			}
			<-ready
			<-ready
			close(start)
			a, b := <-done, <-done
			if a != nil {
				a, b = b, a
			}
			if a != nil || !errors.Is(b, identity.ErrTokenLimit) {
				t.Fatal("race", a, b)
			}
			items, err := s.ListPersonalAccessTokens(ctx, p)
			must(err)
			states := map[string]int{}
			for _, item := range items {
				states[item.State]++
			}
			if states["active"] != 50 || states["expired"] != 1 || states["revoked"] != 1 || len(items) != 52 {
				t.Fatal(states)
			}
			testTokenRollback(t, f, expired.Token, now)
		})
	}
}

func testTokenRollback(t *testing.T, f *delegationFixture, raw string, now time.Time) {
	ctx := t.Context()
	db := f.deps.DB
	existing, found, err := db.PersonalAccessTokenByHash(ctx, token.Hash(raw))
	if !found || err != nil {
		t.Fatal("missing token", err)
	}
	g := f.table.get(existing.GrantID)
	g.ID = "rollback"
	g.ExpiresAt = now.Add(400 * 24 * time.Hour)
	// Advance past the cap so only the final token insert violates uniqueness.
	err = db.InsertPersonalAccessToken(ctx, g, "failed", "duplicate", token.Hash(raw), "test", now.Add(367*24*time.Hour))
	if err == nil || errors.Is(err, identity.ErrTokenLimit) {
		t.Fatal("expected duplicate digest failure")
	}
	if _, found, err := db.GetGrant(ctx, g.ID); found || err != nil {
		t.Fatal("orphan grant", err)
	}
	n, err := db.NewSelect().Table("personal_access_tokens").Where("id='failed'").Count(ctx)
	if err != nil || n != 0 {
		t.Fatal("orphan token", err)
	}
}
