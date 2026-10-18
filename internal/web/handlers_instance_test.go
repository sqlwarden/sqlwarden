package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/orgs"
	"github.com/uptrace/bun/dialect"
)

// setupInstance calls POST /api/setup and returns the access token. Setup
// strategies that need no input ignore the body.
func setupInstance(t *testing.T, app *application, email, name, password string) string {
	t.Helper()
	body := map[string]any{
		"email":             email,
		"name":              name,
		"password":          password,
		"organization_name": "Default Organization",
	}
	res := send(t, newTestRequest(t, http.MethodPost, "/api/setup", body), app.routes())
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("setupInstance: got %d: %s", res.StatusCode, res.BodyBytes)
	}
	tok, ok := res.BodyFields["access_token"].(string)
	if !ok {
		t.Fatal("setupInstance: access_token missing from response")
	}
	return tok
}

func TestSetupCreatesFirstInstanceAdmin(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	res := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
		"email":             "admin@example.com",
		"name":              "Admin",
		"password":          "securepass99",
		"organization_name": "Acme Cloud",
	}), app.routes())

	assert.Equal(t, res.StatusCode, http.StatusCreated)
	_, hasToken := res.BodyFields["access_token"]
	assert.Equal(t, hasToken, true)
	_, hasAccount := res.BodyFields["account"]
	assert.Equal(t, hasAccount, true)
	org, hasOrg := res.BodyFields["organization"].(map[string]any)
	assert.Equal(t, hasOrg, true)
	assert.Equal(t, org["slug"], "acme-cloud")
	assert.Equal(t, org["name"], "Acme Cloud")
}

func TestConcurrentSetupConfiguresInstanceOnce(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	db := testDB(app)
	if db.Dialect().Name() != dialect.PG {
		t.Skip("concurrent setup serialization is exercised against PostgreSQL")
	}
	db.SetMaxOpenConns(6)
	ctx := context.Background()

	// Holding the setup lock parks both setups after their pre-transaction
	// checks, so both reach the in-transaction check before either commits.
	holder, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	if err := db.LockFirstRunSetup(ctx, holder); err != nil {
		t.Fatal(err)
	}

	handler := app.routes()
	requests := []*http.Request{
		newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
			"email": "race-one@example.com", "name": "One", "password": "securepass99",
			"organization_name": "Race One", "organization_slug": "race-one",
		}),
		newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
			"email": "race-two@example.com", "name": "Two", "password": "securepass99",
			"organization_name": "Race Two", "organization_slug": "race-two",
		}),
	}
	statuses := make([]int, len(requests))
	var wg sync.WaitGroup
	for i, req := range requests {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			statuses[i] = rec.Code
		}()
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		err := db.NewSelect().TableExpr("pg_locks").ColumnExpr("COUNT(*)").
			Where("locktype = 'advisory'").Where("NOT granted").
			Where("database = (SELECT oid FROM pg_database WHERE datname = current_database())").
			Scan(ctx, &waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting == len(requests) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("setups waiting on the lock = %d, want %d", waiting, len(requests))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := holder.Commit(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()

	slices.Sort(statuses)
	assert.Equal(t, statuses[0], http.StatusCreated)
	assert.Equal(t, statuses[1], http.StatusConflict)
	admins, err := db.CountInstanceAdmins(ctx)
	assert.Nil(t, err)
	assert.Equal(t, admins, 1)
}

func TestSetupWritesAuditEvent(t *testing.T) {
	var events []audit.Event
	app := newTestAppWith(t, testAppOptions{audit: audit.WriterFunc(func(_ context.Context, event audit.Event) error {
		events = append(events, event)
		return nil
	})})

	input := identity.SetupInput{
		Email: "admin@example.com", Name: "Admin", Password: "securepass99",
		OrganizationName: "Acme Cloud",
	}
	plan, fieldErrors := identity.FormSetup.Plan(input)
	if len(fieldErrors) != 0 {
		t.Fatalf("setup plan errors: %v", fieldErrors)
	}
	res := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
		"email": input.Email, "name": input.Name, "password": input.Password,
		"organization_name": input.OrganizationName,
	}), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusCreated)

	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	event := events[0]
	if event.Action != audit.ActionSetupCompleted || event.Outcome != audit.OutcomeSuccess {
		t.Fatalf("audit action/outcome = %q/%q", event.Action, event.Outcome)
	}
	if event.Actor.SubjectKind != "account" || event.Actor.AuthMethod != plan.Method {
		t.Fatalf("audit actor = %+v", event.Actor)
	}
	if event.OrgID == nil {
		t.Fatal("audit org id is nil")
	}
}

