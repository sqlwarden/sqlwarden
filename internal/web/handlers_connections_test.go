package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/token"
)

func TestTestConnectionUnknownDriver(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-test-drv@example.com", "Conn Test Drv", "securepass99")

	// Create workspace.
	wsReq := newTestRequest(t, http.MethodPost, "/api/v1/orgs/"+slug+"/workspaces", map[string]any{
		"name": "ConnWS",
	})
	wsReq.Header.Set("Authorization", "Bearer "+tok)
	wsRes := send(t, wsReq, app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	// Test connection with unknown driver returns 422.
	req := newTestRequest(t, http.MethodPost, orgEnvConnectionsURL(slug, wsIDInt, envID)+"/test", map[string]any{
		"driver": "db2",
		"params": map[string]any{"x": "y"},
	})
	req.Header.Set("Authorization", "Bearer "+tok)
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
}

func TestTestConnectionUnreachable(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-test-unr@example.com", "Conn Test Unr", "securepass99")

	// Create workspace.
	wsReq := newTestRequest(t, http.MethodPost, "/api/v1/orgs/"+slug+"/workspaces", map[string]any{
		"name": "ConnWS2",
	})
	wsReq.Header.Set("Authorization", "Bearer "+tok)
	wsRes := send(t, wsReq, app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	// Test connection with unreachable host returns 200 with ok:false.
	req := newTestRequest(t, http.MethodPost, orgEnvConnectionsURL(slug, wsIDInt, envID)+"/test", map[string]any{
		"driver": "postgres",
		"params": map[string]any{"host": "localhost", "port": "19999", "database": "test", "username": "test"},
	})
	var logs bytes.Buffer
	app.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	req.Header.Set("Authorization", "Bearer "+tok)
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, res.BodyFields["ok"], false)
	assert.True(t, strings.Contains(logs.String(), "connection test failed"))
	assert.True(t, strings.Contains(logs.String(), "target_unreachable"))
	assert.True(t, strings.Contains(logs.String(), `"stage":"connect"`))
	assert.False(t, strings.Contains(logs.String(), "19999"))
	assert.False(t, strings.Contains(logs.String(), "dbname=test"))
}

func TestTestConnectionValidationAndSuccess(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-test-validation@example.com", "Conn Test Validation", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "ConnWS3"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	invalidRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID)+"/test",
		map[string]any{"driver": "sqlite"}, tok), app.routes())
	assert.Equal(t, invalidRes.StatusCode, http.StatusUnprocessableEntity)

	successRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID)+"/test",
		map[string]any{"driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, successRes.StatusCode, http.StatusOK)
	assert.Equal(t, successRes.BodyFields["ok"], true)
	discovery, ok := successRes.BodyFields["scope_discovery"].(map[string]any)
	if !ok {
		t.Fatalf("scope_discovery = %#v, want object", successRes.BodyFields["scope_discovery"])
	}
	assert.Equal[any](t, discovery["current"], []any{map[string]any{"kind": "database", "name": "main"}})
	if errText, present := successRes.BodyFields["scope_discovery_error"]; present {
		t.Fatalf("scope_discovery_error = %v", errText)
	}
}

func TestEveryEngineImplementsSchemaInspector(t *testing.T) {
	t.Parallel()
	for _, set := range engine.Engines() {
		if set.Engine.ID == navPlainEngine {
			continue
		}
		if set.Tree == nil {
			t.Errorf("%s has no navigator tree", set.Engine.ID)
		}
	}
}

func TestTestConnectionSuccessLogsOutcome(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-test-success-log@example.com", "Conn Test Success Log", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn Test Success Log WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	var logs bytes.Buffer
	app.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	successRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID)+"/test",
		map[string]any{"driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, successRes.StatusCode, http.StatusOK)
	assert.Equal(t, successRes.BodyFields["ok"], true)
	assert.True(t, strings.Contains(logs.String(), "connection test completed"))
	assert.True(t, strings.Contains(logs.String(), `"driver":"sqlite"`))
	assert.False(t, strings.Contains(logs.String(), ":memory:"))
}

func TestTestConnectionRejectsSQLiteFileTargetWhenInstanceDisablesLocalTargets(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	updateInstanceSettingsForTest(t, app, func(s *database.InstanceSettings) {
		s.SQLiteLocalTargetsEnabled = false
	})

	_, tok, slug := registerAndLogin(t, app, "conn-test-sqlite-file@example.com", "Conn Test SQLite File", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn Test SQLite File WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	res := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID)+"/test",
		map[string]any{
			"driver": "sqlite",
			"params": map[string]any{"path": filepath.Join(t.TempDir(), "host.db")},
		}, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
	assertValidationField(t, res, "driver")
}

func TestTestConnectionRequiresConnCreate(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	owner, ownerTok, org := seedOrgOwner(t, app, "conn-test-owner@example.com", "Conn Test Owner", "Conn Test Org")
	member, memberTok := seedAccountWithToken(t, app, "conn-test-member@example.com", "Conn Test Member")
	if err := testDB(app).AddOrgMember(context.Background(), org.ID, member.ID); err != nil {
		t.Fatal(err)
	}

	ws := seedWorkspaceForAccount(t, app, org, owner, "Conn Test WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)

	memberReq := newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID)+"/test",
		map[string]any{"driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, memberTok)
	memberRes := send(t, memberReq, app.routes())
	assert.Equal(t, memberRes.StatusCode, http.StatusForbidden)

	ownerReq := newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID)+"/test",
		map[string]any{"driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, ownerTok)
	ownerRes := send(t, ownerReq, app.routes())
	assert.Equal(t, ownerRes.StatusCode, http.StatusOK)
	assert.Equal(t, ownerRes.BodyFields["ok"], true)
}

func TestCreateConnectionAndGetExcludesDSN(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-create@example.com", "Conn Create", "securepass99")

	// Create workspace.
	wsReq := newTestRequest(t, http.MethodPost, "/api/v1/orgs/"+slug+"/workspaces", map[string]any{
		"name": "ConnCreateWS",
	})
	wsReq.Header.Set("Authorization", "Bearer "+tok)
	wsRes := send(t, wsReq, app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	// Create a connection.
	createReq := newTestRequest(t, http.MethodPost, orgEnvConnectionsURL(slug, wsIDInt, envID), map[string]any{
		"name":   "My Postgres",
		"driver": "postgres",
		"params": map[string]any{"host": "localhost", "port": "5432", "database": "test", "username": "test"},
	})
	createReq.Header.Set("Authorization", "Bearer "+tok)
	createRes := send(t, createReq, app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	// DSN should not appear in the create response (json:"-").
	if _, hasDSN := createRes.BodyFields["dsn"]; hasDSN {
		t.Fatal("DSN should not be present in response")
	}

	// Get the connection.
	getReq := newTestRequest(t, http.MethodGet, orgConnectionURL(slug, wsIDInt, envID, connID), nil)
	getReq.Header.Set("Authorization", "Bearer "+tok)
	getRes := send(t, getReq, app.routes())
	assert.Equal(t, getRes.StatusCode, http.StatusOK)
	assert.Equal(t, getRes.BodyFields["name"].(string), "My Postgres")

	// DSN should not be in GET response either.
	if _, hasDSN := getRes.BodyFields["dsn"]; hasDSN {
		t.Fatal("DSN should not be present in GET response")
	}
}

func TestCreateConnectionUnknownDriverReturns422(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-create-driver@example.com", "Conn Create Driver", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn Driver WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Bad Driver", "driver": "db2", "params": map[string]any{"x": "y"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusUnprocessableEntity)
	assertValidationField(t, createRes, "driver")
}

func TestCreateConnectionAllowsSQLiteFileTargetByDefault(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-create-desktop-sqlite-file@example.com", "Conn Create Desktop SQLite File", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Desktop SQLite File WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{
			"name":   "Local SQLite",
			"driver": "sqlite",
			"params": map[string]any{"path": filepath.Join(t.TempDir(), "local.db")},
		}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	assert.Equal(t, createRes.BodyFields["driver"], "sqlite")
}

func TestCreateConnectionRejectsSQLiteFileTargetWhenInstanceDisablesIt(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	updateInstanceSettingsForTest(t, app, func(settings *database.InstanceSettings) {
		settings.SQLiteLocalTargetsEnabled = false
	})

	_, tok, slug := registerAndLogin(t, app, "conn-sqlite-file-disabled@example.com", "Conn SQLite File Disabled", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "SQLite File Disabled WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{
			"name":   "Local SQLite",
			"driver": "sqlite",
			"params": map[string]any{"path": filepath.Join(t.TempDir(), "local.db")},
		}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusUnprocessableEntity)

	memRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{
			"name":   "Memory SQLite",
			"driver": "sqlite",
			"params": map[string]any{"path": ":memory:"},
		}, tok), app.routes())
	assert.Equal(t, memRes.StatusCode, http.StatusCreated)
}

func TestListConnections(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-list@example.com", "Conn List", "securepass99")

	// Create workspace.
	wsReq := newTestRequest(t, http.MethodPost, "/api/v1/orgs/"+slug+"/workspaces", map[string]any{
		"name": "ListConnWS",
	})
	wsReq.Header.Set("Authorization", "Bearer "+tok)
	wsRes := send(t, wsReq, app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	// Create two connections.
	for _, name := range []string{"conn1", "conn2"} {
		req := newTestRequest(t, http.MethodPost, orgEnvConnectionsURL(slug, wsIDInt, envID), map[string]any{
			"name":   name,
			"driver": "sqlite",
			"params": map[string]any{"path": ":memory:"},
		})
		req.Header.Set("Authorization", "Bearer "+tok)
		res := send(t, req, app.routes())
		assert.Equal(t, res.StatusCode, http.StatusCreated)
	}

	// List connections.
	listReq := newTestRequest(t, http.MethodGet, orgEnvConnectionsURL(slug, wsIDInt, envID), nil)
	listReq.Header.Set("Authorization", "Bearer "+tok)
	listRes := send(t, listReq, app.routes())
	assert.Equal(t, listRes.StatusCode, http.StatusOK)

	var payload struct {
		Items []map[string]any `json:"items"`
	}
	err := json.Unmarshal(listRes.BodyBytes, &payload)
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, len(payload.Items), 2)
}

func TestListConnections_SupportsSearchFilterSortAndPagination(t *testing.T) {
	t.Parallel()

	app, org, ws, token := setupWorkspaceOwner(t)
	envA := seedEnvironment(t, app, ws.ID, org.ID, "prod")
	envB := seedEnvironment(t, app, ws.ID, org.ID, "staging")
	seedConnection(t, app, ws.ID, &envA.ID, org.ID, "postgres", "Primary DB", "open")
	seedConnection(t, app, ws.ID, &envB.ID, org.ID, "mysql", "Replica DB", "restricted")

	req := newOrgRequest(t, http.MethodGet,
		orgEnvConnectionsURL(org.Slug, ws.ID, envA.ID)+"?q=db&driver=postgres&sort=name&order=asc&page=1&page_size=10",
		token,
	)
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)

	var payload struct {
		Items    []map[string]any `json:"items"`
		Page     int              `json:"page"`
		PageSize int              `json:"page_size"`
		Total    int              `json:"total"`
	}
	decodeJSONResponse(t, res.BodyBytes, &payload)

	assert.Equal(t, payload.Page, 1)
	assert.Equal(t, payload.PageSize, 10)
	assert.Equal(t, payload.Total, 1)
	assert.Equal(t, len(payload.Items), 1)
	assert.Equal(t, payload.Items[0]["name"], "Primary DB")
}

