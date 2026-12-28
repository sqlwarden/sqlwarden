package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/settings"
	"github.com/sqlwarden/internal/token"
)

func testConfig(t *testing.T) config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.HTTPPort = 0
	cfg.DB.DSN = filepath.Join(t.TempDir(), "app.db")
	cfg.Files.StorageBackends = map[string]config.FileStorageBackend{
		config.DefaultFilesActiveBackend: {Type: config.FilesStorageBackendFilesystem, RootDir: t.TempDir()},
	}
	return cfg
}

func TestBuildAllBuildsJobsSettingsAndHTTP(t *testing.T) {
	built, err := Build(context.Background(), Options{Config: testConfig(t), Logger: discardLogger(), Edition: testEdition()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = built.Close(context.Background()) })
	if got := built.ProcessKindNames(); !slices.Equal(got, []string{"jobs", "settings", "http"}) {
		t.Fatalf("ProcessKindNames() = %v", got)
	}
}

func TestBuildWiresComposedCredentialProviderIntoRuntime(t *testing.T) {
	resolveCalls := 0
	built, err := Build(context.Background(), Options{
		Config: testConfig(t), Logger: discardLogger(), Edition: credentialEdition{resolveCalls: &resolveCalls},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = built.Close(context.Background()) })

	_, err = built.runtime.Open(context.Background(), execution.OpenRequest{Scope: execution.Scope{
		OrgID: "1", WorkspaceID: "1", AccountID: "1", ConnectionID: "1",
	}})
	if err == nil {
		t.Fatal("runtime opened a missing connection")
	}
	if resolveCalls != 1 {
		t.Fatalf("credential decorator Resolve calls = %d, want 1", resolveCalls)
	}
}

func TestBuildCommandsBuildNoProcessKinds(t *testing.T) {
	for _, cmd := range []Command{CommandMigrate, CommandRotateKeys} {
		built, err := Build(context.Background(), Options{Config: testConfig(t), Logger: discardLogger(), Command: cmd, Edition: testEdition()})
		if err != nil {
			t.Fatal(err)
		}
		if got := built.ProcessKindNames(); len(got) != 0 {
			t.Fatalf("command %d built process kinds %v", cmd, got)
		}
		_ = built.Close(context.Background())
	}
}

func TestBuildRejectsInvalidConfiguration(t *testing.T) {
	cfg := testConfig(t)
	cfg.ProcessKinds = []string{config.ProcessKindRealtime}
	if _, err := Build(context.Background(), Options{Config: cfg, Logger: discardLogger(), Edition: testEdition()}); err == nil {
		t.Fatal("Build accepted an unimplemented process kind")
	}
}

func TestBuildRejectsMissingEditionBeforeOpeningDatabase(t *testing.T) {
	if _, err := Build(context.Background(), Options{Config: testConfig(t), Logger: discardLogger()}); err == nil {
		t.Fatal("Build accepted a missing edition")
	}
	if openDatabases.Load() != 0 {
		t.Fatalf("%d databases opened before edition validation", openDatabases.Load())
	}
}

func TestBuildClosesDatabaseWhenModuleRegistrationFails(t *testing.T) {
	if _, err := Build(context.Background(), Options{Config: testConfig(t), Logger: discardLogger(), Edition: failingEdition{}}); err == nil {
		t.Fatal("Build accepted a failed module registration")
	}
	if openDatabases.Load() != 0 {
		t.Fatalf("%d databases left open after module registration failed", openDatabases.Load())
	}
}

func TestBuildRejectsUnwiredEditionContributions(t *testing.T) {
	_, err := Build(context.Background(), Options{Config: testConfig(t), Logger: discardLogger(), Edition: settingEdition{}})
	if err == nil || !strings.Contains(err.Error(), "settings") {
		t.Fatalf("error = %v, want unsupported settings contribution", err)
	}
	if openDatabases.Load() != 0 {
		t.Fatalf("%d databases left open after unwired contribution", openDatabases.Load())
	}
}