func TestSetupInMultiUserModeSeedsFirstOrganizationAndOwnerPolicy(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	res := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
		"email":             "admin@example.com",
		"name":              "Admin",
		"password":          "securepass99",
		"organization_name": "First Organization",
		"organization_slug": "first-org",
	}), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusCreated)

	account, found, err := testDB(app).GetAccountByEmail(t.Context(), "admin@example.com")
	assert.Nil(t, err)
	assert.True(t, found)

	orgs, err := testDB(app).ListAccountOrgsPage(t.Context(), database.ListAccountOrgsParams{
		AccountID: account.ID,
		Page:      1,
		PageSize:  10,
	})
	assert.Nil(t, err)
	assert.Equal(t, orgs.Total, 1)
	assert.Equal(t, orgs.Items[0].Slug, "first-org")
	assert.Equal(t, orgs.Items[0].Name, "First Organization")
	assert.Equal(t, orgs.Items[0].Role, access.BuiltinOrgOwnerRole)
}

func TestSetupInMultiUserModeRequiresOrganization(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	res := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
		"email":    "admin@example.com",
		"name":     "Admin",
		"password": "securepass99",
	}), app.routes())

	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
	assertValidationField(t, res, "organization_name")
}

func TestSetupInMultiUserModeRejectsInvalidOrganizationSlug(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	res := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
		"email":             "admin@example.com",
		"name":              "Admin",
		"password":          "securepass99",
		"organization_name": "First Organization",
		"organization_slug": "First Org",
	}), app.routes())

	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
}

func TestSetupInMultiUserModeRejectsOverlongOrganizationSlug(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	res := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
		"email":             "admin@example.com",
		"name":              "Admin",
		"password":          "securepass99",
		"organization_name": "First Organization",
		"organization_slug": strings.Repeat("a", orgs.MaxSlugLength+1),
	}), app.routes())

	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
	assertValidationField(t, res, "organization_slug")
}

func TestSetupInMultiUserModeRejectsDuplicateOrganizationSlug(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, err := testDB(app).InsertOrg(t.Context(), "first-org", "Existing Organization")
	assert.Nil(t, err)

	res := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
		"email":             "admin@example.com",
		"name":              "Admin",
		"password":          "securepass99",
		"organization_name": "First Organization",
		"organization_slug": "first-org",
	}), app.routes())

	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)

	_, found, err := testDB(app).GetAccountByEmail(t.Context(), "admin@example.com")
	assert.Nil(t, err)
	assert.Equal(t, found, false)
}

func TestSetupInSingleUserModeSeedsLocalOrganizationAndOwnerPolicy(t *testing.T) {
	t.Parallel()
	app := newTestAppWith(t, testAppOptions{setup: identity.LocalSetup})
	app.invitationPolicy = orgs.InvitationsDisabled

	token := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	account, found, err := testDB(app).GetAccountByEmail(t.Context(), identity.LocalAccountEmail)
	assert.Nil(t, err)
	assert.True(t, found)

	orgs, err := testDB(app).ListAccountOrgsPage(t.Context(), database.ListAccountOrgsParams{
		AccountID: account.ID,
		Page:      1,
		PageSize:  10,
	})
	assert.Nil(t, err)
	assert.Equal(t, orgs.Total, 1)
	assert.Equal(t, orgs.Items[0].Slug, identity.LocalOrganizationSlug)
	assert.Equal(t, orgs.Items[0].Name, identity.LocalOrganizationName)
	assert.Equal(t, orgs.Items[0].Role, access.BuiltinOrgOwnerRole)

	createWorkspaceRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/orgs/local/workspaces", map[string]any{
		"name": "Default",
	}, token), app.routes())
	assert.Equal(t, createWorkspaceRes.StatusCode, http.StatusCreated)

	listWorkspaceRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/orgs/local/workspaces", nil, token), app.routes())
	assert.Equal(t, listWorkspaceRes.StatusCode, http.StatusOK)
	assert.Equal(t, int(listWorkspaceRes.BodyFields["total"].(float64)), 1)
}