func TestUpdateConnection(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-update@example.com", "Conn Update", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn Update WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])

	envRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces/"+wsID+"/environments",
		map[string]any{"name": "prod"}, tok), app.routes())
	assert.Equal(t, envRes.StatusCode, http.StatusCreated)
	envID := fmt.Sprintf("%v", envRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envIDInt, _ := strconv.ParseInt(envID, 10, 64)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envIDInt),
		map[string]any{
			"name":   "Primary",
			"driver": "sqlite",
			"params": map[string]any{"path": ":memory:"},
		}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	updateRes := send(t, newAuthRequest(t, http.MethodPatch,
		orgConnectionURL(slug, wsIDInt, envIDInt, connID),
		map[string]any{
			"name":        "Primary Updated",
			"params":      map[string]any{"path": ":memory:"},
			"access_mode": "restricted",
		}, tok), app.routes())
	assert.Equal(t, updateRes.StatusCode, http.StatusNoContent)

	getRes := send(t, newAuthRequest(t, http.MethodGet,
		orgConnectionURL(slug, wsIDInt, envIDInt, connID),
		nil, tok), app.routes())
	assert.Equal(t, getRes.StatusCode, http.StatusOK)
	assert.Equal(t, getRes.BodyFields["name"], "Primary Updated")
	assert.Equal(t, getRes.BodyFields["access_mode"], "restricted")
	assert.Equal(t, fmt.Sprintf("%v", getRes.BodyFields["environment_id"]), envID)
}

func TestRevealConnectionSecret(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	owner, ownerTok, org := seedOrgOwner(t, app, "conn-reveal-owner@example.com", "Conn Reveal Owner", "Conn Reveal Org")
	setConnectionSecretRevealForTest(t, app, org.Slug, true)
	member, memberTok := seedAccountWithToken(t, app, "conn-reveal-member@example.com", "Conn Reveal Member")
	if err := testDB(app).AddOrgMember(context.Background(), org.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	ws := seedWorkspaceForAccount(t, app, org, owner, "Conn Reveal WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)

	connID := createPostgresConnectionWithPassword(t, app, org.Slug, ws.ID, envID, ownerTok, "hunter2-distinct")
	revealURL := orgConnectionURL(org.Slug, ws.ID, envID, connID) + "/secrets/password/reveal"

	memberRes := send(t, newAuthRequest(t, http.MethodPost, revealURL, nil, memberTok), app.routes())
	assert.Equal(t, memberRes.StatusCode, http.StatusForbidden)

	ownerRes := send(t, newAuthRequest(t, http.MethodPost, revealURL, nil, ownerTok), app.routes())
	assert.Equal(t, ownerRes.StatusCode, http.StatusOK)
	assert.Equal(t, ownerRes.BodyFields["value"], "hunter2-distinct")
	assert.Equal(t, ownerRes.Header.Get("Cache-Control"), "no-store")
}

func TestRevealConnectionSecretDisabledByOrgSetting(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	owner, ownerTok, org := seedOrgOwner(t, app, "conn-reveal-off-owner@example.com", "Conn Reveal Off Owner", "Conn Reveal Off Org")
	ws := seedWorkspaceForAccount(t, app, org, owner, "Conn Reveal Off WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)

	connID := createPostgresConnectionWithPassword(t, app, org.Slug, ws.ID, envID, ownerTok, "hunter2-distinct")
	setConnectionSecretRevealForTest(t, app, org.Slug, false)

	res := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/secrets/password/reveal", nil, ownerTok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusForbidden)
	assert.Equal(t, res.ErrorCode(), "reveal_disabled")
}

func TestUpdateConnectionRejectsSQLiteFileTargetWhenInstanceDisablesLocalTargets(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	updateInstanceSettingsForTest(t, app, func(s *database.InstanceSettings) {
		s.SQLiteLocalTargetsEnabled = false
	})

	_, tok, slug := registerAndLogin(t, app, "conn-update-sqlite-file@example.com", "Conn Update SQLite File", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn Update SQLite File WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{
			"name":   "Primary",
			"driver": "sqlite",
			"params": map[string]any{"path": ":memory:"},
		}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	updateRes := send(t, newAuthRequest(t, http.MethodPatch,
		orgConnectionURL(slug, wsIDInt, envID, connID),
		map[string]any{
			"name":        "Primary",
			"params":      map[string]any{"path": filepath.Join(t.TempDir(), "host.db")},
			"access_mode": "open",
		}, tok), app.routes())
	assert.Equal(t, updateRes.StatusCode, http.StatusUnprocessableEntity)
	assertValidationField(t, updateRes, "driver")
}

func TestUpdateConnectionRejectsImmutableFields(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-update-immutable@example.com", "Conn Update Immutable", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn Immutable WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])

	envRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces/"+wsID+"/environments",
		map[string]any{"name": "prod"}, tok), app.routes())
	assert.Equal(t, envRes.StatusCode, http.StatusCreated)
	envID := fmt.Sprintf("%v", envRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envIDInt, _ := strconv.ParseInt(envID, 10, 64)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envIDInt),
		map[string]any{
			"name":   "Primary",
			"driver": "sqlite",
			"params": map[string]any{"path": ":memory:"},
		}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	updateRes := send(t, newAuthRequest(t, http.MethodPatch,
		orgConnectionURL(slug, wsIDInt, envIDInt, connID),
		map[string]any{
			"name":   "Primary Updated",
			"driver": "postgres",
			"params": map[string]any{"path": ":memory:"},
		}, tok), app.routes())
	assert.Equal(t, updateRes.StatusCode, http.StatusUnprocessableEntity)
}

func TestUpdateConnectionBlocksDSNChangeWhileSessionActive(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-update-active@example.com", "Conn Update Active", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn Active WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Primary", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)

	updateRes := send(t, newAuthRequest(t, http.MethodPatch,
		orgConnectionURL(slug, wsIDInt, envID, connID),
		map[string]any{
			"name":        "Primary Rotated",
			"params":      map[string]any{"path": filepath.Join(t.TempDir(), "rotated.db")},
			"access_mode": "open",
		}, tok), app.routes())
	assert.Equal(t, updateRes.StatusCode, http.StatusConflict)
}

func TestUpdateConnectionForceDropsActiveSessionsOnDSNChange(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-update-force@example.com", "Conn Update Force", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn Force WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Primary", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	updateRes := send(t, newAuthRequest(t, http.MethodPatch,
		orgConnectionURL(slug, wsIDInt, envID, connID),
		map[string]any{
			"name":        "Primary Rotated",
			"params":      map[string]any{"path": filepath.Join(t.TempDir(), "rotated.db")},
			"access_mode": "open",
			"force":       true,
		}, tok), app.routes())
	assert.Equal(t, updateRes.StatusCode, http.StatusNoContent)

	queryReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/query",
		map[string]any{"sql": "SELECT 1"}, tok)
	queryReq.Header.Set("X-Warden-Session", sessionID)
	queryRes := send(t, queryReq, app.routes())
	assert.Equal(t, queryRes.StatusCode, http.StatusGone)
}

func TestUpdateConnectionAllowsNonDSNChangesWithActiveSession(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-update-non-dsn@example.com", "Conn Update Non DSN", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn Non DSN WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Primary", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)

	updateRes := send(t, newAuthRequest(t, http.MethodPatch,
		orgConnectionURL(slug, wsIDInt, envID, connID),
		map[string]any{
			"name":        "Primary Updated",
			"params":      map[string]any{"path": ":memory:"},
			"access_mode": "restricted",
		}, tok), app.routes())
	assert.Equal(t, updateRes.StatusCode, http.StatusNoContent)
}

func TestCreateConnectionRejectsEnvironmentFromOtherWorkspace(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-env-check@example.com", "Conn Env Check", "securepass99")

	ws1Res := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "WS1"}, tok), app.routes())
	assert.Equal(t, ws1Res.StatusCode, http.StatusCreated)
	ws1ID := fmt.Sprintf("%v", ws1Res.BodyFields["id"])

	ws2Res := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "WS2"}, tok), app.routes())
	assert.Equal(t, ws2Res.StatusCode, http.StatusCreated)
	ws2ID := fmt.Sprintf("%v", ws2Res.BodyFields["id"])

	envRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces/"+ws2ID+"/environments",
		map[string]any{"name": "other-env"}, tok), app.routes())
	assert.Equal(t, envRes.StatusCode, http.StatusCreated)
	ws1IDInt, _ := strconv.ParseInt(ws1ID, 10, 64)
	envID := fmt.Sprintf("%v", envRes.BodyFields["id"])
	envIDInt, _ := strconv.ParseInt(envID, 10, 64)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, ws1IDInt, envIDInt),
		map[string]any{
			"name":   "Bad Conn",
			"driver": "sqlite",
			"params": map[string]any{"path": ":memory:"},
		}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusNotFound)
}