func TestBuildClosesDatabaseWhenWebConstructionFails(t *testing.T) {
	cfg := testConfig(t)
	failWebConstruction = errors.New("injected")
	t.Cleanup(func() { failWebConstruction = nil })
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	if _, err := Build(context.Background(), Options{Config: cfg, Logger: logger, Edition: testEdition()}); err == nil {
		t.Fatal("Build did not return the injected error")
	}
	if openDatabases.Load() != 0 {
		t.Fatalf("%d databases left open", openDatabases.Load())
	}
	var closed []string
	for line := range strings.Lines(logs.String()) {
		var entry struct {
			Msg      string `json:"msg"`
			Resource string `json:"resource"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Msg == "resource closed" {
			closed = append(closed, entry.Resource)
		}
	}
	if want := []string{"execution", "database"}; !slices.Equal(closed, want) {
		t.Fatalf("closed resources = %v, want %v", closed, want)
	}
}

func TestMCPDisabled(t *testing.T) {
	var logs bytes.Buffer
	cfg := testConfig(t)
	built, err := Build(t.Context(), Options{Config: cfg, Logger: slog.New(slog.NewTextHandler(&logs, nil)), Edition: testEdition()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = built.Close(context.Background()) })
	db, err := database.New(cfg.DB.Driver, cfg.DB.DSN, discardLogger())
	assert.Nil(t, err)
	defer assert.Close(t, db)
	raw, owner, orgID := storedMCPToken(t, built, db)
	for _, method := range []string{"GET", "POST", "DELETE", "OPTIONS", "HEAD", "PUT", "PATCH", "QUERY", "TRACE", "CONNECT"} {
		req := httptest.NewRequest(method, "/mcp", strings.NewReader(`{"params":"sensitive-row"}`))
		req.Header.Set("Authorization", "Bearer "+raw)
		rec := httptest.NewRecorder()
		built.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != "Bearer" || !strings.Contains(rec.Body.String(), `"code":"invalid_authentication_token"`) {
			t.Errorf("%s /mcp: status %d, want bearer rejection", method, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"reason":"mcp_disabled"`) {
			t.Fatal("expected organization policy refusal")
		}
		out := logs.String() + rec.Body.String()
		if strings.Contains(out, raw) || strings.Contains(out, token.Hash(raw)) || strings.Contains(out, "sensitive-row") {
			t.Fatal("request leaked")
		}
	}
	testMCPActivation(t, built, raw, owner, orgID)
}

func testMCPActivation(t *testing.T, built *Application, raw string, owner access.Principal, orgID int64) {
	ctx := t.Context()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+raw)
		built.Handler().ServeHTTP(w, r)
	}))
	defer server.Close()
	set := func(enabled bool) {
		_, err := built.services.Settings.UpdateMCPPolicy(ctx, owner, orgID, settings.MCPChanges{Enabled: &enabled})
		assert.Nil(t, err)
	}
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, &sdk.ClientOptions{Logger: discardLogger()})
		connect := func() (*sdk.ClientSession, error) {
			return client.Connect(ctx, &sdk.StreamableClientTransport{Endpoint: server.URL + "/mcp", DisableStandaloneSSE: true}, &sdk.ClientSessionOptions{ProtocolVersion: version})
		}
		if _, err := connect(); err == nil {
			t.Fatal("initialized while off")
		}
		set(true)
		session, err := connect()
		assert.Nil(t, err)
		if session.InitializeResult().ProtocolVersion != version {
			t.Fatal("wrong version")
		}
		tools, err := session.ListTools(ctx, nil)
		assert.Nil(t, err)
		if len(tools.Tools) != 4 || tools.Tools[0].Name != "browse_schema" || tools.Tools[1].Name != "describe_tables" || tools.Tools[2].Name != "find_tables" || tools.Tools[3].Name != "list_connections" {
			t.Fatal("missing tool")
		}
		call := &sdk.CallToolParams{Name: "list_connections", Arguments: struct{}{}}
		got, err := session.CallTool(ctx, call)
		assert.Nil(t, err)
		if got.IsError || len(got.Content) != 1 || !strings.Contains(got.Content[0].(*sdk.TextContent).Text, "Reports") {
			t.Fatal("missing connection")
		}
		if version == "2025-11-25" {
			testManagementCredentials(t, built, raw)
		}
		set(false)
		if _, err := session.ListTools(ctx, nil); err == nil {
			t.Fatal("listed while off")
		}
		if _, err := session.CallTool(ctx, call); err == nil {
			t.Fatal("called while off")
		}
		_ = session.Close()
	}
}

