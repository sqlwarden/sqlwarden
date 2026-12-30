package web

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/token"
)

const accountTokens = "/api/v1/account/tokens"

type tokenHTTP struct {
	app              *application
	owner            database.Account
	browser, orgPath string
	org              database.Organization
	input            map[string]any
}

func newTokenHTTP(t *testing.T, opts testAppOptions) tokenHTTP {
	t.Helper()
	app := newTestAppWith(t, opts)
	owner, browser := seedAccountWithToken(t, app, uniqueEmail(t, "token-owner"), "Owner")
	org := seedOrganizationForAccount(t, app, owner, "Reports")
	ws := seedWorkspaceForAccount(t, app, org, owner, "Billing", "")
	conn, err := testDB(app).InsertConnection(t.Context(), ws.ID, nil, "Orders", "postgres", "open")
	assert.Nil(t, err)
	return tokenHTTP{app, owner, browser, "/api/v1/orgs/" + org.Slug, org, map[string]any{
		"label": "private-label-canary", "org_id": org.ID, "connection_ids": []int64{conn.ID}, "permissions": []string{access.PermConnRead},
	}}
}

func (f tokenHTTP) do(t *testing.T, method, path string, body map[string]any, want int) testResponse {
	t.Helper()
	res := send(t, newAuthRequest(t, method, path, body, f.browser), f.app.routes())
	if res.StatusCode != want {
		t.Fatalf("%s %s: %d (%s), want %d", method, path, res.StatusCode, res.ErrorCode(), want)
	}
	if want >= 400 && res.ErrorCode() == "" {
		t.Fatal("missing error envelope")
	}
	if want == 204 && len(res.BodyBytes) != 0 {
		t.Fatal("unexpected body")
	}
	return res
}

func (f tokenHTTP) create(t *testing.T) (string, string) {
	t.Helper()
	res := f.do(t, "POST", accountTokens, f.input, 201)
	id, _ := res.BodyFields["id"].(string)
	raw, _ := res.BodyFields["token"].(string)
	if id == "" || !strings.HasPrefix(raw, "sqlw_pat_") || res.Header.Get("Cache-Control") != "no-store" || len(res.BodyFields) != 2 {
		t.Fatal("expected id and one uncached token")
	}
	return id, raw
}

func (f tokenHTTP) history(t *testing.T, path, id, state, raw string) {
	t.Helper()
	res := f.do(t, "GET", path, nil, 200)
	var body struct {
		Items []map[string]any `json:"items"`
	}
	assert.Nil(t, json.Unmarshal(res.BodyBytes, &body))
	var item map[string]any
	for _, row := range body.Items {
		if row["id"] == id {
			item = row
		}
	}
	if item["state"] != state || item["account_id"] != float64(f.owner.ID) || item["org_id"] != float64(f.org.ID) || item["label"] != f.input["label"] {
		t.Fatal("wrong token history")
	}
	for _, key := range []string{"created_at", "expires_at", "last_used_at", "revoked_at", "permissions", "connection_ids"} {
		if _, ok := item[key]; !ok {
			t.Errorf("missing %s", key)
		}
	}
	if len(item) != 11 || bytes.Contains(res.BodyBytes, []byte(raw)) || bytes.Contains(res.BodyBytes, []byte(token.Hash(raw))) {
		t.Fatal("unexpected token details")
	}
}

func TestTokenHTTP(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			t.Setenv("TEST_DB_DRIVER", driver)
			t.Setenv("TEST_DB_DSN", "")
			if driver == "sqlite" {
				t.Setenv("TEST_DB_DSN", filepath.Join(t.TempDir(), "tokens.db"))
			}
			var logs bytes.Buffer
			f := newTokenHTTP(t, testAppOptions{logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
			f.policy(t)
			id, raw := f.create(t)
			f.history(t, accountTokens, id, "active", raw)
			f.history(t, f.orgPath+"/tokens", id, "active", raw)
			f.boundaries(t, id, raw)
			f.history(t, accountTokens, id, "revoked", raw)
			f.input["lifetime_days"] = 1
			id2, raw2 := f.create(t)
			_, err := testDB(f.app).ExecContext(t.Context(), `UPDATE access_grants SET created_at=?, expires_at=?
				WHERE id=(SELECT grant_id FROM personal_access_tokens WHERE id=?)`, time.Unix(1, 0).UTC(), time.Unix(86401, 0).UTC(), id2)
			assert.Nil(t, err)
			f.history(t, accountTokens, id2, "expired", raw2)
			f.do(t, "DELETE", accountTokens+"/"+id2, nil, 204)
			f.do(t, "DELETE", accountTokens+"/"+id2, nil, 204)
			events, err := audit.NewSQLStore(testDB(f.app).DB).Events(t.Context(), 200)
			assert.Nil(t, err)
			data, err := json.Marshal(events)
			assert.Nil(t, err)
			for _, s := range []string{raw, token.Hash(raw), raw2, token.Hash(raw2), f.browser, "private-label-canary"} {
				if strings.Contains(logs.String(), s) || bytes.Contains(data, []byte(s)) {
					t.Fatal("sensitive data in logs or audit")
				}
			}
		})
	}
}