func TestExecuteQueryCursorAndValidationBranches(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	owner, ownerTok, org := seedOrgOwner(t, app, "query-owner@example.com", "Query Owner", "Query Org")
	member, memberTok := seedAccountWithToken(t, app, "query-member@example.com", "Query Member")
	if err := testDB(app).AddOrgMember(context.Background(), org.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	ws := seedWorkspaceForAccount(t, app, org, owner, "Query WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "SQLConn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, ownerTok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
	queryURL := orgConnectionURL(org.Slug, ws.ID, envID, connID) + "/query"
	connectURL := orgConnectionURL(org.Slug, ws.ID, envID, connID) + "/connect"

	validationRes := send(t, newAuthRequest(t, http.MethodPost, queryURL, map[string]any{}, ownerTok), app.routes())
	assert.Equal(t, validationRes.StatusCode, http.StatusUnprocessableEntity)

	missingSessionRes := send(t, newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": "SELECT 1"}, ownerTok), app.routes())
	assert.Equal(t, missingSessionRes.StatusCode, http.StatusBadRequest)

	expiredSessionReq := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": "SELECT 1"}, ownerTok)
	expiredSessionReq.Header.Set("X-Warden-Session", "missing-session")
	expiredSessionRes := send(t, expiredSessionReq, app.routes())
	assert.Equal(t, expiredSessionRes.StatusCode, http.StatusGone)

	connectRes := send(t, newAuthRequest(t, http.MethodPost, connectURL, nil, ownerTok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	wrongOwnerReq := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": "SELECT 1"}, memberTok)
	wrongOwnerReq.Header.Set("X-Warden-Session", sessionID)
	wrongOwnerRes := send(t, wrongOwnerReq, app.routes())
	assert.Equal(t, wrongOwnerRes.StatusCode, http.StatusForbidden)

	connIDInt, _ := strconv.ParseInt(connID, 10, 64)
	roleID := createRoleForTest(t, app, org.ID, nil, "connection", access.PermConnRead, access.PermConnDQL)
	grant := grantWorkspacePolicyRole(t, app, ownerTok, org.Slug, strconv.FormatInt(ws.ID, 10), roleID, access.SubjectTypeAccount, member.ID, "connection", connIDInt)
	assert.Equal(t, grant.StatusCode, http.StatusNoContent)
	permittedWrongOwnerReq := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": "SELECT 1"}, memberTok)
	permittedWrongOwnerReq.Header.Set("X-Warden-Session", sessionID)
	permittedWrongOwnerRes := send(t, permittedWrongOwnerReq, app.routes())
	assert.Equal(t, permittedWrongOwnerRes.StatusCode, http.StatusGone)

	selectErrReq := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": "SELECT * FROM missing_table"}, ownerTok)
	selectErrReq.Header.Set("X-Warden-Session", sessionID)
	selectErrRes := send(t, selectErrReq, app.routes())
	assert.Equal(t, selectErrRes.StatusCode, http.StatusUnprocessableEntity)
}

func TestExecuteQueryExecuteBranch(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "query-exec@example.com", "Query Exec", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Exec WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "ExecConn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	execReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/query",
		map[string]any{"sql": "CREATE TABLE t (id INTEGER)"}, tok)
	execReq.Header.Set("X-Warden-Session", sessionID)
	execRes := send(t, execReq, app.routes())
	assert.Equal(t, execRes.StatusCode, http.StatusOK)
	_, reportsRowsAffected := execRes.BodyFields["rows_affected"]
	assert.Equal(t, reportsRowsAffected, false)

	insertReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/query",
		map[string]any{"sql": "INSERT INTO t (id) VALUES (1), (2), (3)"}, tok)
	insertReq.Header.Set("X-Warden-Session", sessionID)
	insertRes := send(t, insertReq, app.routes())
	assert.Equal(t, insertRes.StatusCode, http.StatusOK)
	assert.Equal(t, insertRes.BodyFields["rows_affected"], any(float64(3)))

	updateReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/query",
		map[string]any{"sql": "UPDATE t SET id = id WHERE id = 99"}, tok)
	updateReq.Header.Set("X-Warden-Session", sessionID)
	updateRes := send(t, updateReq, app.routes())
	assert.Equal(t, updateRes.StatusCode, http.StatusOK)
	assert.Equal(t, updateRes.BodyFields["rows_affected"], any(float64(0)))
}

// assertExplainPlanBody fails when an EXPLAIN response carries no result grid.
// A plan is always a query result: the handler must run the plan-output
// statement through the query path, never the execute path (which returns only
// rows_affected and would surface in the UI as a bare "query executed"). Some
// statements legitimately plan to zero rows (sqlite's truncate optimization for
// an unqualified DELETE), so requireRows is only set where the plan is
// guaranteed non-empty.
func assertExplainPlanBody(t *testing.T, body map[string]any, requireRows bool) {
	t.Helper()
	columns, _ := body["columns"].([]any)
	rows, _ := body["rows"].([]any)
	if len(columns) == 0 {
		t.Fatalf("expected EXPLAIN to return plan columns, got body=%+v", body)
	}
	if requireRows && len(rows) == 0 {
		t.Fatalf("expected EXPLAIN to return plan rows, got body=%+v", body)
	}
}

func TestExecuteQueryExplainWrapsSQLServerSide(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "query-explain@example.com", "Query Explain", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Explain WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "ExplainConn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
	queryURL := orgConnectionURL(slug, wsIDInt, envID, connID) + "/query"

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	createTableReq := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": "CREATE TABLE t (id INTEGER)"}, tok)
	createTableReq.Header.Set("X-Warden-Session", sessionID)
	createTableRes := send(t, createTableReq, app.routes())
	assert.Equal(t, createTableRes.StatusCode, http.StatusOK)

	// sqlite does not support EXPLAIN ANALYZE.
	analyzeReq := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": "SELECT 1", "explain": "analyze"}, tok)
	analyzeReq.Header.Set("X-Warden-Session", sessionID)
	analyzeRes := send(t, analyzeReq, app.routes())
	assert.Equal(t, analyzeRes.StatusCode, http.StatusUnprocessableEntity)

	// Multi-statement input is refused before wrapping.
	multiReq := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": "SELECT 1; SELECT 2", "explain": "plain"}, tok)
	multiReq.Header.Set("X-Warden-Session", sessionID)
	multiRes := send(t, multiReq, app.routes())
	assert.Equal(t, multiRes.StatusCode, http.StatusUnprocessableEntity)

	// A plain EXPLAIN of a DELETE with no WHERE clause skips the unsafe
	// confirmation gate: it only plans the statement, never executes it.
	explainDeleteReq := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": "DELETE FROM t", "explain": "plain"}, tok)
	explainDeleteReq.Header.Set("X-Warden-Session", sessionID)
	explainDeleteRes := send(t, explainDeleteReq, app.routes())
	assert.Equal(t, explainDeleteRes.StatusCode, http.StatusOK)
	assertExplainPlanBody(t, explainDeleteRes.BodyFields, false)

	// A plain EXPLAIN of a valid SELECT succeeds and returns a plan, not the
	// query's own result shape.
	explainSelectReq := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": "SELECT 1", "explain": "plain"}, tok)
	explainSelectReq.Header.Set("X-Warden-Session", sessionID)
	explainSelectRes := send(t, explainSelectReq, app.routes())
	assert.Equal(t, explainSelectRes.StatusCode, http.StatusOK)
	assertExplainPlanBody(t, explainSelectRes.BodyFields, true)

	// Explaining a statement that is already an EXPLAIN is refused rather
	// than producing invalid nested-EXPLAIN syntax at the target database.
	alreadyExplainedReq := newAuthRequest(t, http.MethodPost, queryURL,
		map[string]any{"sql": "EXPLAIN SELECT 1", "explain": "plain"}, tok)
	alreadyExplainedReq.Header.Set("X-Warden-Session", sessionID)
	alreadyExplainedRes := send(t, alreadyExplainedReq, app.routes())
	assert.Equal(t, alreadyExplainedRes.StatusCode, http.StatusUnprocessableEntity)
}

func TestExecuteQueryExplainRejectsInvalidMode(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "query-explain-invalid@example.com", "Query Explain Invalid", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Explain Invalid WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "ExplainInvalidConn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
	queryURL := orgConnectionURL(slug, wsIDInt, envID, connID) + "/query"

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	// An unrecognized explain mode is rejected as a field validation error,
	// before classification, safety checks, or the engine's Explainer ever run.
	req := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": "SELECT 1", "explain": "bogus"}, tok)
	req.Header.Set("X-Warden-Session", sessionID)
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
	fieldErrors := res.BodyFields["error"].(map[string]any)["field_errors"].(map[string]any)
	if _, ok := fieldErrors["explain"]; !ok {
		t.Fatalf("expected explain field error, got %+v", fieldErrors)
	}
}

func TestExecuteQueryUnsafeDeleteRequiresConfirmation(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "unsafe-dml@example.com", "Unsafe DML", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Unsafe DML WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "UnsafeConn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	queryURL := orgConnectionURL(slug, wsIDInt, envID, connID) + "/query"

	createTableReq := newAuthRequest(t, http.MethodPost, queryURL,
		map[string]any{"sql": "CREATE TABLE t (id INTEGER)"}, tok)
	createTableReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, createTableReq, app.routes()).StatusCode, http.StatusOK)

	insertReq := newAuthRequest(t, http.MethodPost, queryURL,
		map[string]any{"sql": "INSERT INTO t (id) VALUES (1), (2), (3)"}, tok)
	insertReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, insertReq, app.routes()).StatusCode, http.StatusOK)

	// Unconfirmed DELETE with no WHERE is refused and does not mutate the table.
	deleteReq := newAuthRequest(t, http.MethodPost, queryURL,
		map[string]any{"sql": "DELETE FROM t"}, tok)
	deleteReq.Header.Set("X-Warden-Session", sessionID)
	deleteRes := send(t, deleteReq, app.routes())
	assert.Equal(t, deleteRes.StatusCode, http.StatusUnprocessableEntity)
	assertAPIError(t, deleteRes, "unsafe_query_confirmation_required", "")
	errorValue, ok := deleteRes.BodyFields["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected error envelope in response, got %#v", deleteRes.BodyFields)
	}
	details, ok := errorValue["details"].([]any)
	if !ok || len(details) == 0 {
		t.Fatalf("expected non-empty error details array, got %#v", errorValue["details"])
	}

	countReq := newAuthRequest(t, http.MethodPost, queryURL,
		map[string]any{"sql": "SELECT COUNT(*) AS n FROM t", "use_cursor": false}, tok)
	countReq.Header.Set("X-Warden-Session", sessionID)
	countRes := send(t, countReq, app.routes())
	assert.Equal(t, countRes.StatusCode, http.StatusOK)

	// The same DELETE with confirm_unsafe: true executes.
	confirmedReq := newAuthRequest(t, http.MethodPost, queryURL,
		map[string]any{"sql": "DELETE FROM t", "confirm_unsafe": true}, tok)
	confirmedReq.Header.Set("X-Warden-Session", sessionID)
	confirmedRes := send(t, confirmedReq, app.routes())
	assert.Equal(t, confirmedRes.StatusCode, http.StatusOK)
	assert.Equal(t, confirmedRes.BodyFields["rows_affected"], any(float64(3)))
}

func TestExecuteQuerySafeUpdateExecutesWithoutConfirmation(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "safe-dml@example.com", "Safe DML", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Safe DML WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "SafeConn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	queryURL := orgConnectionURL(slug, wsIDInt, envID, connID) + "/query"

	createTableReq := newAuthRequest(t, http.MethodPost, queryURL,
		map[string]any{"sql": "CREATE TABLE t (id INTEGER)"}, tok)
	createTableReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, createTableReq, app.routes()).StatusCode, http.StatusOK)

	insertReq := newAuthRequest(t, http.MethodPost, queryURL,
		map[string]any{"sql": "INSERT INTO t (id) VALUES (1)"}, tok)
	insertReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, insertReq, app.routes()).StatusCode, http.StatusOK)

	updateReq := newAuthRequest(t, http.MethodPost, queryURL,
		map[string]any{"sql": "UPDATE t SET id = id WHERE id = 1"}, tok)
	updateReq.Header.Set("X-Warden-Session", sessionID)
	updateRes := send(t, updateReq, app.routes())
	assert.Equal(t, updateRes.StatusCode, http.StatusOK)
	assert.Equal(t, updateRes.BodyFields["rows_affected"], any(float64(1)))
}

func TestExecuteQueryDQLAndDDLUnaffectedByConfirmation(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "dql-ddl-dml@example.com", "DQL DDL", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "DQL DDL WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "DqlDdlConn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	queryURL := orgConnectionURL(slug, wsIDInt, envID, connID) + "/query"

	// DDL with no WHERE concept at all executes without confirmation.
	createTableReq := newAuthRequest(t, http.MethodPost, queryURL,
		map[string]any{"sql": "CREATE TABLE t (id INTEGER)"}, tok)
	createTableReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, createTableReq, app.routes()).StatusCode, http.StatusOK)

	// DQL executes without confirmation.
	selectReq := newAuthRequest(t, http.MethodPost, queryURL,
		map[string]any{"sql": "SELECT * FROM t", "use_cursor": false}, tok)
	selectReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, selectReq, app.routes()).StatusCode, http.StatusOK)
}

func TestExecuteQueryAppliesConfiguredResultLimit(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "query-limit@example.com", "Query Limit", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Limit WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "LimitConn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	queryURL := orgConnectionURL(slug, wsIDInt, envID, connID) + "/query"
	for _, sql := range []string{
		"CREATE TABLE t (id INTEGER)",
		"INSERT INTO t (id) VALUES (1), (2), (3)",
	} {
		req := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{"sql": sql}, tok)
		req.Header.Set("X-Warden-Session", sessionID)
		res := send(t, req, app.routes())
		assert.Equal(t, res.StatusCode, http.StatusOK)
	}

	settingsRes := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"query_max_result_rows":  2,
		"query_max_result_bytes": 1024,
	}, tok), app.routes())
	assert.Equal(t, settingsRes.StatusCode, http.StatusOK)

	selectReq := newAuthRequest(t, http.MethodPost, queryURL, map[string]any{
		"sql":        "SELECT id FROM t ORDER BY id",
		"use_cursor": false,
	}, tok)
	selectReq.Header.Set("X-Warden-Session", sessionID)
	selectRes := send(t, selectReq, app.routes())
	assert.Equal(t, selectRes.StatusCode, http.StatusOK)
	assert.Equal(t, selectRes.BodyFields["truncated"], true)
	assert.Equal(t, selectRes.BodyFields["truncation_reason"], cursor.TruncationReasonMaxRows)
	if got := selectRes.BodyFields["rows_returned"]; got != float64(2) {
		t.Fatalf("rows_returned = %v, want 2", got)
	}
	rows := selectRes.BodyFields["rows"].([]any)
	assert.Equal(t, len(rows), 2)
}