func testManagementCredentials(t *testing.T, built *Application, raw string) {
	issued, err := built.services.Identity.Login(t.Context(), identity.LoginInput{Email: "alice@example.org", Password: "test-password"}, access.RequestAttributes{})
	assert.Nil(t, err)
	request := func(method, path, bearer string, cookie bool, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(`{"enabled":true}`))
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie {
			req.AddCookie(&http.Cookie{Name: "refresh_token", Value: issued.RefreshToken})
		}
		rec := httptest.NewRecorder()
		built.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s: status %d, want %d", method, path, rec.Code, want)
		}
		return rec.Body.Bytes()
	}
	const account = "/api/v1/account/tokens"
	const org = "/api/v1/orgs/example"
	history := request("GET", account, issued.AccessToken, false, 200)
	request("POST", "/mcp", issued.AccessToken, false, 401)
	request("POST", "/mcp", "", true, 401)
	for _, route := range []struct{ method, path string }{
		{"GET", account}, {"POST", account}, {"DELETE", account + "/script"},
		{"GET", org + "/tokens"}, {"DELETE", org + "/tokens/script"},
		{"GET", org + "/mcp-settings"}, {"PATCH", org + "/mcp-settings"},
	} {
		request(route.method, route.path, raw, false, 401)
		request(route.method, route.path, "", true, 401)
	}
	testIssuedToken(t, built.Handler(), issued.AccessToken, history)
}

func testIssuedToken(t *testing.T, h http.Handler, browser string, history []byte) {
	var list struct{ Items []map[string]any }
	assert.Nil(t, json.Unmarshal(history, &list))
	if len(list.Items) != 1 {
		t.Fatal("missing seeded token")
	}
	item := list.Items[0]
	body, err := json.Marshal(map[string]any{"org_id": item["org_id"], "connection_ids": item["connection_ids"], "permissions": item["permissions"], "label": "nightly"})
	assert.Nil(t, err)
	send := func(method, path, bearer, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2025-11-25")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s: status %d, want %d", method, path, rec.Code, want)
		}
		return rec.Body.Bytes()
	}
	const tokens = "/api/v1/account/tokens"
	var created struct{ ID, Token string }
	assert.Nil(t, json.Unmarshal(send("POST", tokens, browser, string(body), 201), &created))
	call := func(want int) {
		t.Helper()
		data := send("POST", "/mcp", created.Token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_connections","arguments":{}}}`, want)
		if want == 200 && !bytes.Contains(data, []byte("Reports")) {
			t.Fatal("missing connection")
		}
	}
	call(200)
	for _, policy := range []string{`{"enabled":false}`, `{"max_lifetime_days":1}`} {
		const path = "/api/v1/orgs/example/mcp-settings"
		send("PATCH", path, browser, policy, 200)
		call(401)
		send("PATCH", path, browser, `{"enabled":true,"max_lifetime_days":366}`, 200)
		call(200)
	}
	send("DELETE", tokens+"/"+created.ID, browser, "", 204)
	call(401)
}

func storedMCPToken(t *testing.T, built *Application, db *database.DB) (string, access.Principal, int64) {
	t.Helper()
	ctx := t.Context()
	setup, err := built.services.Identity.Setup(ctx, identity.SetupInput{Name: "Alice", Email: "alice@example.org", Password: "test-password", OrganizationName: "Example"}, access.RequestAttributes{})
	assert.Nil(t, err)
	p := access.Principal{Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: setup.Account.ID}}
	ws, err := built.services.Catalog.CreateWorkspace(ctx, p, catalog.CreateWorkspaceInput{OrgID: setup.Org.ID, Name: "Billing"})
	assert.Nil(t, err)
	conn, err := db.InsertConnection(ctx, ws.ID, nil, "Reports", "postgres", "open")
	assert.Nil(t, err)
	resource, err := db.MCPResource(ctx)
	assert.Nil(t, err)
	now := time.Now().UTC()
	raw := identity.GeneratePersonalAccessToken()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal("could not seed PAT fixture")
		}
	}
	exec(`INSERT INTO access_grants (id,account_id,org_id,resource,created_at,expires_at)
 VALUES ('grant',?,?,?,?,?)`, setup.Account.ID, setup.Org.ID, resource, now, now.Add(time.Hour))
	exec("INSERT INTO grant_selections VALUES ('grant','connection',?)", conn.ID)
	exec("INSERT INTO grant_permissions VALUES ('grant',?)", access.PermConnRead)
	exec(`INSERT INTO personal_access_tokens (id,grant_id,label,token_hash,suffix,created_at)
 VALUES ('script','grant','reports',?,?,?)`, token.Hash(raw), raw[len(raw)-4:], now)
	store := identity.PersonalAccessTokens{DB: db, Now: time.Now}
	verified, ok, err := store.Verify(ctx, "Bearer "+raw)
	if err != nil || !ok || verified.Kind != access.CredentialAPIKey || verified.AccountID != setup.Account.ID {
		t.Fatal("fixture PAT did not authenticate")
	}
	return raw, p, setup.Org.ID
}