func TestSetupStatus(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	before := send(t, newTestRequest(t, http.MethodGet, "/api/setup/status", nil), app.routes())
	assert.Equal(t, before.StatusCode, http.StatusOK)
	assert.Equal(t, before.BodyFields["configured"], false)

	setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	after := send(t, newTestRequest(t, http.MethodGet, "/api/setup/status", nil), app.routes())
	assert.Equal(t, after.StatusCode, http.StatusOK)
	assert.Equal(t, after.BodyFields["configured"], true)
}

func TestSetupStatusUnaffectedByRegularAccounts(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	account := seedAccount(t, app, "nonadmin@example.com", "Non Admin")
	if account.ID == 0 {
		t.Fatal("expected seeded account")
	}

	res := send(t, newTestRequest(t, http.MethodGet, "/api/setup/status", nil), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, res.BodyFields["configured"], false)
}

func TestSetupStatus_ReturnsStableShape(t *testing.T) {
	t.Parallel()

	app := newTestApp(t)

	res := send(t, newTestRequest(t, http.MethodGet, "/api/setup/status", nil), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assertBodyContainsJSONKeys(t, res.BodyBytes, "configured", "setup_requires_input", "invitations_enabled", "profile")
	assert.Equal(t, res.BodyFields["setup_requires_input"].(bool), true)
	assert.Equal(t, res.BodyFields["invitations_enabled"].(bool), true)
	assert.Equal(t, res.BodyFields["profile"].(string), config.ProfileServer)
}

func TestSetupBlockedAfterFirstAdmin(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	// First setup succeeds.
	setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	// Second setup is rejected.
	res := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
		"email":             "admin2@example.com",
		"name":              "Admin2",
		"password":          "securepass99",
		"organization_name": "Another Organization",
	}), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusConflict)
}

func TestSetupValidation(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	// Missing fields.
	res := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
		"email": "admin@example.com",
		// missing name and password
	}), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)

	// Short password.
	res2 := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
		"email":    "admin@example.com",
		"name":     "Admin",
		"password": "short",
	}), app.routes())
	assert.Equal(t, res2.StatusCode, http.StatusUnprocessableEntity)
}

func TestCreateOrgRequiresInstanceAdmin(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	// Setup an instance admin.
	setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	// A regular (non-admin) user cannot create orgs.
	regRes := registerTestUser(t, app, "regular@example.com", "Regular", "securepass99")
	assert.Equal(t, regRes.StatusCode, http.StatusCreated)
	loginRes := loginTestUser(t, app, "regular@example.com", "securepass99")
	assert.Equal(t, loginRes.StatusCode, http.StatusOK)
	tok := extractAccessToken(t, loginRes)

	orgRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/orgs", map[string]any{"name": "MyOrg"}, tok), app.routes())
	assert.Equal(t, orgRes.StatusCode, http.StatusForbidden)
}

func TestCreateOrgAllowedForInstanceAdmin(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	orgRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/orgs", map[string]any{"name": "MyOrg"}, adminTok), app.routes())
	assert.Equal(t, orgRes.StatusCode, http.StatusCreated)
	assert.Equal(t, orgRes.BodyFields["name"].(string), "MyOrg")
}

func TestCreateOrgAllowedForInstanceAdminWithCustomSlug(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	orgRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/orgs", map[string]any{
		"name": "My Org",
		"slug": "my-org",
	}, adminTok), app.routes())
	assert.Equal(t, orgRes.StatusCode, http.StatusCreated)
	assert.Equal(t, orgRes.BodyFields["slug"].(string), "my-org")
}