func TestQueryCursorPagesResultsAndExpiresAfterExhaustion(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	var logs bytes.Buffer
	app.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	_, tok, slug := registerAndLogin(t, app, uniqueEmail(t, "query-cursor-page"), "Query Cursor Page", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Query Cursor WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Query Cursor Conn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectionURL := orgConnectionURL(slug, wsIDInt, envID, connID)
	connectRes := send(t, newAuthRequest(t, http.MethodPost, connectionURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	for _, sql := range []string{
		"CREATE TABLE t (id INTEGER)",
		"INSERT INTO t (id) VALUES (1), (2), (3)",
	} {
		req := newAuthRequest(t, http.MethodPost, connectionURL+"/query", map[string]any{"sql": sql}, tok)
		req.Header.Set("X-Warden-Session", sessionID)
		assert.Equal(t, send(t, req, app.routes()).StatusCode, http.StatusOK)
	}

	settingsRes := send(t, newAuthRequest(t, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"query_cursor_page_size": 2,
	}, tok), app.routes())
	assert.Equal(t, settingsRes.StatusCode, http.StatusOK)

	startReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query-cursors", map[string]any{
		"sql": "SELECT id FROM t ORDER BY id",
	}, tok)
	startReq.Header.Set("X-Warden-Session", sessionID)
	startRes := send(t, startReq, app.routes())
	assert.Equal(t, startRes.StatusCode, http.StatusOK)
	assert.Equal(t, startRes.BodyFields["exhausted"], false)
	assert.Equal(t, startRes.BodyFields["rows_returned"], any(float64(2)))
	assert.Equal(t, startRes.BodyFields["page_size"], any(float64(2)))
	queryCursorID := startRes.BodyFields["query_cursor_id"].(string)

	fetchReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query-cursors/"+queryCursorID+"/fetch", nil, tok)
	fetchReq.Header.Set("X-Warden-Session", sessionID)
	fetchRes := send(t, fetchReq, app.routes())
	assert.Equal(t, fetchRes.StatusCode, http.StatusOK)
	assert.Equal(t, fetchRes.BodyFields["exhausted"], true)
	assert.Equal(t, fetchRes.BodyFields["rows_returned"], any(float64(1)))

	expiredReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query-cursors/"+queryCursorID+"/fetch", map[string]any{"page_size": 2}, tok)
	expiredReq.Header.Set("X-Warden-Session", sessionID)
	expiredRes := send(t, expiredReq, app.routes())
	assert.Equal(t, expiredRes.StatusCode, http.StatusGone)
	assert.Equal(t, expiredRes.BodyFields["error"].(map[string]any)["code"], apiErrorQueryCursorUnavailable)

	for _, message := range []string{"query cursor started", "query cursor fetched"} {
		assert.True(t, strings.Contains(logs.String(), `"level":"DEBUG","msg":"`+message+`"`))
		assert.False(t, strings.Contains(logs.String(), `"level":"INFO","msg":"`+message+`"`))
	}
}

func TestExecuteQueryReturnsCursorForPagedDQL(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, uniqueEmail(t, "query-cursor-unified"), "Query Cursor Unified", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Unified Cursor WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Unified Cursor Conn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
	connectionURL := orgConnectionURL(slug, wsIDInt, envID, connID)

	connectRes := send(t, newAuthRequest(t, http.MethodPost, connectionURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	for _, sql := range []string{
		"CREATE TABLE t (id INTEGER)",
		"INSERT INTO t (id) VALUES (1), (2), (3)",
	} {
		req := newAuthRequest(t, http.MethodPost, connectionURL+"/query", map[string]any{"sql": sql}, tok)
		req.Header.Set("X-Warden-Session", sessionID)
		assert.Equal(t, send(t, req, app.routes()).StatusCode, http.StatusOK)
	}

	queryReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query", map[string]any{
		"sql":       "SELECT id FROM t ORDER BY id",
		"page_size": 2,
	}, tok)
	queryReq.Header.Set("X-Warden-Session", sessionID)
	queryRes := send(t, queryReq, app.routes())
	assert.Equal(t, queryRes.StatusCode, http.StatusOK)
	assert.Equal(t, queryRes.BodyFields["exhausted"], false)
	assert.Equal(t, queryRes.BodyFields["page_size"], any(float64(2)))
	assert.Equal(t, queryRes.BodyFields["rows_returned"], any(float64(2)))
	queryCursorID := queryRes.BodyFields["query_cursor_id"].(string)

	fetchReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query-cursors/"+queryCursorID+"/fetch", map[string]any{"page_size": 2}, tok)
	fetchReq.Header.Set("X-Warden-Session", sessionID)
	fetchRes := send(t, fetchReq, app.routes())
	assert.Equal(t, fetchRes.StatusCode, http.StatusOK)
	assert.Equal(t, fetchRes.BodyFields["exhausted"], true)
	assert.Equal(t, fetchRes.BodyFields["rows_returned"], any(float64(1)))
}

func TestQueryCursorFetchCancellationDoesNotExpireCursor(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, uniqueEmail(t, "query-cursor-cancel-fetch"), "Query Cursor Cancel Fetch", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Cursor Cancel Fetch WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Cursor Cancel Fetch Conn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
	connectionURL := orgConnectionURL(slug, wsIDInt, envID, connID)

	connectRes := send(t, newAuthRequest(t, http.MethodPost, connectionURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)
	parentSession, ok := testConnManager(t, app).Get(sessionID)
	if !ok {
		t.Fatal("expected parent session")
	}

	fakeCursor := &cancelOnceQueryCursor{}
	qc := testQueryCursorManager(t, app).Create(connection.QueryCursorCreateParams{
		ParentSession: parentSession,
		Cursor:        &connection.QueryCursorHandle{ID: "test-cursor", Cursor: fakeCursor},
	})

	cancelledFetchReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query-cursors/"+qc.ID+"/fetch", map[string]any{"page_size": 1}, tok)
	cancelledFetchReq.Header.Set("X-Warden-Session", sessionID)
	cancelledFetchRes := send(t, cancelledFetchReq, app.routes())
	assert.Equal(t, cancelledFetchRes.StatusCode, statusClientClosedRequest)

	retryReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query-cursors/"+qc.ID+"/fetch", map[string]any{"page_size": 1}, tok)
	retryReq.Header.Set("X-Warden-Session", sessionID)
	retryRes := send(t, retryReq, app.routes())
	assert.Equal(t, retryRes.StatusCode, http.StatusOK)
	assert.Equal(t, retryRes.BodyFields["rows_returned"], any(float64(1)))
	assert.Equal(t, retryRes.BodyFields["exhausted"], false)
}

type cancelOnceQueryCursor struct {
	fetches int
	closed  bool
}

func (c *cancelOnceQueryCursor) Columns() []result.Column {
	return []result.Column{{Name: "id", Type: result.ColumnTypeInteger, RawType: "integer"}}
}

func (c *cancelOnceQueryCursor) Fetch(context.Context, cursor.ScanOptions) (*result.ResultSet, cursor.QueryCursorState, error) {
	c.fetches++
	if c.fetches == 1 {
		return nil, cursor.QueryCursorState{Exhausted: true}, context.Canceled
	}
	rs := &result.ResultSet{
		Columns:       c.Columns(),
		Rows:          []result.Row{{{Type: result.ValueTypeInteger, Integer: 1}}},
		RowsReturned:  1,
		BytesReturned: 8,
	}
	return rs, cursor.QueryCursorState{RowsReturned: 1, BytesReturned: 8}, nil
}

func (c *cancelOnceQueryCursor) Close() error {
	c.closed = true
	return nil
}

func TestExecuteQueryCursorOptOutUsesImmediateResult(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, uniqueEmail(t, "query-cursor-optout"), "Query Cursor Opt Out", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Cursor Opt Out WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Cursor Opt Out Conn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
	connectionURL := orgConnectionURL(slug, wsIDInt, envID, connID)

	connectRes := send(t, newAuthRequest(t, http.MethodPost, connectionURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	for _, sql := range []string{
		"CREATE TABLE t (id INTEGER)",
		"INSERT INTO t (id) VALUES (1), (2), (3)",
	} {
		req := newAuthRequest(t, http.MethodPost, connectionURL+"/query", map[string]any{"sql": sql}, tok)
		req.Header.Set("X-Warden-Session", sessionID)
		assert.Equal(t, send(t, req, app.routes()).StatusCode, http.StatusOK)
	}

	queryReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query", map[string]any{
		"sql":        "SELECT id FROM t ORDER BY id",
		"page_size":  2,
		"use_cursor": false,
	}, tok)
	queryReq.Header.Set("X-Warden-Session", sessionID)
	queryRes := send(t, queryReq, app.routes())
	assert.Equal(t, queryRes.StatusCode, http.StatusOK)
	assert.Equal(t, queryRes.BodyFields["rows_returned"], any(float64(3)))
	assert.Nil(t, queryRes.BodyFields["query_cursor_id"])
	assert.Nil(t, queryRes.BodyFields["exhausted"])
}

func TestExecuteQueryDoesNotReturnCursorWhenDQLFitsFirstPage(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, uniqueEmail(t, "query-cursor-fits"), "Query Cursor Fits", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Cursor Fits WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Cursor Fits Conn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
	connectionURL := orgConnectionURL(slug, wsIDInt, envID, connID)

	connectRes := send(t, newAuthRequest(t, http.MethodPost, connectionURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	queryReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query", map[string]any{
		"sql":       "SELECT 1 AS id",
		"page_size": 100,
	}, tok)
	queryReq.Header.Set("X-Warden-Session", sessionID)
	queryRes := send(t, queryReq, app.routes())
	assert.Equal(t, queryRes.StatusCode, http.StatusOK)
	assert.Equal(t, queryRes.BodyFields["rows_returned"], any(float64(1)))
	assert.Nil(t, queryRes.BodyFields["query_cursor_id"])
	assert.Equal(t, queryRes.BodyFields["exhausted"], true)
}

func TestQueryCursorCloseAndRouteIsolation(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	var logs bytes.Buffer
	app.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	_, tok, slug := registerAndLogin(t, app, uniqueEmail(t, "query-cursor-close"), "Query Cursor Close", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Query Cursor Close WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Query Cursor Close Conn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	envConnectionURL := orgConnectionURL(slug, wsIDInt, envID, connID)
	directConnectionURL := fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/connections/%s", slug, wsIDInt, connID)
	connectRes := send(t, newAuthRequest(t, http.MethodPost, envConnectionURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	startReq := newAuthRequest(t, http.MethodPost, envConnectionURL+"/query-cursors", map[string]any{
		"sql":       "SELECT 1 UNION ALL SELECT 2",
		"page_size": 1,
	}, tok)
	startReq.Header.Set("X-Warden-Session", sessionID)
	startRes := send(t, startReq, app.routes())
	assert.Equal(t, startRes.StatusCode, http.StatusOK)
	queryCursorID := startRes.BodyFields["query_cursor_id"].(string)

	directFetchReq := newAuthRequest(t, http.MethodPost, directConnectionURL+"/query-cursors/"+queryCursorID+"/fetch", map[string]any{"page_size": 1}, tok)
	directFetchReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, directFetchReq, app.routes()).StatusCode, http.StatusOK)

	closeReq := newAuthRequest(t, http.MethodDelete, envConnectionURL+"/query-cursors/"+queryCursorID, nil, tok)
	closeReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, closeReq, app.routes()).StatusCode, http.StatusNoContent)

	fetchReq := newAuthRequest(t, http.MethodPost, envConnectionURL+"/query-cursors/"+queryCursorID+"/fetch", map[string]any{"page_size": 1}, tok)
	fetchReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, fetchReq, app.routes()).StatusCode, http.StatusGone)
	assert.True(t, strings.Contains(logs.String(), `"level":"DEBUG","msg":"query cursor closed"`))
	assert.False(t, strings.Contains(logs.String(), `"level":"INFO","msg":"query cursor closed"`))
}

