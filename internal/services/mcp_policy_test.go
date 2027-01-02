package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/settings"
	"github.com/sqlwarden/internal/token"
)

func TestMCPDefaultOff(t *testing.T) {
	d := newTestDeps(t)
	f := newDelegationFixture(t, d)
	f.table.exec("DELETE FROM organization_runtime_settings WHERE org_id = ?", f.orgA)
	_, err := tokenService(t, d).CreatePersonalAccessToken(t.Context(), tokenOwner(f.alice), tokenInput(f))
	if !errors.Is(err, access.ErrForbidden) {
		t.Fatalf("creation while off: %v", err)
	}
}

func mcpGraph(t *testing.T, d Deps) graph {
	d, err := d.withDefaults()
	mustFor(t)(err)
	return newGraph(d)
}

func TestOrganizationMCP(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			dsn := filepath.Join(t.TempDir(), "policy.db")
			if driver == "postgres" {
				dsn = delegationDSN(t)
			}
			d := newTestDepsOver(t, driver, dsn)
			f := newDelegationFixture(t, d)
			admin := seedBenchMember(t, d, f.orgA, "admin")
			bindBenchRole(t, d, f.orgA, database.RoleBinding{RoleID: builtinOrgRoleIDs(t, d, f.orgA)[access.BuiltinOrgAdminRole], SubjectType: access.SubjectTypeAccount, SubjectID: admin.Subject.ID, ResourceType: "org", ResourceID: f.orgA})
			testMCPAdminAccess(t, f, d, admin)
			testMCPLimits(t, f, d, admin)
			testMCPConcurrentUpdates(t, f, d, newTestDepsOver(t, driver, dsn), admin)
		})
	}
}

func testMCPAdminAccess(t *testing.T, f *delegationFixture, d Deps, admin access.Principal) {
	ctx, must := t.Context(), mustFor(t)
	member := seedBenchMember(t, d, f.orgA, "reader")
	bindBenchRole(t, d, f.orgA, database.RoleBinding{RoleID: createBenchRole(t, d, f.orgA, "read settings", "org", access.PermOrgRead), SubjectType: access.SubjectTypeAccount, SubjectID: member.Subject.ID, ResourceType: "org", ResourceID: f.orgA})
	g := mcpGraph(t, d)
	s := g.newIdentity()
	issued, err := s.CreatePersonalAccessToken(ctx, tokenOwner(f.alice), tokenInput(f))
	must(err)
	view, err := g.settings.GetOrg(ctx, member, settings.GetOrgInput{OrgID: f.orgA})
	must(err)
	data, err := json.Marshal(view)
	must(err)
	if strings.Contains(string(data), "mcp_") {
		t.Fatal("controls in org:read view")
	}
	for _, tc := range []struct {
		p    access.Principal
		want error
	}{{member, access.ErrForbidden}, {accountPrincipal(f.ownerB), access.ErrNotFound}} {
		_, read := g.settings.MCPPolicy(ctx, tc.p, f.orgA)
		_, write := g.settings.UpdateMCPPolicy(ctx, tc.p, f.orgA, settings.MCPChanges{Enabled: new(false)})
		_, list := s.OrganizationTokens(ctx, tc.p, f.orgA)
		_, revoke := s.RevokeOrganizationToken(ctx, tc.p, f.orgA, issued.ID)
		for _, err := range []error{read, write, list, revoke} {
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		}
	}
	foreign := accountPrincipal(f.ownerB)
	rows, err := s.OrganizationTokens(ctx, foreign, f.orgB)
	must(err)
	if len(rows) != 0 {
		t.Fatal("foreign token visible")
	}
	if _, err := s.RevokeOrganizationToken(ctx, foreign, f.orgB, issued.ID); !errors.Is(err, access.ErrNotFound) {
		t.Fatal(err)
	}
	_, err = authenticateToken(ctx, d, issued.Token)
	must(err)
	writer := seedBenchMember(t, d, f.orgA, "writer")
	bindBenchRole(t, d, f.orgA, database.RoleBinding{
		RoleID:      createBenchRole(t, d, f.orgA, "manage settings", "org", access.PermOrgWrite),
		SubjectType: access.SubjectTypeAccount, SubjectID: writer.Subject.ID, ResourceType: "org", ResourceID: f.orgA,
	})
	for _, p := range []access.Principal{accountPrincipal(f.ownerA), admin, writer} {
		policy, err := g.settings.MCPPolicy(ctx, p, f.orgA)
		must(err)
		if policy != (access.MCPPolicy{Enabled: true, MaxLifetimeDays: 366}) {
			t.Fatal(policy)
		}
		rows, err := s.OrganizationTokens(ctx, p, f.orgA)
		must(err)
		if len(rows) != 1 || rows[0].AccountID != f.alice || rows[0].Label != "Nightly" ||
			rows[0].State != "active" || rows[0].LastUsedAt == nil || rows[0].ExpiresAt.IsZero() ||
			!slices.Equal(rows[0].ConnectionIDs, tokenInput(f).ConnectionIDs) || !slices.Equal(rows[0].Permissions, tokenInput(f).Permissions) {
			t.Fatal("wrong history")
		}
	}
	testMCPAdminAudit(t, f, d, admin, issued)
}

