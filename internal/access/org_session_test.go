package access

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeOrgSessions struct {
	session  OrgSession
	found    bool
	enforced bool
	err      error
	calls    int
}

func (f *fakeOrgSessions) OrgSession(context.Context, string, int64, int64) (OrgSession, bool, bool, error) {
	f.calls++
	return f.session, f.found, f.enforced, f.err
}

func sessionPrincipal(id int64) Principal {
	p := accountPrincipal(id)
	p.Credential = CredentialInfo{Kind: CredentialSession, ID: "auth-session"}
	return p
}

func TestRequirerRefusesRevokedOrExpiredOrgSession(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	revokedAt := now.Add(-time.Minute)
	tests := []struct {
		name     string
		sessions fakeOrgSessions
		reason   string
	}{
		{"revoked", fakeOrgSessions{session: OrgSession{RevokedAt: &revokedAt, ExpiresAt: now.Add(time.Hour)}, found: true, enforced: true}, OrgSessionRevoked},
		{"expired", fakeOrgSessions{session: OrgSession{ExpiresAt: now.Add(-time.Second)}, found: true, enforced: true}, OrgSessionExpired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, policy := newRequireFixture()
			rec := &recordedDenials{}
			req := NewRequirer(dir, policy, WithDenialRecorder(rec), WithOrgSessions(&tt.sessions))
			req.clock = func() time.Time { return now }

			_, err := req.Org(context.Background(), sessionPrincipal(reqAccount), reqOrg)
			var rejected *OrgSessionRejectedError
			if !errors.As(err, &rejected) || rejected.Reason != tt.reason || !errors.Is(err, ErrForbidden) {
				t.Fatalf("Org error = %v, want ErrForbidden rejection %s", err, tt.reason)
			}
			if got := rec.only(t); got.Reason != tt.reason || got.OrgID != reqOrg {
				t.Fatalf("denial = %+v, want reason %s", got, tt.reason)
			}
			if _, err := req.Workspace(context.Background(), sessionPrincipal(reqAccount), reqOrg, reqWorkspace, PermWsRead); !errors.Is(err, ErrForbidden) {
				t.Fatalf("Workspace error = %v, want ErrForbidden", err)
			}
		})
	}
}

func TestRequirerHonorsUsableOrInapplicableOrgSession(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	revokedAt := now.Add(-time.Minute)
	revoked := OrgSession{RevokedAt: &revokedAt, ExpiresAt: now.Add(time.Hour)}
	jobPrincipal := accountPrincipal(reqAccount)
	jobPrincipal.Credential = CredentialInfo{Kind: CredentialJob}
	tests := []struct {
		name      string
		principal Principal
		sessions  fakeOrgSessions
		wantCalls int
	}{
		{"active organization access session", sessionPrincipal(reqAccount), fakeOrgSessions{session: OrgSession{ExpiresAt: now.Add(time.Hour)}, found: true, enforced: true}, 1},
		{"organization not entered yet", sessionPrincipal(reqAccount), fakeOrgSessions{enforced: true}, 1},
		{"revocation disabled", sessionPrincipal(reqAccount), fakeOrgSessions{session: revoked, found: true}, 1},
		{"credential without a sign-in session", jobPrincipal, fakeOrgSessions{session: revoked, found: true, enforced: true}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, policy := newRequireFixture()
			req := NewRequirer(dir, policy, WithOrgSessions(&tt.sessions))
			req.clock = func() time.Time { return now }

			if _, err := req.Org(context.Background(), tt.principal, reqOrg); err != nil {
				t.Fatalf("Org error = %v, want nil", err)
			}
			if tt.sessions.calls != tt.wantCalls {
				t.Fatalf("OrgSession calls = %d, want %d", tt.sessions.calls, tt.wantCalls)
			}
		})
	}
}

func TestRequirerOrgSessionLookupErrorFails(t *testing.T) {
	dir, policy := newRequireFixture()
	boom := errors.New("boom")
	req := NewRequirer(dir, policy, WithOrgSessions(&fakeOrgSessions{err: boom}))
	if _, err := req.Org(context.Background(), sessionPrincipal(reqAccount), reqOrg); !errors.Is(err, boom) {
		t.Fatalf("Org error = %v, want lookup error", err)
	}
}

func TestRequirerChecksMembershipBeforeOrgSession(t *testing.T) {
	dir, policy := newRequireFixture()
	sessions := &fakeOrgSessions{enforced: true, found: true}
	req := NewRequirer(dir, policy, WithOrgSessions(sessions))
	if _, err := req.Org(context.Background(), sessionPrincipal(99), reqOrg); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Org error = %v, want ErrNotFound", err)
	}
	if sessions.calls != 0 {
		t.Fatalf("OrgSession called %d times for a non-member", sessions.calls)
	}
}