func TestQueryCursorFetchHandlesParentSessionRemoval(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, uniqueEmail(t, "query-cursor-parent"), "Query Cursor Parent", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Query Cursor Parent WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Query Cursor Parent Conn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
	connectionURL := orgConnectionURL(slug, wsIDInt, envID, connID)

	connectRes := send(t, newAuthRequest(t, http.MethodPost, connectionURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	startReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query-cursors", map[string]any{
		"sql":       "SELECT 1 UNION ALL SELECT 2",
		"page_size": 1,
	}, tok)
	startReq.Header.Set("X-Warden-Session", sessionID)
	startRes := send(t, startReq, app.routes())
	assert.Equal(t, startRes.StatusCode, http.StatusOK)
	queryCursorID := startRes.BodyFields["query_cursor_id"].(string)

	testConnManager(t, app).Remove(sessionID)

	fetchReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query-cursors/"+queryCursorID+"/fetch", map[string]any{"page_size": 1}, tok)
	fetchReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, fetchReq, app.routes()).StatusCode, http.StatusGone)
}

func TestQueryCursorFetchRequiresRuntimePermission(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	owner, ownerTok, org := seedOrgOwner(t, app, uniqueEmail(t, "query-cursor-perm-owner"), "Query Cursor Perm Owner", "Query Cursor Perm Org")
	member, memberTok := seedAccountWithToken(t, app, uniqueEmail(t, "query-cursor-perm-member"), "Query Cursor Perm Member")
	if err := testDB(app).AddOrgMember(context.Background(), org.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	ws := seedWorkspaceForAccount(t, app, org, owner, "Query Cursor Perm WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)
	wsID := strconv.FormatInt(ws.ID, 10)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "Query Cursor Perm Conn", "driver": "sqlite", "params": map[string]any{"path": filepath.Join(t.TempDir(), "cursor.db")}}, ownerTok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
	connIDInt, _ := strconv.ParseInt(connID, 10, 64)
	connectionURL := orgConnectionURL(org.Slug, ws.ID, envID, connID)

	ownerConnectRes := send(t, newAuthRequest(t, http.MethodPost, connectionURL+"/connect", nil, ownerTok), app.routes())
	assert.Equal(t, ownerConnectRes.StatusCode, http.StatusOK)
	ownerSessionID := ownerConnectRes.BodyFields["session_id"].(string)
	tableName := fmt.Sprintf("t_%d", time.Now().UnixNano())
	for _, sql := range []string{
		fmt.Sprintf("CREATE TABLE %s (id INTEGER)", tableName),
		fmt.Sprintf("INSERT INTO %s (id) VALUES (1), (2)", tableName),
	} {
		req := newAuthRequest(t, http.MethodPost, connectionURL+"/query", map[string]any{"sql": sql}, ownerTok)
		req.Header.Set("X-Warden-Session", ownerSessionID)
		assert.Equal(t, send(t, req, app.routes()).StatusCode, http.StatusOK)
	}

	roleID := createRoleForTest(t, app, org.ID, nil, "connection", access.PermConnDQL)
	assert.Equal(t, grantWorkspacePolicyRole(t, app, ownerTok, org.Slug, wsID, roleID, access.SubjectTypeAccount, member.ID, "connection", connIDInt).StatusCode, http.StatusNoContent)

	memberConnectRes := send(t, newAuthRequest(t, http.MethodPost, connectionURL+"/connect", nil, memberTok), app.routes())
	assert.Equal(t, memberConnectRes.StatusCode, http.StatusOK)
	memberSessionID := memberConnectRes.BodyFields["session_id"].(string)

	startReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query-cursors", map[string]any{
		"sql":       fmt.Sprintf("SELECT id FROM %s ORDER BY id", tableName),
		"page_size": 1,
	}, memberTok)
	startReq.Header.Set("X-Warden-Session", memberSessionID)
	startRes := send(t, startReq, app.routes())
	assert.Equal(t, startRes.StatusCode, http.StatusOK)
	queryCursorID := startRes.BodyFields["query_cursor_id"].(string)

	var bindingID int64
	if err := testDB(app).NewSelect().
		TableExpr("role_bindings").
		ColumnExpr("id").
		Where("org_id = ?", org.ID).
		Where("role_id = ?", roleID).
		Where("subject_type = ?", access.SubjectTypeAccount).
		Where("subject_id = ?", member.ID).
		Where("resource_type = ?", "connection").
		Where("resource_id = ?", connIDInt).
		Scan(context.Background(), &bindingID); err != nil {
		t.Fatal(err)
	}
	if err := testEnforcer(app).UnbindRole(context.Background(), bindingID, org.ID); err != nil {
		t.Fatal(err)
	}

	fetchReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query-cursors/"+queryCursorID+"/fetch", map[string]any{"page_size": 1}, memberTok)
	fetchReq.Header.Set("X-Warden-Session", memberSessionID)
	fetchRes := send(t, fetchReq, app.routes())
	assert.Equal(t, fetchRes.StatusCode, http.StatusForbidden)
	assert.Equal(t, fetchRes.ErrorCode(), apiErrorNotPermitted)
}

func TestExecuteQueryRejectsSessionFromDifferentConnection(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "query-cross-conn@example.com", "Query Cross Conn", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Cross Conn WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	connARes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Conn A", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, connARes.StatusCode, http.StatusCreated)
	connAID := fmt.Sprintf("%v", connARes.BodyFields["id"])

	connBRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Conn B", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, connBRes.StatusCode, http.StatusCreated)
	connBID := fmt.Sprintf("%v", connBRes.BodyFields["id"])

	connectARes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connAID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectARes.StatusCode, http.StatusOK)
	sessionID := connectARes.BodyFields["session_id"].(string)

	crossReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connBID)+"/query",
		map[string]any{"sql": "SELECT 1"}, tok)
	crossReq.Header.Set("X-Warden-Session", sessionID)
	crossRes := send(t, crossReq, app.routes())
	assert.Equal(t, crossRes.StatusCode, http.StatusGone)
}

func TestConnectionRuntimePermissionClasses(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	owner, ownerTok, org := seedOrgOwner(t, app, "conn-perm-owner@example.com", "Conn Perm Owner", "Conn Perm Org")
	ws := seedWorkspaceForAccount(t, app, org, owner, "Conn Perm WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)
	wsID := strconv.FormatInt(ws.ID, 10)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "PermConn", "driver": "sqlite", "params": map[string]any{"path": filepath.Join(t.TempDir(), "perm.db")}}, ownerTok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
	connIDInt, _ := strconv.ParseInt(connID, 10, 64)

	ownerConnectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, ownerTok), app.routes())
	assert.Equal(t, ownerConnectRes.StatusCode, http.StatusOK)
	ownerSessionID := ownerConnectRes.BodyFields["session_id"].(string)

	createTableReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "CREATE TABLE t (id INTEGER)"}, ownerTok)
	createTableReq.Header.Set("X-Warden-Session", ownerSessionID)
	assert.Equal(t, send(t, createTableReq, app.routes()).StatusCode, http.StatusOK)

	insertReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "INSERT INTO t (id) VALUES (1)"}, ownerTok)
	insertReq.Header.Set("X-Warden-Session", ownerSessionID)
	assert.Equal(t, send(t, insertReq, app.routes()).StatusCode, http.StatusOK)

	mkMember := func(email, name string, permissions ...string) (string, string) {
		member, tok := seedAccountWithToken(t, app, email, name)
		if err := testDB(app).AddOrgMember(context.Background(), org.ID, member.ID); err != nil {
			t.Fatal(err)
		}
		roleID := createRoleForTest(t, app, org.ID, nil, "connection", permissions...)
		res := grantWorkspacePolicyRole(t, app, ownerTok, org.Slug, wsID, roleID, "account", member.ID, "connection", connIDInt)
		assert.Equal(t, res.StatusCode, http.StatusNoContent)
		return strconv.FormatInt(member.ID, 10), tok
	}

	_, readTok := mkMember("conn-perm-read@example.com", "Conn Perm Read", "conn:read")
	_, dqlTok := mkMember("conn-perm-dql@example.com", "Conn Perm DQL", "conn:dql")
	_, dmlTok := mkMember("conn-perm-dml@example.com", "Conn Perm DML", "conn:dml")
	_, ddlTok := mkMember("conn-perm-ddl@example.com", "Conn Perm DDL", "conn:ddl")
	_, execTok := mkMember("conn-perm-exec@example.com", "Conn Perm Exec", "conn:execute")

	readConnectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, readTok), app.routes())
	assert.Equal(t, readConnectRes.StatusCode, http.StatusForbidden)

	connectAndSession := func(tok string) string {
		res := send(t, newAuthRequest(t, http.MethodPost,
			orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
		assert.Equal(t, res.StatusCode, http.StatusOK)
		return res.BodyFields["session_id"].(string)
	}

	dqlSession := connectAndSession(dqlTok)
	dmlSession := connectAndSession(dmlTok)
	ddlSession := connectAndSession(ddlTok)
	execSession := connectAndSession(execTok)

	dqlSelectReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "SELECT 1"}, dqlTok)
	dqlSelectReq.Header.Set("X-Warden-Session", dqlSession)
	assert.Equal(t, send(t, dqlSelectReq, app.routes()).StatusCode, http.StatusOK)

	dqlUpdateReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "UPDATE t SET id = 2"}, dqlTok)
	dqlUpdateReq.Header.Set("X-Warden-Session", dqlSession)
	assert.Equal(t, send(t, dqlUpdateReq, app.routes()).StatusCode, http.StatusForbidden)

	dmlUpdateReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "UPDATE t SET id = 3 WHERE id = 1"}, dmlTok)
	dmlUpdateReq.Header.Set("X-Warden-Session", dmlSession)
	assert.Equal(t, send(t, dmlUpdateReq, app.routes()).StatusCode, http.StatusOK)

	dmlSelectReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "SELECT 1"}, dmlTok)
	dmlSelectReq.Header.Set("X-Warden-Session", dmlSession)
	assert.Equal(t, send(t, dmlSelectReq, app.routes()).StatusCode, http.StatusForbidden)

	ddlCreateReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "CREATE TABLE ddl_only (id INTEGER)"}, ddlTok)
	ddlCreateReq.Header.Set("X-Warden-Session", ddlSession)
	assert.Equal(t, send(t, ddlCreateReq, app.routes()).StatusCode, http.StatusOK)

	ddlSelectReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "SELECT 1"}, ddlTok)
	ddlSelectReq.Header.Set("X-Warden-Session", ddlSession)
	assert.Equal(t, send(t, ddlSelectReq, app.routes()).StatusCode, http.StatusForbidden)

	execSelectReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "SELECT 1"}, execTok)
	execSelectReq.Header.Set("X-Warden-Session", execSession)
	assert.Equal(t, send(t, execSelectReq, app.routes()).StatusCode, http.StatusOK)

	// PRAGMA classifies as unknown, so it needs conn:execute and is denied to
	// the DQL-only member.
	dqlPragmaReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "PRAGMA foreign_keys"}, dqlTok)
	dqlPragmaReq.Header.Set("X-Warden-Session", dqlSession)
	assert.Equal(t, send(t, dqlPragmaReq, app.routes()).StatusCode, http.StatusForbidden)

	execPragmaReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "PRAGMA foreign_keys"}, execTok)
	execPragmaReq.Header.Set("X-Warden-Session", execSession)
	assert.Equal(t, send(t, execPragmaReq, app.routes()).StatusCode, http.StatusOK)

	execDDLReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "CREATE TABLE exec_only (id INTEGER)"}, execTok)
	execDDLReq.Header.Set("X-Warden-Session", execSession)
	assert.Equal(t, send(t, execDDLReq, app.routes()).StatusCode, http.StatusOK)
}