func TestHealthRoutesOnAllProcess(t *testing.T) {
	built, err := Build(context.Background(), Options{Config: testConfig(t), Logger: discardLogger(), Edition: testEdition()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = built.Close(context.Background()) })
	handler := built.Handler()
	for _, path := range []string{"/livez", "/api/setup/status"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
	}
}

func TestBuildAcquiresResourcesInDependencyOrder(t *testing.T) {
	built, err := Build(context.Background(), Options{Config: testConfig(t), Logger: discardLogger(), Edition: testEdition()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = built.Close(context.Background()) })
	want := []string{"database", "execution", "web"}
	if got := built.ResourceOrder(); !slices.Equal(got, want) {
		t.Fatalf("ResourceOrder() = %v, want %v", got, want)
	}
}

func TestBuildRotateKeysCommandBuildsNoWebApplication(t *testing.T) {
	built, err := Build(context.Background(), Options{Config: testConfig(t), Logger: discardLogger(), Command: CommandRotateKeys, Edition: testEdition()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = built.Close(context.Background()) })
	if want := []string{"database", "execution"}; !slices.Equal(built.ResourceOrder(), want) {
		t.Fatalf("ResourceOrder() = %v, want %v", built.ResourceOrder(), want)
	}
	if _, err := built.RotateEncryptionKeys(context.Background()); err != nil {
		t.Fatalf("RotateEncryptionKeys without the web application: %v", err)
	}
}

func TestBuildMigrateCommandOpensOnlyTheDatabase(t *testing.T) {
	cfg := testConfig(t)
	cfg.DB.Automigrate = false
	built, err := Build(context.Background(), Options{Config: cfg, Logger: discardLogger(), Command: CommandMigrate, Edition: testEdition()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = built.Close(context.Background()) })
	if got := built.ResourceOrder(); !slices.Equal(got, []string{"database"}) {
		t.Fatalf("ResourceOrder() = %v, want only the database", got)
	}
	if _, err := built.RotateEncryptionKeys(context.Background()); err == nil {
		t.Fatal("RotateEncryptionKeys succeeded on a migrate-only application")
	}
}

func TestBuildLeavesNoDatabaseOpenAfterClose(t *testing.T) {
	built, err := Build(context.Background(), Options{Config: testConfig(t), Logger: discardLogger(), Edition: testEdition()})
	if err != nil {
		t.Fatal(err)
	}
	if err := built.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if openDatabases.Load() != 0 {
		t.Fatalf("%d databases left open", openDatabases.Load())
	}
}

func TestReadyzReportsStartState(t *testing.T) {
	built, err := Build(context.Background(), Options{Config: testConfig(t), Logger: discardLogger(), Edition: testEdition()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = built.Close(context.Background()) })
	probe := func() int {
		rec := httptest.NewRecorder()
		built.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		return rec.Code
	}
	if code := probe(); code != http.StatusServiceUnavailable {
		t.Fatalf("GET /readyz before Start = %d, want 503", code)
	}
	if err := built.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if code := probe(); code != http.StatusOK {
		t.Fatalf("GET /readyz after Start = %d, want 200", code)
	}
	if len(built.readiness) != 1 || built.readiness[0].name != "application database" {
		t.Fatalf("readiness checks = %+v, want the application database ping", built.readiness)
	}
}

func TestBuildStartCloseDoesNotLeakGoroutines(t *testing.T) {
	cfg := testConfig(t)
	cycle := func() {
		built, err := Build(context.Background(), Options{Config: cfg, Logger: discardLogger(), Edition: testEdition()})
		if err != nil {
			t.Fatal(err)
		}
		if err := built.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := built.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	cycle()
	// database.MigrateUp leaves its migrate instance open, so later cycles
	// reuse the migrated database to measure only what Build owns.
	cfg.DB.Automigrate = false
	baseline := settledGoroutines()
	for range 3 {
		cycle()
	}
	if got := settledGoroutines(); got > baseline {
		t.Fatalf("goroutines after repeated build/start/close = %d, want at most %d", got, baseline)
	}
}

func TestEnsureSQLiteParentDir(t *testing.T) {
	cfg := testConfig(t)
	cfg.DB.DSN = filepath.Join(t.TempDir(), "nested", "sqlwarden.db")
	built, err := Build(context.Background(), Options{Config: cfg, Logger: discardLogger(), Edition: testEdition()})
	if err != nil {
		t.Fatalf("build against a nested sqlite path: %v", err)
	}
	_ = built.Close(context.Background())
}