func TestTokenDeletePathPrivacy(t *testing.T) {
	var logs bytes.Buffer
	f := newTokenHTTP(t, testAppOptions{logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	f.app.accessLogsEnabled = func() bool { return true }
	f.do(t, "PATCH", f.orgPath+"/mcp-settings", map[string]any{"enabled": true}, 200)
	id, raw := f.create(t)
	for _, path := range []string{accountTokens, f.orgPath + "/tokens"} {
		for _, value := range []string{raw, strings.Replace(raw, "_", "%5F", 1)} {
			logs.Reset()
			req := httptest.NewRequest("DELETE", path+"/"+value, nil)
			req.Header.Set("Authorization", "Bearer "+f.browser)
			req.Header.Set(requestIDHeader, "token-delete-test")
			rec := httptest.NewRecorder()
			f.app.routes().ServeHTTP(rec, req)
			assert.Equal(t, rec.Code, 404)
			if strings.Contains(logs.String(), raw) || strings.Contains(logs.String(), value) {
				t.Errorf("%s: token entered instead of its ID leaked into logs", path)
			}
			for _, want := range []string{`"path":"` + path + `/[redacted]"`, `"status":404`, `"id":"token-delete-test"`, `/tokens/{token_id}`} {
				if !strings.Contains(logs.String(), want) {
					t.Errorf("%s: missing log field %s", path, want)
				}
			}
		}
	}
	f.history(t, accountTokens, id, "active", raw)
}

func TestTokenHTTPActiveLimit(t *testing.T) {
	f := newTokenHTTP(t, testAppOptions{})
	f.do(t, "PATCH", f.orgPath+"/mcp-settings", map[string]any{"enabled": true}, 200)
	for range 50 {
		f.create(t)
	}
	res := f.do(t, "POST", accountTokens, f.input, 409)
	assert.Equal(t, res.ErrorCode(), apiErrorConflict)
}

func (f tokenHTTP) policy(t *testing.T) {
	path := f.orgPath + "/mcp-settings"
	defaults := f.do(t, "GET", path, nil, 200).BodyFields
	if defaults["enabled"] != false || defaults["read_only"] != false || defaults["native_execution"] != false || defaults["max_lifetime_days"] != float64(366) {
		t.Fatal("wrong defaults")
	}
	f.do(t, "POST", accountTokens, f.input, 403)
	f.do(t, "POST", accountTokens, map[string]any{"account_id": 1}, 400)
	f.do(t, "POST", accountTokens, map[string]any{}, 422)
	f.do(t, "PATCH", path, map[string]any{"enabled": "yes"}, 400)
	f.do(t, "PATCH", path, map[string]any{"max_lifetime_days": 0}, 422)
	f.do(t, "PATCH", path, map[string]any{"native_execution": "yes"}, 400)
	native := f.do(t, "PATCH", path, map[string]any{"native_execution": true}, 200).BodyFields
	if native["native_execution"] != true || native["enabled"] != false {
		t.Fatal("native opt-in changed the MCP enable control")
	}
	f.do(t, "PATCH", path, map[string]any{"enabled": true, "read_only": true, "max_lifetime_days": 1}, 200)
	f.do(t, "POST", accountTokens, f.input, 403)
	saved := f.do(t, "PATCH", path, map[string]any{"max_lifetime_days": 30}, 200).BodyFields
	if saved["enabled"] != true || saved["read_only"] != true || saved["native_execution"] != true || saved["max_lifetime_days"] != float64(30) {
		t.Fatal("lost settings")
	}
}

func (f tokenHTTP) boundaries(t *testing.T, id, raw string) {
	other := seedOrganizationForAccount(t, f.app, f.owner, "Other")
	path := "/api/v1/orgs/" + other.Slug + "/tokens"
	f.do(t, "DELETE", path+"/"+id, nil, 404)
	if !reflect.DeepEqual(f.do(t, "GET", path, nil, 200).BodyFields["items"], []any{}) {
		t.Fatal("cross-organization history")
	}
	member, tk := seedAccountWithToken(t, f.app, uniqueEmail(t, "reader"), "Reader")
	reader := f
	reader.browser = tk
	settings := f.orgPath + "/mcp-settings"
	tokens := f.orgPath + "/tokens"
	reader.do(t, "GET", settings, nil, 404)
	reader.do(t, "DELETE", accountTokens+"/"+id, nil, 404)
	if !reflect.DeepEqual(reader.do(t, "GET", accountTokens, nil, 200).BodyFields["items"], []any{}) {
		t.Fatal("cross-account history")
	}
	addOrgMemberDirect(t, f.app, f.org.Slug, member.Email)
	reader.do(t, "GET", tokens, nil, 403)
	grant := func(accountID int64, perm string) {
		role := createRoleForTest(t, f.app, f.org.ID, nil, "org", perm)
		res := grantOrgPolicyRole(t, f.app, f.browser, f.org.Slug, role, "account", accountID)
		assert.Equal(t, res.StatusCode, 204)
	}
	grant(member.ID, access.PermOrgRead)
	if bytes.Contains(reader.do(t, "GET", f.orgPath+"/runtime-settings", nil, 200).BodyBytes, []byte("mcp")) {
		t.Fatal("MCP settings exposed")
	}
	reader.do(t, "GET", settings, nil, 403)
	reader.do(t, "PATCH", settings, map[string]any{"enabled": false}, 403)
	reader.do(t, "GET", tokens, nil, 403)
	reader.do(t, "DELETE", tokens+"/"+id, nil, 403)
	admin, adminToken := seedAccountWithToken(t, f.app, uniqueEmail(t, "writer"), "Writer")
	addOrgMemberDirect(t, f.app, f.org.Slug, admin.Email)
	grant(admin.ID, access.PermOrgWrite)
	writer := f
	writer.browser = adminToken
	writer.do(t, "GET", settings, nil, 200)
	writer.do(t, "PATCH", settings, map[string]any{"enabled": true}, 200)
	writer.history(t, tokens, id, "active", raw)
	writer.do(t, "DELETE", tokens+"/"+id, nil, 204)
}

type tokenCleanup struct {
	execution.Runtime
	closing chan struct{}
}

func (g tokenCleanup) RevokeGrant(context.Context, string) (int, error)        { return g.result() }
func (g tokenCleanup) RevokeAgents(context.Context, string, bool) (int, error) { return g.result() }
func (g tokenCleanup) result() (int, error) {
	select {
	case <-g.closing:
		return 1, nil
	default:
		return 1, execution.ErrStillClosing
	}
}

func TestTokenCleanupPending(t *testing.T) {
	gate := make(chan struct{})
	f := newTokenHTTP(t, testAppOptions{runtime: func(r execution.Runtime) execution.Runtime { return tokenCleanup{r, gate} }})
	path := f.orgPath + "/mcp-settings"
	f.do(t, "PATCH", path, map[string]any{"enabled": true}, 200)
	a, _ := f.create(t)
	b, _ := f.create(t)
	disable := map[string]any{"enabled": false}
	owner, admin := accountTokens+"/"+a, f.orgPath+"/tokens/"+b
	saved := f.do(t, "PATCH", path, disable, 202)
	if saved.BodyFields["enabled"] != false {
		t.Fatal("missing committed setting")
	}
	for _, r := range []testResponse{saved, f.do(t, "DELETE", owner, nil, 202), f.do(t, "DELETE", admin, nil, 202)} {
		if !reflect.DeepEqual(r.BodyFields["session_revocation"], map[string]any{"status": "pending"}) {
			t.Fatal("missing pending status")
		}
	}
	close(gate)
	f.do(t, "PATCH", path, disable, 200)
	f.do(t, "DELETE", owner, nil, 204)
	f.do(t, "DELETE", admin, nil, 204)
}