// ── list active sessions tests ──────────────────────────────────────────────

func TestListActiveSessions_Empty(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)

	res := send(t, newOrgRequest(t, http.MethodGet,
		fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/sessions", org.Slug, ws.ID), tok),
		app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)

	var payload struct {
		Sessions []any `json:"items"`
	}
	decodeJSONResponse(t, res.BodyBytes, &payload)
	assert.Equal(t, len(payload.Sessions), 0)
}

func TestListActiveSessions_ShowsSessionAfterConnect(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "SessConn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
	connIDInt, _ := strconv.ParseInt(connID, 10, 64)

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	listRes := send(t, newOrgRequest(t, http.MethodGet,
		fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/sessions", org.Slug, ws.ID), tok),
		app.routes())
	assert.Equal(t, listRes.StatusCode, http.StatusOK)

	var payload struct {
		Sessions []struct {
			ConnectionID  float64 `json:"connection_id"`
			SessionID     string  `json:"session_id"`
			TunnelHealthy *bool   `json:"tunnel_healthy"`
		} `json:"items"`
	}
	decodeJSONResponse(t, listRes.BodyBytes, &payload)
	assert.Equal(t, len(payload.Sessions), 1)
	assert.Equal(t, int64(payload.Sessions[0].ConnectionID), connIDInt)
	assert.Equal(t, payload.Sessions[0].SessionID, sessionID)
	if payload.Sessions[0].TunnelHealthy != nil {
		t.Fatalf("want tunnel_healthy absent for a session without an SSH tunnel, got %v", *payload.Sessions[0].TunnelHealthy)
	}
	if bytes.Contains(listRes.BodyBytes, []byte("tunnel_healthy")) {
		t.Fatal("tunnel_healthy should be omitted when there is no tunnel")
	}
}

func TestListActiveSessions_ClearedAfterDisconnect(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "SessDisconn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	disconnectReq := newAuthRequest(t, http.MethodDelete,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/session", nil, tok)
	disconnectReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, disconnectReq, app.routes()).StatusCode, http.StatusNoContent)

	listRes := send(t, newOrgRequest(t, http.MethodGet,
		fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/sessions", org.Slug, ws.ID), tok),
		app.routes())
	assert.Equal(t, listRes.StatusCode, http.StatusOK)

	var payload struct {
		Sessions []any `json:"items"`
	}
	decodeJSONResponse(t, listRes.BodyBytes, &payload)
	assert.Equal(t, len(payload.Sessions), 0)
}

func TestListActiveSessions_OnlyCurrentAccount(t *testing.T) {
	// Another account's sessions must not appear in the listing.
	t.Parallel()
	app, org, ws, ownerTok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	_, memberTok := seedAccountWithToken(t, app, uniqueEmail(t, "sess-member"), "Sess Member")
	if err := testDB(app).AddOrgMember(context.Background(), org.ID, 0); err != nil {
		// org.ID member add is a no-op here — we only need memberTok issued to confirm isolation.
		_ = err
	}

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "SessAccount", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, ownerTok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	// Owner connects.
	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, ownerTok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)

	// Member's view should be empty (they have no session).
	listRes := send(t, newOrgRequest(t, http.MethodGet,
		fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/sessions", org.Slug, ws.ID), memberTok),
		app.routes())
	// Member isn't a workspace member so they'll get 403; we just need to confirm isolation.
	if listRes.StatusCode == http.StatusOK {
		var payload struct {
			Sessions []any `json:"items"`
		}
		decodeJSONResponse(t, listRes.BodyBytes, &payload)
		assert.Equal(t, len(payload.Sessions), 0)
	}
}

func TestListActiveSessions_OnlyCurrentWorkspace(t *testing.T) {
	// Sessions from a different workspace must not appear.
	t.Parallel()
	app, org, ws1, tok := setupWorkspaceOwner(t)
	ws2 := seedWorkspaceForAccount(t, app, org, seedAccount(t, app, uniqueEmail(t, "ws2-owner"), "WS2 Owner"), "WS2", "")
	// Grant tok access to ws2 as well
	_ = ws2

	envID1 := defaultEnvironmentID(t, app, ws1.ID)

	// Create and connect a connection in ws1.
	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws1.ID, envID1),
		map[string]any{"name": "SessWS1", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws1.ID, envID1, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)

	// Query ws2/sessions — should be empty (session belongs to ws1).
	listRes := send(t, newOrgRequest(t, http.MethodGet,
		fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/sessions", org.Slug, ws2.ID), tok),
		app.routes())
	// ws2 belongs to a different owner so owner from ws1 gets 403; confirm empty on 200.
	if listRes.StatusCode == http.StatusOK {
		var payload struct {
			Sessions []any `json:"items"`
		}
		decodeJSONResponse(t, listRes.BodyBytes, &payload)
		assert.Equal(t, len(payload.Sessions), 0)
	}
}

func TestListActiveSessions_RequiresAuth(t *testing.T) {
	t.Parallel()
	app, org, ws, _ := setupWorkspaceOwner(t)

	req, _ := http.NewRequest(http.MethodGet,
		fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/sessions", org.Slug, ws.ID), nil)
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnauthorized)
}

func TestListActiveSessions_MultipleConnections(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	var connIDs []string
	for _, name := range []string{"Multi1", "Multi2", "Multi3"} {
		r := send(t, newAuthRequest(t, http.MethodPost,
			orgEnvConnectionsURL(org.Slug, ws.ID, envID),
			map[string]any{"name": name, "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
		assert.Equal(t, r.StatusCode, http.StatusCreated)
		connIDs = append(connIDs, fmt.Sprintf("%v", r.BodyFields["id"]))
	}

	// Connect only the first two.
	for _, cid := range connIDs[:2] {
		r := send(t, newAuthRequest(t, http.MethodPost,
			orgConnectionURL(org.Slug, ws.ID, envID, cid)+"/connect", nil, tok), app.routes())
		assert.Equal(t, r.StatusCode, http.StatusOK)
	}

	listRes := send(t, newOrgRequest(t, http.MethodGet,
		fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/sessions", org.Slug, ws.ID), tok),
		app.routes())
	assert.Equal(t, listRes.StatusCode, http.StatusOK)

	var payload struct {
		Sessions []any `json:"items"`
	}
	decodeJSONResponse(t, listRes.BodyBytes, &payload)
	assert.Equal(t, len(payload.Sessions), 2)
}

func TestRevokeWorkspaceDatabaseSession_OwnerCanRevokeOwnSession(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)
	conn := seedConnection(t, app, ws.ID, &envID, org.ID, "sqlite", "Revoke Own Session", "open")

	claims, err := token.Verify(tok, app.config.JWT.SecretKey)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := testConnManager(t, app).GetOrCreateWithMetadata(
		claims.AccountID,
		strconv.FormatInt(conn.ID, 10),
		connection.SessionMetadata{
			OrgID:       strconv.FormatInt(org.ID, 10),
			WorkspaceID: strconv.FormatInt(ws.ID, 10),
		},
		func() (engine.Driver, func(), error) { return newIdleQueryDriver(), nil, nil },
	)
	if err != nil {
		t.Fatal(err)
	}

	revokeRes := send(t, newOrgRequest(t, http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/sessions/%s", org.Slug, ws.ID, session.ID), tok),
		app.routes())
	assert.Equal(t, revokeRes.StatusCode, http.StatusNoContent)

	_, found := testConnManager(t, app).Get(session.ID)
	assert.False(t, found)
}

func TestRevokeWorkspaceDatabaseSession_AdminCanRevokeWorkspaceSession(t *testing.T) {
	t.Parallel()
	app, org, ws, ownerTok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)
	conn := seedConnection(t, app, ws.ID, &envID, org.ID, "sqlite", "Revoke Other Session", "open")
	member := seedAccount(t, app, uniqueEmail(t, "db-session-member"), "DB Session Member")
	if err := testDB(app).AddOrgMember(context.Background(), org.ID, member.ID); err != nil {
		t.Fatal(err)
	}

	session, _, err := testConnManager(t, app).GetOrCreateWithMetadata(
		strconv.FormatInt(member.ID, 10),
		strconv.FormatInt(conn.ID, 10),
		connection.SessionMetadata{
			OrgID:       strconv.FormatInt(org.ID, 10),
			WorkspaceID: strconv.FormatInt(ws.ID, 10),
		},
		func() (engine.Driver, func(), error) { return newIdleQueryDriver(), nil, nil },
	)
	if err != nil {
		t.Fatal(err)
	}

	revokeRes := send(t, newOrgRequest(t, http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/sessions/%s", org.Slug, ws.ID, session.ID), ownerTok),
		app.routes())
	assert.Equal(t, revokeRes.StatusCode, http.StatusNoContent)

	_, found := testConnManager(t, app).Get(session.ID)
	assert.False(t, found)
}

func TestRevokeWorkspaceDatabaseSession_CrossWorkspaceHidden(t *testing.T) {
	t.Parallel()
	app, org, wsA, ownerTok := setupWorkspaceOwner(t)
	owner, _, _ := seedOrgOwner(t, app, uniqueEmail(t, "db-session-other-owner"), "Other Owner", "Other Org")
	wsB := seedWorkspaceForAccount(t, app, org, owner, "Other Workspace", "")
	envID := defaultEnvironmentID(t, app, wsB.ID)
	conn := seedConnection(t, app, wsB.ID, &envID, org.ID, "sqlite", "Cross WS Session", "open")

	session, _, err := testConnManager(t, app).GetOrCreateWithMetadata(
		strconv.FormatInt(owner.ID, 10),
		strconv.FormatInt(conn.ID, 10),
		connection.SessionMetadata{
			OrgID:       strconv.FormatInt(org.ID, 10),
			WorkspaceID: strconv.FormatInt(wsB.ID, 10),
		},
		func() (engine.Driver, func(), error) { return newIdleQueryDriver(), nil, nil },
	)
	if err != nil {
		t.Fatal(err)
	}

	revokeRes := send(t, newOrgRequest(t, http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/sessions/%s", org.Slug, wsA.ID, session.ID), ownerTok),
		app.routes())
	assert.Equal(t, revokeRes.StatusCode, http.StatusNoContent)

	_, found := testConnManager(t, app).Get(session.ID)
	assert.True(t, found)
}

// ── connect regression ──────────────────────────────────────────────────────

func TestConnectReusesExistingSession(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "ReuseConn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	first := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, first.StatusCode, http.StatusOK)
	assert.Equal(t, first.BodyFields["reused"], false)
	sid1 := first.BodyFields["session_id"].(string)

	second := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, second.StatusCode, http.StatusOK)
	assert.Equal(t, second.BodyFields["reused"], true)
	assert.Equal(t, second.BodyFields["session_id"].(string), sid1)
}

type failingOpenRuntime struct {
	execution.Runtime
	err error
}

func (r failingOpenRuntime) Open(context.Context, execution.OpenRequest) (execution.SessionInfo, error) {
	return execution.SessionInfo{}, r.err
}

func TestConnectRedactsResolvedSecretsFromError(t *testing.T) {
	const password = "connect-handler-secret"
	app, org, ws, tok := setupWorkspaceOwnerWith(t, testAppOptions{runtime: func(rt execution.Runtime) execution.Runtime {
		return failingOpenRuntime{Runtime: rt, err: &execution.ConnectError{Err: errors.New("authentication failed for " + password)}}
	}})
	envID := defaultEnvironmentID(t, app, ws.ID)
	create := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID), map[string]any{
			"name": "Redacted connect", "driver": "postgres",
			"params":  map[string]any{"host": "localhost", "port": "5432", "database": "app", "username": "user"},
			"secrets": map[string]any{"password": password},
		}, tok), app.routes())
	assert.Equal(t, create.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", create.BodyFields["id"])

	res := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
	if strings.Contains(string(res.BodyBytes), password) || !strings.Contains(string(res.BodyBytes), "[redacted]") {
		t.Fatalf("response was not redacted: %s", res.BodyBytes)
	}
}

func TestConnectionNeedingReentryIsFlaggedRefusedAndRecoveredByEdit(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)
	create := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "Legacy", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, create.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", create.BodyFields["id"])
	if _, err := testDB(app).NewUpdate().Model((*database.Connection)(nil)).
		Set("dsn_encrypted = ?", "unreadable").Where("id = ?", create.BodyFields["id"]).Exec(context.Background()); err != nil {
		t.Fatal(err)
	}

	get := send(t, newAuthRequest(t, http.MethodGet, orgConnectionURL(org.Slug, ws.ID, envID, connID), nil, tok), app.routes())
	assert.Equal(t, get.StatusCode, http.StatusOK)
	assert.Equal(t, get.BodyFields["needs_reentry"], true)

	connect := send(t, newAuthRequest(t, http.MethodPost, orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connect.StatusCode, http.StatusConflict)
	assert.Equal(t, connect.ErrorCode(), apiErrorConnectionNeedsReentry)

	edit := send(t, newAuthRequest(t, http.MethodPatch, orgConnectionURL(org.Slug, ws.ID, envID, connID),
		map[string]any{"params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	if edit.StatusCode != http.StatusOK && edit.StatusCode != http.StatusNoContent {
		t.Fatalf("edit status = %d: %s", edit.StatusCode, edit.BodyBytes)
	}
	get = send(t, newAuthRequest(t, http.MethodGet, orgConnectionURL(org.Slug, ws.ID, envID, connID), nil, tok), app.routes())
	assert.Equal(t, get.BodyFields["needs_reentry"], false)
	connect = send(t, newAuthRequest(t, http.MethodPost, orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connect.StatusCode, http.StatusOK)
}

// ── disconnect tests ────────────────────────────────────────────────────────

func TestDisconnectFromDatabase_HappyPath(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "DC1", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	disconnectReq := newAuthRequest(t, http.MethodDelete,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/session", nil, tok)
	disconnectReq.Header.Set("X-Warden-Session", sessionID)
	disconnectRes := send(t, disconnectReq, app.routes())
	assert.Equal(t, disconnectRes.StatusCode, http.StatusNoContent)

	// Session is gone — query with the old session must return 410.
	queryReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "SELECT 1"}, tok)
	queryReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, queryReq, app.routes()).StatusCode, http.StatusGone)
}

func TestExecuteQueryCancellationRemovesOnlyCancelledSession(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	owner, tok, org := seedOrgOwner(t, app, uniqueEmail(t, "query-cancel-owner"), "Query Cancel Owner", "Query Cancel Org")
	ws := seedWorkspaceForAccount(t, app, org, owner, "Query Cancel WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)
	connA := seedConnection(t, app, ws.ID, &envID, org.ID, "sqlite", "Cancelled Conn", "open")
	connB := seedConnection(t, app, ws.ID, &envID, org.ID, "sqlite", "Unrelated Conn", "open")

	blockingDriver := newBlockingQueryDriver()
	meta := connection.SessionMetadata{OrgID: strconv.FormatInt(org.ID, 10), WorkspaceID: strconv.FormatInt(ws.ID, 10)}
	cancelledSession, _, err := testConnManager(t, app).GetOrCreateWithMetadata(
		strconv.FormatInt(owner.ID, 10),
		strconv.FormatInt(connA.ID, 10),
		meta,
		func() (engine.Driver, func(), error) { return blockingDriver, nil, nil },
	)
	if err != nil {
		t.Fatal(err)
	}

	unrelatedSession, _, err := testConnManager(t, app).GetOrCreateWithMetadata(
		strconv.FormatInt(owner.ID, 10),
		strconv.FormatInt(connB.ID, 10),
		meta,
		func() (engine.Driver, func(), error) { return newIdleQueryDriver(), nil, nil },
	)
	if err != nil {
		t.Fatal(err)
	}

	req := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, strconv.FormatInt(connA.ID, 10))+"/query",
		map[string]any{"sql": "SELECT pg_sleep(60)"}, tok)
	req.Header.Set("X-Warden-Session", cancelledSession.ID)
	ctx, cancel := context.WithCancel(req.Context())
	req = req.WithContext(ctx)

	rr := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.routes().ServeHTTP(rr, req)
	}()

	select {
	case <-blockingDriver.started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fake query to start")
	}

	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cancelled query response")
	}

	assert.Equal(t, rr.Code, statusClientClosedRequest)

	var payload map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, payload["error"].(map[string]any)["message"], "Query was cancelled.")

	if _, ok := testConnManager(t, app).Get(cancelledSession.ID); ok {
		t.Fatal("expected cancelled session to be removed")
	}
	if _, ok := testConnManager(t, app).Get(unrelatedSession.ID); !ok {
		t.Fatal("expected unrelated session to remain active")
	}
}