func TestListInstanceAdmins(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	res := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/admins", nil, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)

	var admins struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(res.BodyBytes, &admins); err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, admins.Total, 1)
	assert.Equal(t, len(admins.Items), 1)
}

func TestListInstanceAdminsAfterPromotion(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")
	regRes := registerTestUser(t, app, "list-second@example.com", "List Second", "securepass99")
	assert.Equal(t, regRes.StatusCode, http.StatusCreated)

	addRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/admins",
		map[string]any{"email": "list-second@example.com"}, adminTok), app.routes())
	assert.Equal(t, addRes.StatusCode, http.StatusNoContent)

	listRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/admins", nil, adminTok), app.routes())
	assert.Equal(t, listRes.StatusCode, http.StatusOK)

	var admins struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(listRes.BodyBytes, &admins); err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, admins.Total, 2)
	assert.Equal(t, len(admins.Items), 2)
}

func TestListInstanceAdmins_SupportsPaginationAndSort(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")
	regRes := registerTestUser(t, app, "third@example.com", "Third", "securepass99")
	assert.Equal(t, regRes.StatusCode, http.StatusCreated)

	addRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/admins",
		map[string]any{"email": "third@example.com"}, adminTok), app.routes())
	assert.Equal(t, addRes.StatusCode, http.StatusNoContent)

	listRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/admins?sort=account_id&order=desc&page=1&page_size=1", nil, adminTok), app.routes())
	assert.Equal(t, listRes.StatusCode, http.StatusOK)
	assert.Equal(t, int(listRes.BodyFields["total"].(float64)), 2)

	items := listRes.BodyFields["items"].([]any)
	assert.Equal(t, len(items), 1)
}

func TestListInstanceAdmins_SupportsSearch(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")
	regRes := registerTestUser(t, app, "searchable@example.com", "Searchable User", "securepass99")
	assert.Equal(t, regRes.StatusCode, http.StatusCreated)

	addRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/admins",
		map[string]any{"email": "searchable@example.com"}, adminTok), app.routes())
	assert.Equal(t, addRes.StatusCode, http.StatusNoContent)

	listRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/admins?q=searchable", nil, adminTok), app.routes())
	assert.Equal(t, listRes.StatusCode, http.StatusOK)
	assert.Equal(t, int(listRes.BodyFields["total"].(float64)), 1)
}

func TestListInstanceAdminsRequiresInstanceAdmin(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	regRes := registerTestUser(t, app, "regular@example.com", "Regular", "securepass99")
	assert.Equal(t, regRes.StatusCode, http.StatusCreated)
	loginRes := loginTestUser(t, app, "regular@example.com", "securepass99")
	tok := extractAccessToken(t, loginRes)

	res := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/admins", nil, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusForbidden)
}

func TestListInstanceAdminsRequiresAuth(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	res := send(t, newTestRequest(t, http.MethodGet, "/api/v1/instance/admins", nil), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnauthorized)
}

func TestGetInstanceSettings(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	res := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/settings", nil, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, res.BodyFields["instance_name"], "SQLWarden")
	assert.Equal(t, res.BodyFields["base_url"], any(app.config.BootstrapBaseURL))
}

func TestUpdateInstanceSettings(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	res := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"instance_name":        "Acme SQLWarden",
		"instance_description": "Shared database access for Acme.",
		"support_email":        "support@example.com",
		"base_url":             "https://sqlwarden.example.com",
	}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, res.BodyFields["instance_name"], "Acme SQLWarden")
	assert.Equal(t, res.BodyFields["instance_description"], "Shared database access for Acme.")
	assert.Equal(t, res.BodyFields["support_email"], "support@example.com")
	assert.Equal(t, res.BodyFields["base_url"], "https://sqlwarden.example.com")

	getRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/settings", nil, adminTok), app.routes())
	assert.Equal(t, getRes.StatusCode, http.StatusOK)
	assert.Equal(t, getRes.BodyFields["instance_name"], "Acme SQLWarden")
	assert.Equal(t, getRes.BodyFields["instance_description"], "Shared database access for Acme.")
	assert.Equal(t, getRes.BodyFields["support_email"], "support@example.com")
	assert.Equal(t, getRes.BodyFields["base_url"], "https://sqlwarden.example.com")
}