func testMCPAdminAudit(t *testing.T, f *delegationFixture, d Deps, admin access.Principal, issued identity.CreatedPersonalAccessToken) {
	ctx, must := t.Context(), mustFor(t)
	var logs bytes.Buffer
	d.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	var events []audit.Event
	d.Audit = audit.WriterFunc(func(_ context.Context, e audit.Event) error {
		events = append(events, e)
		return errors.New("private audit error")
	})
	g := mcpGraph(t, d)
	s := g.newIdentity()
	for range 2 {
		_, err := g.settings.UpdateMCPPolicy(ctx, admin, f.orgA, settings.MCPChanges{ReadOnly: new(true)})
		must(err)
		_, err = s.RevokeOrganizationToken(ctx, admin, f.orgA, issued.ID)
		must(err)
	}
	if len(events) != 2 || events[0].Action != "org_settings.mcp_updated" || events[0].Metadata["changed"] != "mcp_read_only" ||
		events[1].Action != "personal_access_token.admin_revoked" || events[1].Metadata["grant_id"] == "" ||
		events[1].Metadata["owner_id"] != fmt.Sprint(f.alice) || events[1].ResourceID != issued.ID {
		t.Fatal("wrong admin events")
	}
	for _, e := range events {
		if e.Actor.SubjectID == nil || *e.Actor.SubjectID != admin.Subject.ID || e.Actor.CredentialID != admin.Credential.ID || e.OrgID == nil || *e.OrgID != f.orgA || e.Outcome != audit.OutcomeSuccess || e.OccurredAt.IsZero() {
			t.Fatal("wrong event attribution")
		}
	}
	history, err := s.OrganizationTokens(ctx, admin, f.orgA)
	must(err)
	if history[0].State != "revoked" {
		t.Fatal("not revoked")
	}
	data, err := json.Marshal(events)
	must(err)
	for _, private := range []string{issued.Token, token.Hash(issued.Token), "Nightly", "private audit error"} {
		if strings.Contains(string(data)+logs.String(), private) {
			t.Fatal("private event data")
		}
	}
	if strings.Count(logs.String(), "audit write failed") != 2 {
		t.Fatal("missing failure logs")
	}
	if _, err = authenticateToken(ctx, d, issued.Token); err == nil {
		t.Fatal("revoked credential accepted")
	}
}

