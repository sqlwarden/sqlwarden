package access

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type fakeGrants struct {
	grant Grant
	found bool
	err   error
}

func (g fakeGrants) GetGrant(context.Context, string) (Grant, bool, error) {
	return g.grant, g.found, g.err
}

var grantNow = time.Unix(1700000000, 0)

func delegatedFixture() (Principal, Grant) {
	p := accountPrincipal(reqAccount)
	p.Credential = CredentialInfo{Kind: CredentialOAuthToken, ID: "token", GrantID: "g", ClientID: "client", Resource: "mcp", ExpiresAt: grantNow.Add(time.Minute)}
	return p, Grant{
		CreatedAt: grantNow.Add(-time.Hour), Policy: MCPPolicy{Enabled: true, MaxLifetimeDays: 366},
		ID: "g", AccountID: reqAccount, Resource: "mcp", ClientID: "client", OrgID: reqOrg, ConnectionIDs: []int64{reqConn},
		Operations: []string{PermConnRead, PermConnDQL}, ExpiresAt: grantNow.Add(time.Minute),
	}
}

func TestMCPPolicyLifetime(t *testing.T) {
	policy := MCPPolicy{Enabled: true, MaxLifetimeDays: 90}
	end := grantNow.Add(90 * 24 * time.Hour)
	if reason := policy.Refusal(grantNow, end); reason != "" {
		t.Fatal(reason)
	}
	for _, expiry := range []time.Time{{}, grantNow, end.Add(time.Nanosecond)} {
		if reason := policy.Refusal(grantNow, expiry); reason != DenyReasonGrantLifetime {
			t.Fatal(reason)
		}
	}
}

func TestDelegateRefusesWithOneReason(t *testing.T) {
	past := grantNow.Add(-time.Hour)
	for _, tc := range []struct {
		name   string
		change func(*Principal, *Grant)
		reason string
	}{
		{"credential expires now", func(p *Principal, _ *Grant) { p.Credential.ExpiresAt = grantNow }, DenyReasonCredentialExpired},
		{"grant expires now", func(_ *Principal, g *Grant) { g.ExpiresAt = grantNow }, DenyReasonGrantExpired},
		{"grant without expiry", func(_ *Principal, g *Grant) { g.ExpiresAt = time.Time{} }, DenyReasonGrantExpired},
		{"revoked", func(_ *Principal, g *Grant) { g.RevokedAt = &past }, DenyReasonGrantRevoked},
		{"other grant", func(_ *Principal, g *Grant) { g.ID = "other" }, DenyReasonGrantInvalid},
		{"other account", func(_ *Principal, g *Grant) { g.AccountID++ }, DenyReasonGrantInvalid},
		{"other audience", func(_ *Principal, g *Grant) { g.Resource = "other" }, DenyReasonGrantInvalid},
		{"no audience", func(p *Principal, g *Grant) { p.Credential.Resource, g.Resource = "", "" }, DenyReasonGrantInvalid},
		{"other client", func(_ *Principal, g *Grant) { g.ClientID = "other" }, DenyReasonGrantInvalid},
		{"OAuth without client", func(p *Principal, g *Grant) { p.Credential.ClientID, g.ClientID = "", "" }, DenyReasonGrantInvalid},
		{"PAT with client", func(p *Principal, _ *Grant) { p.Credential.Kind = CredentialAPIKey }, DenyReasonGrantInvalid},
		{"no organization", func(_ *Principal, g *Grant) { g.OrgID = 0 }, DenyReasonGrantInvalid},
		{"no connections", func(_ *Principal, g *Grant) { g.ConnectionIDs = nil }, DenyReasonGrantInvalid},
		{"no operations", func(_ *Principal, g *Grant) { g.Operations = nil }, DenyReasonGrantInvalid},
		{"unknown operation", func(_ *Principal, g *Grant) { g.Operations = append(g.Operations, PermConnUpdate) }, DenyReasonGrantInvalid},
		{"negative rows", func(_ *Principal, g *Grant) { g.MaxRows = -1 }, DenyReasonGrantInvalid},
		{"negative bytes", func(_ *Principal, g *Grant) { g.MaxBytes = -1 }, DenyReasonGrantInvalid},
		{"negative duration", func(_ *Principal, g *Grant) { g.MaxDuration = -1 }, DenyReasonGrantInvalid},
		{"operation not granted", func(_ *Principal, g *Grant) { g.Operations = []string{PermConnRead} }, DenyReasonGrantOperation},
		{"operation not in token", func(p *Principal, _ *Grant) { p.Credential.Operations = []string{PermConnRead} }, DenyReasonGrantOperation},
		{"empty token operations", func(p *Principal, _ *Grant) { p.Credential.Operations = []string{} }, DenyReasonGrantOperation},
		{"bound to another org", func(p *Principal, _ *Grant) { p.OrgBinding = boundTo(2) }, DenyReasonOrgBinding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, rec, _ := newRecordingRequirer()
			r.clock = func() time.Time { return grantNow }
			p, g := delegatedFixture()
			tc.change(&p, &g)
			WithGrants(fakeGrants{grant: g, found: true})(r)
			if _, err := r.Delegate(t.Context(), p, PermConnDQL); !errors.Is(err, ErrForbidden) {
				t.Fatalf("error = %v, want ErrForbidden", err)
			}
			if got := rec.only(t); got.Reason != tc.reason {
				t.Fatalf("reason = %q, want %q", got.Reason, tc.reason)
			}
		})
	}
}