func TestUpdateInstanceSettingsSQLiteLocalTargets(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	getRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/settings", nil, adminTok), app.routes())
	assert.Equal(t, getRes.StatusCode, http.StatusOK)
	assert.Equal(t, getRes.BodyFields["sqlite_local_targets_enabled"], true)

	res := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"sqlite_local_targets_enabled": false,
	}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, res.BodyFields["sqlite_local_targets_enabled"], false)

	reGetRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/settings", nil, adminTok), app.routes())
	assert.Equal(t, reGetRes.StatusCode, http.StatusOK)
	assert.Equal(t, reGetRes.BodyFields["sqlite_local_targets_enabled"], false)
}

func TestUpdateInstanceSettingsSQLiteInMemoryTargets(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")
	updateInstanceSettingsForTest(t, app, func(s *database.InstanceSettings) {
		s.SQLiteInMemoryTargetsEnabled = false
	})

	getRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/settings", nil, adminTok), app.routes())
	assert.Equal(t, getRes.StatusCode, http.StatusOK)
	assert.Equal(t, getRes.BodyFields["sqlite_memory_targets_enabled"], false)

	res := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"sqlite_memory_targets_enabled": true,
	}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, res.BodyFields["sqlite_memory_targets_enabled"], true)

	reGetRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/settings", nil, adminTok), app.routes())
	assert.Equal(t, reGetRes.StatusCode, http.StatusOK)
	assert.Equal(t, reGetRes.BodyFields["sqlite_memory_targets_enabled"], true)
}

func TestUpdateInstanceSettingsQueryHistoryFields(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	res := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"query_history_mode":                "off",
		"query_history_retention_count":     100,
		"query_history_retention_count_max": 1000,
		"query_favorites_mode":              "local",
	}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, res.BodyFields["query_history_mode"], "off")
	assert.Equal(t, res.BodyFields["query_history_retention_count"], any(float64(100)))
	assert.Equal(t, res.BodyFields["query_history_retention_count_max"], any(float64(1000)))
	assert.Equal(t, res.BodyFields["query_favorites_mode"], "local")

	getRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/settings", nil, adminTok), app.routes())
	assert.Equal(t, getRes.StatusCode, http.StatusOK)
	assert.Equal(t, getRes.BodyFields["query_history_mode"], "off")
	assert.Equal(t, getRes.BodyFields["query_favorites_mode"], "local")
}

func TestUpdateInstanceSettingsValidatesQueryHistoryFields(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	res := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"query_history_mode":            "sometimes",
		"query_history_retention_count": 0,
		"query_favorites_mode":          "always",
	}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
	assertValidationField(t, res, "query_history_mode")
	assertValidationField(t, res, "query_history_retention_count")
	assertValidationField(t, res, "query_favorites_mode")
}

func TestUpdateInstanceSettingsRejectsRetentionCountAboveMax(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	res := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"query_history_retention_count_max": 50,
	}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
}

func TestUpdateInstanceSettingsValidatesFields(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	res := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"instance_name": "",
		"support_email": "not-an-email",
		"base_url":      "not-a-url",
	}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
	assertValidationField(t, res, "instance_name")
	assertValidationField(t, res, "support_email")
	assertValidationField(t, res, "base_url")
}

func TestUpdateInstanceSettingsRequiresInstanceAdmin(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	regRes := registerTestUser(t, app, "settings-user@example.com", "Settings User", "securepass99")
	assert.Equal(t, regRes.StatusCode, http.StatusCreated)
	loginRes := loginTestUser(t, app, "settings-user@example.com", "securepass99")
	tok := extractAccessToken(t, loginRes)

	res := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings",
		map[string]any{"instance_name": "Denied"}, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusForbidden)
}