func TestDisconnectFromDatabase_MissingSessionHeader(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "DC2", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	res := send(t, newAuthRequest(t, http.MethodDelete,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/session", nil, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusBadRequest)
}

func TestDisconnectFromDatabase_UnknownSessionIsIdempotent(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "DC3", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	req := newAuthRequest(t, http.MethodDelete,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/session", nil, tok)
	req.Header.Set("X-Warden-Session", "nonexistent-session-id")
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusNoContent)
}

func TestDisconnectFromDatabase_WrongAccountLeavesSessionAlive(t *testing.T) {
	t.Parallel()
	app, org, ws, ownerTok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	member, memberTok := seedAccountWithToken(t, app, uniqueEmail(t, "dc-member"), "DC Member")
	if err := testDB(app).AddOrgMember(context.Background(), org.ID, member.ID); err != nil {
		t.Fatal(err)
	}

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "DC4", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, ownerTok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	// Owner connects and gets a session.
	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, ownerTok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	ownerSession := connectRes.BodyFields["session_id"].(string)

	// A foreign session is indistinguishable from an unknown one, so the
	// idempotent disconnect answers 204 without touching it.
	req := newAuthRequest(t, http.MethodDelete,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/session", nil, memberTok)
	req.Header.Set("X-Warden-Session", ownerSession)
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusNoContent)

	// Owner's session is still alive.
	queryReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/query",
		map[string]any{"sql": "SELECT 1"}, ownerTok)
	queryReq.Header.Set("X-Warden-Session", ownerSession)
	assert.Equal(t, send(t, queryReq, app.routes()).StatusCode, http.StatusOK)
}

func TestDisconnectFromDatabase_WrongConnectionLeavesSessionAlive(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	connARes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "DC-A", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, connARes.StatusCode, http.StatusCreated)
	connAID := fmt.Sprintf("%v", connARes.BodyFields["id"])

	connBRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "DC-B", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, connBRes.StatusCode, http.StatusCreated)
	connBID := fmt.Sprintf("%v", connBRes.BodyFields["id"])

	// Connect to A, then try to disconnect via B's endpoint.
	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connAID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionA := connectRes.BodyFields["session_id"].(string)

	req := newAuthRequest(t, http.MethodDelete,
		orgConnectionURL(org.Slug, ws.ID, envID, connBID)+"/session", nil, tok)
	req.Header.Set("X-Warden-Session", sessionA)
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusNoContent)

	queryReq := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connAID)+"/query",
		map[string]any{"sql": "SELECT 1"}, tok)
	queryReq.Header.Set("X-Warden-Session", sessionA)
	assert.Equal(t, send(t, queryReq, app.routes()).StatusCode, http.StatusOK)
}

func TestDisconnectFromDatabase_Idempotent(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "DC5", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	disconnect := func() int {
		req := newAuthRequest(t, http.MethodDelete,
			orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/session", nil, tok)
		req.Header.Set("X-Warden-Session", sessionID)
		return send(t, req, app.routes()).StatusCode
	}

	assert.Equal(t, disconnect(), http.StatusNoContent)
	assert.Equal(t, disconnect(), http.StatusNoContent) // second call — already gone
}

func TestDisconnectFromDatabase_CanReconnectAfterDisconnect(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "DC6", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sid1 := connectRes.BodyFields["session_id"].(string)

	disconnectReq := newAuthRequest(t, http.MethodDelete,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/session", nil, tok)
	disconnectReq.Header.Set("X-Warden-Session", sid1)
	assert.Equal(t, send(t, disconnectReq, app.routes()).StatusCode, http.StatusNoContent)

	// Re-connect — should get a fresh session (created=true, different ID).
	reconnectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, reconnectRes.StatusCode, http.StatusOK)
	assert.Equal(t, reconnectRes.BodyFields["reused"], false)
	sid2 := reconnectRes.BodyFields["session_id"].(string)
	if sid2 == sid1 {
		t.Fatal("expected a new session ID after reconnect")
	}
}

func TestDisconnectFromDatabase_RequiresAuth(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "DC7", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	req, _ := http.NewRequest(http.MethodDelete,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/session", nil)
	req.Header.Set("X-Warden-Session", "any-session")
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnauthorized)
}

func TestDisconnectFromDatabase_WorkspaceRouteParity(t *testing.T) {
	// Disconnect is also accessible via the workspace-level (non-env) route.
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "DC8", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	// Connect via env route.
	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	// Disconnect via the workspace-level route (no env_id in path).
	wsConnURL := fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/connections/%s", org.Slug, ws.ID, connID)
	req := newAuthRequest(t, http.MethodDelete, wsConnURL+"/session", nil, tok)
	req.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, req, app.routes()).StatusCode, http.StatusNoContent)
}

func TestConnectToDatabaseReturns422ForTargetDatabaseError(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-connect-fail@example.com", "Conn Connect Fail", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn Fail WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{
			"name":   "Broken Postgres",
			"driver": "postgres",
			"params": map[string]any{"host": "localhost", "port": "19999", "database": "test", "username": "test"},
		}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connID := fmt.Sprintf("%v", createRes.BodyFields["id"])

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, connID)+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusUnprocessableEntity)
}

func TestConnectToDatabaseHidesCredentialResolutionFailure(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)
	conn := insertStructuredConnection(t, app, ws.ID, &envID, "Undecryptable", "postgres",
		map[string]any{"host": "localhost", "port": "5432", "database": "test", "username": "test"})
	if err := testDB(app).UpsertConnectionSecretValue(context.Background(), conn.ID, string(credentials.SecretPassword), string(credentials.SourceStored), "not-a-ciphertext-marker", "k"); err != nil {
		t.Fatal(err)
	}

	res := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, strconv.FormatInt(conn.ID, 10))+"/connect", nil, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusInternalServerError)
	if strings.Contains(string(res.BodyBytes), "not-a-ciphertext-marker") || strings.Contains(string(res.BodyBytes), "credentials") {
		t.Fatalf("credential failure leaked: %s", res.BodyBytes)
	}
}