func TestDelegatedPermissions(t *testing.T) {
	r, rec, _ := newRecordingRequirer()
	r.clock = func() time.Time { return grantNow }
	p, g := delegatedFixture()
	g.Operations = []string{PermConnExecute}
	p.Credential.Operations = []string{PermConnDQL, PermConnRead}
	WithGrants(fakeGrants{grant: g, found: true})(r)
	got, err := r.DelegatedPermissions(t.Context(), p)
	if err != nil || !slices.Equal(got, []string{PermConnDQL}) {
		t.Fatal(got, err)
	}
	g.Policy.ReadOnly = true
	p.Credential.Operations = nil
	WithGrants(fakeGrants{grant: g, found: true})(r)
	scoped, err := r.DelegateMetadata(t.Context(), p)
	if err != nil || !scoped.Ceiling.Allows(PermConnDQL) || scoped.Ceiling.Allows(PermConnDML) {
		t.Fatal("metadata ceiling ignores cap", err)
	}
	p.Credential.ExpiresAt = grantNow
	got, err = r.DelegatedPermissions(t.Context(), p)
	if err != nil || len(got) != 0 || len(rec.denials) != 0 {
		t.Fatal("discovery authorized or recorded an expired credential")
	}
}

func TestDelegateNarrowsThePrincipal(t *testing.T) {
	r, rec, policy := newRecordingRequirer()
	policy.grants[grantKey(reqAccount, reqOrg, "org", "connection", reqConn+1, PermConnRead)] = true
	r.clock = func() time.Time { return grantNow }
	p, g := delegatedFixture()
	WithGrants(fakeGrants{grant: g, found: true})(r)
	p.Ceiling = &ScopeSet{Permissions: []string{PermConnRead, PermConnUpdate}}

	got, err := r.DelegateMetadata(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	if grant, ok := got.Grant(); !ok || grant.ID != "g" || !slices.Equal(got.Ceiling.Permissions, []string{PermConnRead}) || *got.OrgBinding != reqOrg {
		t.Fatalf("principal = %+v", got)
	}
	can := func(p Principal, kind string, id int64, permission string) bool {
		return r.Can(t.Context(), p, reqOrg, "org", kind, id, permission)
	}
	if !can(got, "connection", reqConn, PermConnRead) || can(got, "connection", reqConn, PermConnUpdate) ||
		can(got, "connection", reqConn+1, PermConnRead) || can(got, "workspace", reqWorkspace, PermWsRead) || can(p, "connection", reqConn, PermConnRead) {
		t.Fatal("a check outside the grant, the ceiling or Delegate was admitted")
	}
	if len(rec.denials) != 0 {
		t.Fatalf("Can recorded %+v", rec.denials)
	}
}

func TestDelegateEnforcesAddedPermission(t *testing.T) {
	const permission = "conn:example"
	original := ListableConnectionPermissions
	ListableConnectionPermissions = append(slices.Clone(original), permission)
	t.Cleanup(func() { ListableConnectionPermissions = original })
	r, _, policy := newRecordingRequirer()
	r.clock = func() time.Time { return grantNow }
	p, g := delegatedFixture()
	g.Operations = []string{permission}
	WithGrants(fakeGrants{grant: g, found: true})(r)
	scoped, err := r.Delegate(t.Context(), p, permission)
	if err != nil {
		t.Fatal(err)
	}
	can := func() bool { return r.Can(t.Context(), scoped, reqOrg, "org", "connection", reqConn, permission) }
	if can() {
		t.Fatal("grant alone allowed the action")
	}
	policy.grants[grantKey(reqAccount, reqOrg, "org", "connection", reqConn, permission)] = true
	if !can() {
		t.Fatal("account and grant both allow the action")
	}
	p.Credential.Operations = []string{PermConnExecute}
	if _, err := r.Delegate(t.Context(), p, permission); !errors.Is(err, ErrForbidden) {
		t.Fatalf("token without %s: %v", permission, err)
	}
}

func TestDelegateWithoutAUsableGrant(t *testing.T) {
	r, rec, _ := newRecordingRequirer()
	r.clock = func() time.Time { return grantNow }
	p, g := delegatedFixture()
	browser := accountPrincipal(reqAccount)
	if got, err := r.Delegate(t.Context(), browser, PermConnDQL); err != nil || got.Ceiling != nil || got.OrgBinding != nil {
		t.Fatalf("browser principal = %+v, %v", got, err)
	}
	broken := errors.New("grants unavailable")
	WithGrants(fakeGrants{grant: g, found: true, err: broken})(r)
	if _, err := r.Delegate(t.Context(), p, PermConnDQL); !errors.Is(err, broken) || len(rec.denials) != 0 {
		t.Fatalf("error = %v, denials %+v", err, rec.denials)
	}
	for _, store := range []GrantStore{nil, fakeGrants{grant: g}} {
		rec.denials = nil
		r.grants = store
		if _, err := r.Delegate(t.Context(), p, PermConnDQL); !errors.Is(err, ErrForbidden) || rec.only(t).Reason != DenyReasonGrantInvalid {
			t.Fatalf("store %v: error = %v", store, err)
		}
	}
}