func TestListOrganizations(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")
	send(t, newAuthRequest(t, http.MethodPost, "/api/v1/orgs", map[string]any{"name": "Alpha Team"}, adminTok), app.routes())
	send(t, newAuthRequest(t, http.MethodPost, "/api/v1/orgs", map[string]any{"name": "Zeta Labs"}, adminTok), app.routes())

	res := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/orgs?q=zeta&slug=zeta-labs&sort=name&order=desc&page=1&page_size=1", nil, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)

	var payload struct {
		Items    []map[string]any `json:"items"`
		Page     int              `json:"page"`
		PageSize int              `json:"page_size"`
		Total    int              `json:"total"`
	}
	if err := json.Unmarshal(res.BodyBytes, &payload); err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, payload.Page, 1)
	assert.Equal(t, payload.PageSize, 1)
	assert.Equal(t, payload.Total, 1)
	assert.Equal(t, len(payload.Items), 1)
	assert.Equal(t, payload.Items[0]["name"], "Zeta Labs")
	if payload.Items[0]["member_count"] != float64(1) {
		t.Fatalf("expected member_count=1, got %v", payload.Items[0]["member_count"])
	}
	if payload.Items[0]["team_count"] != float64(0) {
		t.Fatalf("expected team_count=0, got %v", payload.Items[0]["team_count"])
	}
}

func TestListOrganizationsRequiresInstanceAdmin(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	setupInstance(t, app, "admin@example.com", "Admin", "securepass99")
	registerTestUser(t, app, "regular@example.com", "Regular", "securepass99")
	loginRes := loginTestUser(t, app, "regular@example.com", "securepass99")
	tok := extractAccessToken(t, loginRes)

	res := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/orgs", nil, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusForbidden)
}

func TestListInstanceAccounts(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")
	assert.Equal(t, registerTestUser(t, app, "zeta-account@example.com", "Zeta Account", "securepass99").StatusCode, http.StatusCreated)
	assert.Equal(t, registerTestUser(t, app, "alpha-account@example.com", "Alpha Account", "securepass99").StatusCode, http.StatusCreated)

	res := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/accounts?q=account&sort=email&order=asc&page=1&page_size=1", nil, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)

	var payload struct {
		Items    []map[string]any `json:"items"`
		Page     int              `json:"page"`
		PageSize int              `json:"page_size"`
		Total    int              `json:"total"`
	}
	if err := json.Unmarshal(res.BodyBytes, &payload); err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, payload.Page, 1)
	assert.Equal(t, payload.PageSize, 1)
	assert.Equal(t, payload.Total, 2)
	assert.Equal(t, len(payload.Items), 1)
	assert.Equal(t, payload.Items[0]["email"], "alpha-account@example.com")
}

func TestCreateInstanceAccount(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")
	createRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/accounts",
		map[string]any{"email": "created@example.com", "name": "Created User", "password": "securepass99"}, adminTok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	assert.Equal(t, createRes.BodyFields["email"], "created@example.com")
	assert.Equal(t, createRes.BodyFields["name"], "Created User")

	loginRes := loginTestUser(t, app, "created@example.com", "securepass99")
	assert.Equal(t, loginRes.StatusCode, http.StatusOK)

	account, found, err := testDB(app).GetAccountByEmail(t.Context(), "created@example.com")
	assert.Nil(t, err)
	assert.True(t, found)
	orgs, err := testDB(app).ListAccountOrgsPage(t.Context(), database.ListAccountOrgsParams{AccountID: account.ID, Page: 1, PageSize: 10})
	assert.Nil(t, err)
	assert.Equal(t, orgs.Total, 0)
}

func TestCreateInstanceAccountDuplicateAndValidation(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")
	duplicateRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/accounts",
		map[string]any{"email": "admin@example.com", "name": "Admin Again", "password": "securepass99"}, adminTok), app.routes())
	assert.Equal(t, duplicateRes.StatusCode, http.StatusUnprocessableEntity)
	assertValidationField(t, duplicateRes, "email")

	invalidRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/accounts",
		map[string]any{"email": "not-an-email", "name": "", "password": "short"}, adminTok), app.routes())
	assert.Equal(t, invalidRes.StatusCode, http.StatusUnprocessableEntity)
	assertValidationField(t, invalidRes, "email")
	assertValidationField(t, invalidRes, "name")
	assertValidationField(t, invalidRes, "password")
}

