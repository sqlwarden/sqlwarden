package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/assert"
)

type connectionConflictFixture struct {
	app *application
	tok string
	url string
}

func newConnectionConflictFixture(t *testing.T, email string) (connectionConflictFixture, string) {
	t.Helper()
	app := newTestApp(t)
	owner, tok, org := seedOrgOwner(t, app, email, "Priya", "Conflict Org "+email[:4])
	ws := seedWorkspaceForAccount(t, app, org, owner, "Conflict WS", "")
	res := send(t, newAuthRequest(t, http.MethodPost, orgEnvConnectionsURL(org.Slug, ws.ID, defaultEnvironmentID(t, app, ws.ID)), map[string]any{
		"name": "Orders", "driver": "postgres",
		"params":  map[string]any{"host": "old.example.test", "port": "5432", "database": "test", "username": "test"},
		"secrets": map[string]any{"password": "version-secret-canary"},
	}, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusCreated)
	created, _ := res.BodyFields["version"].(string)
	return connectionConflictFixture{app: app, tok: tok, url: orgConnectionURL(org.Slug, ws.ID, fmt.Sprintf("%v", res.BodyFields["id"]))}, created
}

func (f connectionConflictFixture) version(t *testing.T) string {
	t.Helper()
	res := send(t, newAuthRequest(t, http.MethodGet, f.url, nil, f.tok), f.app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	version, _ := res.BodyFields["version"].(string)
	if version == "" || strings.Contains(version, "canary") {
		t.Fatalf("version = %q", version)
	}
	return version
}

func (f connectionConflictFixture) patch(t *testing.T, body map[string]any) testResponse {
	t.Helper()
	return send(t, newAuthRequest(t, http.MethodPatch, f.url, body, f.tok), f.app.routes())
}

func TestUpdateConnectionRefusesStaleVersion(t *testing.T) {
	t.Parallel()
	f, created := newConnectionConflictFixture(t, "stale@example.com")
	loaded := f.version(t)
	assert.Equal(t, loaded, created)

	// Sam points the connection to a new server while Priya's form is open.
	moved := map[string]any{"host": "new.example.test", "port": "5432", "database": "test", "username": "test"}
	assert.Equal(t, f.patch(t, map[string]any{
		"params": moved, "secrets": map[string]any{"password": "sam-secret"}, "expected_version": loaded,
	}).StatusCode, http.StatusOK)

	for _, force := range []bool{false, true} {
		res := f.patch(t, map[string]any{
			"name": "Orders (prod)", "expected_version": loaded, "force": force,
			"params": map[string]any{"host": "old.example.test", "port": "5432", "database": "test", "username": "test"},
		})
		assert.Equal(t, res.StatusCode, http.StatusConflict)
		assert.Equal(t, res.ErrorCode(), "connection_changed")
	}
	after := send(t, newAuthRequest(t, http.MethodGet, f.url, nil, f.tok), f.app.routes())
	assert.Equal(t, after.BodyFields["params"].(map[string]any)["host"], "new.example.test")
	assert.Equal(t, after.BodyFields["name"], "Orders")

	// A save returns the version for the next one.
	first := f.patch(t, map[string]any{"name": "Orders (prod)", "expected_version": f.version(t)})
	assert.Equal(t, first.StatusCode, http.StatusOK)
	assert.Equal(t, first.BodyFields["version"], any(f.version(t)))
	assert.Equal(t, f.patch(t, map[string]any{"name": "Orders", "expected_version": first.BodyFields["version"]}).StatusCode, http.StatusOK)
}

func TestUpdateConnectionVersionTracksSecrets(t *testing.T) {
	t.Parallel()
	f, _ := newConnectionConflictFixture(t, "secrets@example.com")
	loaded := f.version(t)

	// Storing the same value again gives a new version, so a version never
	// confirms a guessed secret.
	assert.Equal(t, f.patch(t, map[string]any{"secrets": map[string]any{"password": "version-secret-canary"}}).StatusCode, http.StatusOK)
	if f.version(t) == loaded {
		t.Fatal("version did not change after the password was written")
	}
	res := f.patch(t, map[string]any{"name": "Renamed", "expected_version": loaded})
	assert.Equal(t, res.StatusCode, http.StatusConflict)
	assert.Equal(t, res.ErrorCode(), "connection_changed")
}

func TestUpdateConnectionWithoutVersionStaysUnconditional(t *testing.T) {
	t.Parallel()
	f, _ := newConnectionConflictFixture(t, "script@example.com")
	assert.Equal(t, f.patch(t, map[string]any{"name": "First"}).StatusCode, http.StatusOK)
	assert.Equal(t, f.patch(t, map[string]any{"name": "Second"}).StatusCode, http.StatusOK)
}
