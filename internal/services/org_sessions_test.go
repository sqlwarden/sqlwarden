package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/orgs"
)

func TestServicesRefuseRevokedOrgAccessSessionWithoutMiddleware(t *testing.T) {
	deps := newTestDeps(t)
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, err := deps.DB.InsertOrg(ctx, "acme", "Acme")
	if err != nil {
		t.Fatal(err)
	}
	member, err := deps.DB.InsertAccount(ctx, "member@example.com", "Member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.AddOrgMember(ctx, org.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour)
	authSession, err := deps.DB.InsertAuthSession(ctx, member.ID, expires, "test", "127.0.0.1", database.SessionAuth{Method: "password", Assurance: "aal1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.EnsureOrgAccessSession(ctx, authSession.ID, org.ID, member.ID, expires); err != nil {
		t.Fatal(err)
	}
	p := accountPrincipal(member.ID)
	p.Credential = access.CredentialInfo{Kind: access.CredentialSession, ID: authSession.ID}

	if _, err := svc.Orgs.Get(ctx, p, orgs.GetInput{OrgID: org.ID}); err != nil {
		t.Fatalf("Get with an active organization access session = %v", err)
	}
	if err := deps.DB.RevokeOrgAccessSessionsForMember(ctx, org.ID, member.ID, nil, "test"); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Orgs.Get(ctx, p, orgs.GetInput{OrgID: org.ID})
	var rejected *access.OrgSessionRejectedError
	if !errors.As(err, &rejected) || rejected.Reason != access.OrgSessionRevoked {
		t.Fatalf("Get with a revoked organization access session = %v, want %s rejection", err, access.OrgSessionRevoked)
	}

	other, err := deps.DB.InsertAuthSession(ctx, member.ID, expires, "test", "127.0.0.1", database.SessionAuth{Method: "password", Assurance: "aal1"})
	if err != nil {
		t.Fatal(err)
	}
	p.Credential.ID = other.ID
	if _, err := svc.Orgs.Get(ctx, p, orgs.GetInput{OrgID: org.ID}); err != nil {
		t.Fatalf("Get with a different sign-in session = %v, want nil", err)
	}
}