func TestInstanceAccountsRequireInstanceAdmin(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	setupInstance(t, app, "admin@example.com", "Admin", "securepass99")
	assert.Equal(t, registerTestUser(t, app, "regular@example.com", "Regular", "securepass99").StatusCode, http.StatusCreated)
	loginRes := loginTestUser(t, app, "regular@example.com", "securepass99")
	tok := extractAccessToken(t, loginRes)

	listRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/accounts", nil, tok), app.routes())
	assert.Equal(t, listRes.StatusCode, http.StatusForbidden)
	createRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/accounts",
		map[string]any{"email": "created@example.com", "name": "Created User", "password": "securepass99"}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusForbidden)
}

func TestAddInstanceAdmin(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	// Register a second user.
	regRes := registerTestUser(t, app, "second@example.com", "Second", "securepass99")
	assert.Equal(t, regRes.StatusCode, http.StatusCreated)

	// Add them as instance admin.
	res := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/admins",
		map[string]any{"email": "second@example.com"}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusNoContent)

	// Now they show up in the list.
	listRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/admins", nil, adminTok), app.routes())
	var admins struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(listRes.BodyBytes, &admins); err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, admins.Total, 2)
	assert.Equal(t, len(admins.Items), 2)
}

func TestAddInstanceAdminDuplicateIsIdempotent(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	res := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/admins",
		map[string]any{"email": "admin@example.com"}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusNoContent)
}

func TestAddInstanceAdminUnknownEmail(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	res := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/admins",
		map[string]any{"email": "nobody@example.com"}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusNotFound)
}

func TestAddInstanceAdminValidation(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	res := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/admins",
		map[string]any{}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
}

func TestAddInstanceAdminRequiresInstanceAdmin(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	regRes := registerTestUser(t, app, "regular@example.com", "Regular", "securepass99")
	assert.Equal(t, regRes.StatusCode, http.StatusCreated)
	loginRes := loginTestUser(t, app, "regular@example.com", "securepass99")
	tok := extractAccessToken(t, loginRes)

	res := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/admins",
		map[string]any{"email": "admin@example.com"}, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusForbidden)
}

func TestRemoveInstanceAdmin(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	// Add a second admin.
	regRes := registerTestUser(t, app, "second@example.com", "Second", "securepass99")
	assert.Equal(t, regRes.StatusCode, http.StatusCreated)
	secondID := fmt.Sprintf("%v", regRes.BodyFields["id"])

	send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/admins",
		map[string]any{"email": "second@example.com"}, adminTok), app.routes())

	// Remove the second admin.
	delRes := send(t, newAuthRequest(t, http.MethodDelete, "/api/v1/instance/admins/"+secondID, nil, adminTok), app.routes())
	assert.Equal(t, delRes.StatusCode, http.StatusNoContent)

	// Back to one admin.
	listRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/admins", nil, adminTok), app.routes())
	var admins struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(listRes.BodyBytes, &admins); err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, admins.Total, 1)
	assert.Equal(t, len(admins.Items), 1)
}

func TestRemoveLastInstanceAdminBlocked(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	// Get the admin account ID from the list.
	listRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/admins", nil, adminTok), app.routes())
	var admins struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(listRes.BodyBytes, &admins); err != nil {
		t.Fatal(err)
	}
	adminID := fmt.Sprintf("%v", admins.Items[0]["account_id"])

	delRes := send(t, newAuthRequest(t, http.MethodDelete, "/api/v1/instance/admins/"+adminID, nil, adminTok), app.routes())
	assert.Equal(t, delRes.StatusCode, http.StatusUnprocessableEntity)
}

func TestRemoveInstanceAdminInvalidID(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	delRes := send(t, newAuthRequest(t, http.MethodDelete, "/api/v1/instance/admins/not-a-number", nil, adminTok), app.routes())
	assert.Equal(t, delRes.StatusCode, http.StatusNotFound)
}