func testMCPLimits(t *testing.T, f *delegationFixture, d Deps, admin access.Principal) {
	ctx, must := t.Context(), mustFor(t)
	g := mcpGraph(t, d)
	now := time.Now().UTC()
	s := identity.New(identity.Deps{Store: d.DB, Requirer: g.requirer, Revoker: g.revoker, Now: func() time.Time { return now }})
	set := func(in settings.MCPChanges) {
		t.Helper()
		_, err := g.settings.UpdateMCPPolicy(ctx, admin, f.orgA, in)
		must(err)
	}
	for _, invalid := range []int{0, 367} {
		if _, err := g.settings.UpdateMCPPolicy(ctx, admin, f.orgA, settings.MCPChanges{MaxLifetimeDays: &invalid}); !errors.Is(err, settings.ErrValidation) {
			t.Fatal(err)
		}
	}
	issue := func(days int) identity.CreatedPersonalAccessToken {
		in := tokenInput(f)
		in.LifetimeDays = &days
		in.Permissions = []string{access.PermConnExecute}
		issued, err := s.CreatePersonalAccessToken(ctx, tokenOwner(f.alice), in)
		must(err)
		return issued
	}
	short := issue(1)
	now = now.Add(-365*24*time.Hour - time.Hour)
	long := issue(366)
	now = now.Add(365*24*time.Hour + time.Hour)
	p, err := authenticateToken(ctx, d, long.Token)
	must(err)
	set(settings.MCPChanges{MaxLifetimeDays: new(1)})
	if _, err := s.CreatePersonalAccessToken(ctx, tokenOwner(f.alice), tokenInput(f)); !errors.Is(err, access.ErrForbidden) {
		t.Fatal(err)
	}
	_, err = authenticateToken(ctx, d, short.Token)
	must(err)
	check := func(reason string) {
		_, err := authenticateToken(ctx, d, long.Token)
		var ce *identity.CredentialError
		if !errors.As(err, &ce) || ce.Reason != reason {
			t.Fatal("wrong authentication refusal", err)
		}
		perms, err := g.requirer.DelegatedPermissions(ctx, p)
		must(err)
		if len(perms) != 0 {
			t.Fatal(perms)
		}
		f.refused(t, "policy", access.ErrForbidden, reason, func() error { _, err := f.list(t, p); return err })
	}
	check(access.DenyReasonGrantLifetime)
	set(settings.MCPChanges{Enabled: new(false)})
	check(access.DenyReasonMCPDisabled)
	set(settings.MCPChanges{Enabled: new(true)})
	check(access.DenyReasonGrantLifetime)
	set(settings.MCPChanges{MaxLifetimeDays: new(366)})
	_, err = authenticateToken(ctx, d, long.Token)
	must(err)
	testMCPReadOnly(t, f, g, admin, p)
	for _, kind := range delegatedKinds {
		testMCPReadOnly(t, f, g, admin, f.delegate(t, kind))
	}
}

func testMCPReadOnly(t *testing.T, f *delegationFixture, g graph, admin, p access.Principal) {
	ctx, must := t.Context(), mustFor(t)
	for _, readOnly := range []bool{true, false} {
		_, err := g.settings.UpdateMCPPolicy(ctx, admin, f.orgA, settings.MCPChanges{ReadOnly: &readOnly})
		must(err)
		perms, err := g.requirer.DelegatedPermissions(ctx, p)
		must(err)
		if !slices.Contains(perms, access.PermConnDQL) || slices.Contains(perms, access.PermConnExecute) == readOnly {
			t.Fatal(perms)
		}
		must(f.read(t, p, "x", "SELECT 1"))
		must(f.inspect(t, p, "x"))
		for _, perm := range []string{access.PermConnDML, access.PermConnDDL, access.PermConnExecute} {
			_, err := g.requirer.Delegate(ctx, p, perm)
			if readOnly && !errors.Is(err, access.ErrForbidden) || !readOnly && err != nil {
				t.Fatal(perm, err)
			}
		}
	}
}

func testMCPConcurrentUpdates(t *testing.T, f *delegationFixture, d, other Deps, admin access.Principal) {
	ctx, must := t.Context(), mustFor(t)
	a, b := mcpGraph(t, d), mcpGraph(t, other)
	owner := accountPrincipal(f.ownerA)
	start := make(chan struct{})
	done := make(chan error, 2)
	go func() {
		<-start
		_, err := a.settings.UpdateMCPPolicy(ctx, owner, f.orgA, settings.MCPChanges{MaxLifetimeDays: new(90)})
		done <- err
	}()
	go func() {
		<-start
		_, err := b.settings.UpdateMCPPolicy(ctx, admin, f.orgA, settings.MCPChanges{ReadOnly: new(true)})
		done <- err
	}()
	close(start)
	must(<-done)
	must(<-done)
	got, err := a.settings.MCPPolicy(ctx, owner, f.orgA)
	must(err)
	if got != (access.MCPPolicy{Enabled: true, ReadOnly: true, MaxLifetimeDays: 90}) {
		t.Fatal(got)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	go func() {
		done <- d.DB.UpdateMCPPolicy(ctx, f.orgA, func(m access.MCPPolicy) access.MCPPolicy {
			close(entered)
			<-release
			m.Enabled = false
			return m
		})
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal("settings lock failed", err)
	}
	service := b.newIdentity()
	issuance := make(chan error, 1)
	go func() {
		_, err := service.CreatePersonalAccessToken(ctx, tokenOwner(f.alice), tokenInput(f))
		issuance <- err
	}()
	close(release)
	must(<-done)
	if err := <-issuance; !errors.Is(err, access.ErrForbidden) {
		t.Fatalf("issuance after disable: %v", err)
	}
}