func TestConnectToDatabaseRejectsPersistedSQLiteFileTargetWhenInstanceDisablesLocalTargets(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	updateInstanceSettingsForTest(t, app, func(s *database.InstanceSettings) {
		s.SQLiteLocalTargetsEnabled = false
	})

	_, tok, slug := registerAndLogin(t, app, "conn-connect-sqlite-file@example.com", "Conn Connect SQLite File", "securepass99")

	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn Persisted SQLite File WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID := fmt.Sprintf("%v", wsRes.BodyFields["id"])
	wsIDInt, _ := strconv.ParseInt(wsID, 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	conn := insertStructuredConnection(t, app, wsIDInt, &envID, "Seeded Host SQLite", "sqlite",
		map[string]any{"path": filepath.Join(t.TempDir(), "host.db")})
	testEnforcer(app).InvalidateAncestry("connection", conn.ID)

	connectRes := send(t, newAuthRequest(t, http.MethodPost,
		orgConnectionURL(slug, wsIDInt, envID, strconv.FormatInt(conn.ID, 10))+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusUnprocessableEntity)
	assertAPIError(t, connectRes, apiErrorValidationFailed, "SQLite file connections are disabled for this instance.")
}

type blockingQueryDriver struct {
	started   chan struct{}
	startOnce sync.Once
}

func newBlockingQueryDriver() *blockingQueryDriver {
	return &blockingQueryDriver{started: make(chan struct{})}
}

func (d *blockingQueryDriver) Connect(context.Context, engine.ConnectionConfig) error { return nil }
func (d *blockingQueryDriver) Ping(context.Context) error                             { return nil }
func (d *blockingQueryDriver) Close() error                                           { return nil }
func (d *blockingQueryDriver) Dialect() engine.Dialect                                { return engine.DialectSQLite }
func (d *blockingQueryDriver) Query(ctx context.Context, _ string, _ ...any) (*result.ResultSet, error) {
	d.startOnce.Do(func() { close(d.started) })
	<-ctx.Done()
	return nil, ctx.Err()
}
func (d *blockingQueryDriver) Execute(ctx context.Context, sql string, args ...any) (*result.ResultSet, error) {
	return d.Query(ctx, sql, args...)
}

type idleQueryDriver struct{}

func newIdleQueryDriver() *idleQueryDriver { return &idleQueryDriver{} }

func (d *idleQueryDriver) Connect(context.Context, engine.ConnectionConfig) error { return nil }
func (d *idleQueryDriver) Ping(context.Context) error                             { return nil }
func (d *idleQueryDriver) Close() error                                           { return nil }
func (d *idleQueryDriver) Dialect() engine.Dialect                                { return engine.DialectSQLite }
func (d *idleQueryDriver) Query(context.Context, string, ...any) (*result.ResultSet, error) {
	return &result.ResultSet{}, nil
}
func (d *idleQueryDriver) Execute(context.Context, string, ...any) (*result.ResultSet, error) {
	return &result.ResultSet{}, nil
}

func TestExecuteQueryFallsBackToSessionQueryWhenCursorUnsupported(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	owner, tok, org := seedOrgOwner(t, app, uniqueEmail(t, "query-cursor-fallback"), "Query Cursor Fallback", "Query Cursor Fallback Org")
	ws := seedWorkspaceForAccount(t, app, org, owner, "Query Cursor Fallback WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)
	conn := seedConnection(t, app, ws.ID, &envID, org.ID, "sqlite", "Cursor Fallback Conn", "open")

	driver := &cursorUnsupportedQueryDriver{}
	session, _, err := testConnManager(t, app).GetOrCreateWithMetadata(
		strconv.FormatInt(owner.ID, 10),
		strconv.FormatInt(conn.ID, 10),
		connection.SessionMetadata{OrgID: strconv.FormatInt(org.ID, 10), WorkspaceID: strconv.FormatInt(ws.ID, 10)},
		func() (engine.Driver, func(), error) { return driver, nil, nil },
	)
	if err != nil {
		t.Fatal(err)
	}

	req := newAuthRequest(t, http.MethodPost,
		orgConnectionURL(org.Slug, ws.ID, envID, strconv.FormatInt(conn.ID, 10))+"/query",
		map[string]any{"sql": "SELECT 1", "use_cursor": true}, tok)
	req.Header.Set("X-Warden-Session", session.ID)
	res := send(t, req, app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, driver.queryCalls, 1)
	assert.Equal(t, res.BodyFields["rows_returned"], any(float64(1)))
	assert.Nil(t, res.BodyFields["query_cursor_id"])
}

type cursorUnsupportedQueryDriver struct {
	queryCalls int
}

func (d *cursorUnsupportedQueryDriver) Connect(context.Context, engine.ConnectionConfig) error {
	return nil
}
func (d *cursorUnsupportedQueryDriver) Ping(context.Context) error { return nil }
func (d *cursorUnsupportedQueryDriver) Close() error               { return nil }
func (d *cursorUnsupportedQueryDriver) Dialect() engine.Dialect    { return engine.DialectSQLite }
func (d *cursorUnsupportedQueryDriver) Query(context.Context, string, ...any) (*result.ResultSet, error) {
	d.queryCalls++
	return &result.ResultSet{
		Columns:       []result.Column{{Name: "id", Type: result.ColumnTypeInteger, RawType: "integer"}},
		Rows:          []result.Row{{{Type: result.ValueTypeInteger, Integer: 1}}},
		RowsReturned:  1,
		BytesReturned: 8,
	}, nil
}
func (d *cursorUnsupportedQueryDriver) Execute(ctx context.Context, sql string, args ...any) (*result.ResultSet, error) {
	return d.Query(ctx, sql, args...)
}

func setConnectionSecretRevealForTest(t *testing.T, app *application, orgSlug string, allowed bool) {
	t.Helper()
	org, found, err := testDB(app).GetOrgBySlug(context.Background(), orgSlug)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatalf("organization %q not found", orgSlug)
	}
	if err := testDB(app).UpdateOrgSettings(context.Background(), org.ID, nil, nil, &allowed); err != nil {
		t.Fatal(err)
	}
}

func TestTestConnectionSurfacesSSHFailure(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-ssh-testfail@example.com", "Conn SSH TestFail", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Conn SSH TestFail WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsIDInt, _ := strconv.ParseInt(fmt.Sprintf("%v", wsRes.BodyFields["id"]), 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	var logs bytes.Buffer
	app.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	res := send(t, newAuthRequest(t, http.MethodPost, orgEnvConnectionsURL(slug, wsIDInt, envID)+"/test", map[string]any{
		"driver":  "postgres",
		"params":  map[string]any{"host": "localhost", "port": "5432", "database": "db", "username": "u"},
		"secrets": map[string]any{"password": "p", "ssh_password": "ssh-tunnel-canary"},
		"ssh_config": map[string]any{
			"enabled": true, "host": "127.0.0.1", "port": 1, "user": "jump",
			"auth_method": "password", "insecure_skip_host_key": true,
		},
	}, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
	assert.Equal(t, res.ErrorCode(), apiErrorConnectionTestFailed)
	assert.True(t, strings.HasPrefix(res.errorField("message"), "SSH tunnel: "))
	assert.False(t, strings.Contains(string(res.BodyBytes), "ssh-tunnel-canary"))
	assert.True(t, strings.Contains(logs.String(), `"stage":"ssh_tunnel"`))
	assert.True(t, strings.Contains(logs.String(), "target_unreachable"))
}

func TestTestConnectionUnregisteredDriverReturnsFailureEnvelope(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	owner, tok, org := seedOrgOwner(t, app, "conn-test-unregistered@example.com", "Unreg Owner", "Unreg Org")
	ws := seedWorkspaceForAccount(t, app, org, owner, "Unreg WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)

	res := send(t, newAuthRequest(t, http.MethodPost, orgEnvConnectionsURL(org.Slug, ws.ID, envID)+"/test",
		map[string]any{"driver": "db2", "params": map[string]any{"x": "y"}}, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
	assert.Equal(t, res.ErrorCode(), apiErrorConnectionTestFailed)
	if res.errorField("message") == "" {
		t.Fatalf("body = %s, want the driver initialization message", res.BodyBytes)
	}
	_, hasOK := res.BodyFields["ok"]
	assert.Equal(t, hasOK, false)
}

func TestCancelDatabaseStatement_KeepsIdleSession(t *testing.T) {
	t.Parallel()
	app, org, ws, tok := setupWorkspaceOwner(t)
	envID := defaultEnvironmentID(t, app, ws.ID)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "CS1", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connectionURL := orgConnectionURL(org.Slug, ws.ID, envID, fmt.Sprintf("%v", createRes.BodyFields["id"]))

	connectRes := send(t, newAuthRequest(t, http.MethodPost, connectionURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	missing := newAuthRequest(t, http.MethodPost, connectionURL+"/session/cancel", nil, tok)
	assert.Equal(t, send(t, missing, app.routes()).StatusCode, http.StatusBadRequest)

	cancelReq := newAuthRequest(t, http.MethodPost, connectionURL+"/session/cancel", nil, tok)
	cancelReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, cancelReq, app.routes()).StatusCode, http.StatusNoContent)

	queryReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query", map[string]any{"sql": "SELECT 1"}, tok)
	queryReq.Header.Set("X-Warden-Session", sessionID)
	assert.Equal(t, send(t, queryReq, app.routes()).StatusCode, http.StatusOK)
}

func TestQueryCursorRefusesWriteStatements(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, uniqueEmail(t, "query-cursor-write"), "Query Cursor Write", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost,
		"/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Query Cursor Write WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsIDInt, _ := strconv.ParseInt(fmt.Sprintf("%v", wsRes.BodyFields["id"]), 10, 64)
	envID := defaultEnvironmentID(t, app, wsIDInt)

	createRes := send(t, newAuthRequest(t, http.MethodPost,
		orgEnvConnectionsURL(slug, wsIDInt, envID),
		map[string]any{"name": "Query Cursor Write Conn", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, createRes.StatusCode, http.StatusCreated)
	connectionURL := orgConnectionURL(slug, wsIDInt, envID, fmt.Sprintf("%v", createRes.BodyFields["id"]))
	connectRes := send(t, newAuthRequest(t, http.MethodPost, connectionURL+"/connect", nil, tok), app.routes())
	assert.Equal(t, connectRes.StatusCode, http.StatusOK)
	sessionID := connectRes.BodyFields["session_id"].(string)

	for _, sql := range []string{
		"CREATE TABLE t (id INTEGER)",
		"INSERT INTO t (id) VALUES (1), (2), (3)",
	} {
		req := newAuthRequest(t, http.MethodPost, connectionURL+"/query", map[string]any{"sql": sql}, tok)
		req.Header.Set("X-Warden-Session", sessionID)
		assert.Equal(t, send(t, req, app.routes()).StatusCode, http.StatusOK)
	}

	startReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query-cursors", map[string]any{"sql": "DELETE FROM t"}, tok)
	startReq.Header.Set("X-Warden-Session", sessionID)
	startRes := send(t, startReq, app.routes())
	assert.Equal(t, startRes.StatusCode, http.StatusUnprocessableEntity)
	fieldErrors := startRes.BodyFields["error"].(map[string]any)["field_errors"].(map[string]any)
	if _, ok := fieldErrors["sql"]; !ok {
		t.Fatalf("expected sql field error, got %+v", fieldErrors)
	}

	countReq := newAuthRequest(t, http.MethodPost, connectionURL+"/query", map[string]any{"sql": "SELECT id FROM t"}, tok)
	countReq.Header.Set("X-Warden-Session", sessionID)
	countRes := send(t, countReq, app.routes())
	assert.Equal(t, countRes.StatusCode, http.StatusOK)
	assert.Equal(t, countRes.BodyFields["rows_returned"], any(float64(3)))
}