func TestAddedInstanceAdminCanCreateOrg(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	// Register a second user and promote them.
	regRes := registerTestUser(t, app, "promoted@example.com", "Promoted", "securepass99")
	assert.Equal(t, regRes.StatusCode, http.StatusCreated)

	send(t, newAuthRequest(t, http.MethodPost, "/api/v1/instance/admins",
		map[string]any{"email": "promoted@example.com"}, adminTok), app.routes())

	// Second user logs in and creates an org.
	loginRes := loginTestUser(t, app, "promoted@example.com", "securepass99")
	tok := extractAccessToken(t, loginRes)

	orgRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/orgs", map[string]any{"name": "PromotedOrg"}, tok), app.routes())
	assert.Equal(t, orgRes.StatusCode, http.StatusCreated)
}

func TestInstanceSettingsOmitSchemaLazyThreshold(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	adminTok := setupInstance(t, app, "admin@example.com", "Admin", "securepass99")

	getRes := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/instance/settings", nil, adminTok), app.routes())
	assert.Equal(t, getRes.StatusCode, http.StatusOK)
	if _, present := getRes.BodyFields["schema_lazy_threshold"]; present {
		t.Fatalf("instance settings still report schema_lazy_threshold: %v", getRes.BodyFields["schema_lazy_threshold"])
	}

	unknownRes := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"not_a_setting": 250,
	}, adminTok), app.routes())
	res := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"schema_lazy_threshold": 250,
	}, adminTok), app.routes())
	assert.Equal(t, res.StatusCode, unknownRes.StatusCode)
	assert.NotEqual(t, res.StatusCode, http.StatusInternalServerError)
}

func TestSetupDesktopIsSelfSealing(t *testing.T) {
	t.Parallel()
	app := newTestAppWith(t, testAppOptions{setup: identity.LocalSetup})
	app.invitationPolicy = orgs.InvitationsDisabled

	res := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{}), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusCreated)
	assert.NotEqual(t, res.BodyFields["access_token"].(string), "")
	org := res.BodyFields["organization"].(map[string]any)
	assert.Equal(t, org["slug"].(string), identity.LocalOrganizationSlug)
	before, err := testDB(app).NewSelect().TableExpr("accounts").Count(t.Context())
	assert.Nil(t, err)

	again := send(t, newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{}), app.routes())
	assert.Equal(t, again.StatusCode, http.StatusConflict)

	after, err := testDB(app).NewSelect().TableExpr("accounts").Count(t.Context())
	assert.Nil(t, err)
	assert.Equal(t, after, before)
}

func TestSetupStatusReportsCapabilities(t *testing.T) {
	t.Parallel()
	app := newTestAppWith(t, testAppOptions{setup: identity.LocalSetup})
	app.invitationPolicy = orgs.InvitationsDisabled

	res := send(t, newTestRequest(t, http.MethodGet, "/api/setup/status", nil), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, res.BodyFields["configured"].(bool), false)
	assert.Equal(t, res.BodyFields["setup_requires_input"].(bool), false)
	assert.Equal(t, res.BodyFields["invitations_enabled"].(bool), false)
}

func TestSetupStatusReportsConfiguredProfile(t *testing.T) {
	t.Parallel()
	app := newTestAppWith(t, testAppOptions{setup: identity.LocalSetup})
	app.config.Profile = config.ProfileDesktop

	res := send(t, newTestRequest(t, http.MethodGet, "/api/setup/status", nil), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, res.BodyFields["profile"].(string), config.ProfileDesktop)
}

func TestSetupStoresResolvedClientIPOnAuthSession(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	req := newTestRequest(t, http.MethodPost, "/api/setup", map[string]any{
		"email":             "ip-admin@example.com",
		"name":              "Admin",
		"password":          "securepass99",
		"organization_name": "Default Organization",
	})
	req.RemoteAddr = "203.0.113.9:1234"
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusCreated)

	var ip string
	err := testDB(app).NewSelect().TableExpr("auth_sessions").ColumnExpr("ip_address").Limit(1).Scan(t.Context(), &ip)
	assert.Nil(t, err)
	assert.Equal(t, ip, "203.0.113.9")
}
