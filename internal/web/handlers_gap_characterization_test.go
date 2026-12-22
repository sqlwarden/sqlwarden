package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/token"
)

func TestAccountAndEngineRoutesCharacterization(t *testing.T) {
	t.Parallel()
	f := newAccessCharacterizationFixture(t)

	t.Run("account returns the signed-in account", func(t *testing.T) {
		res := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/account", nil, f.tokens["member"]), f.app.routes())
		if res.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", res.StatusCode)
		}
		if res.BodyFields["email"] != f.member.Email || res.BodyFields["name"] != f.member.Name {
			t.Fatalf("body = %s", res.BodyBytes)
		}
		if _, leaked := res.BodyFields["password"]; leaked {
			t.Fatalf("account exposed a password field: %s", res.BodyBytes)
		}
	})
	t.Run("engines lists registered engines", func(t *testing.T) {
		res := send(t, newAuthRequest(t, http.MethodGet, "/api/v1/engines", nil, f.tokens["member"]), f.app.routes())
		if res.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", res.StatusCode)
		}
		engines, _ := res.BodyFields["items"].([]any)
		if len(engines) == 0 {
			t.Fatalf("engines missing from %s", res.BodyBytes)
		}
		first, _ := engines[0].(map[string]any)
		for _, key := range []string{"id", "display_name", "capabilities"} {
			if _, ok := first[key]; !ok {
				t.Fatalf("engine is missing %q: %v", key, first)
			}
		}
	})
	for _, path := range []string{"/api/v1/account", "/api/v1/engines"} {
		t.Run("anonymous "+path, func(t *testing.T) {
			res := send(t, newTestRequest(t, http.MethodGet, path, nil), f.app.routes())
			if res.StatusCode != http.StatusUnauthorized || res.ErrorCode() != apiErrorAuthenticationRequired {
				t.Fatalf("status = %d code = %q, want 401 %q", res.StatusCode, res.ErrorCode(), apiErrorAuthenticationRequired)
			}
		})
	}
}

func TestMissingOrMalformedCredentialsCharacterization(t *testing.T) {
	t.Parallel()
	f := newAccessCharacterizationFixture(t)
	org := f.orgPath()
	cases := []struct {
		name   string
		path   string
		header string
		want   accessExpect
	}{
		{"no authorization header", org, "", accessExpect{http.StatusUnauthorized, apiErrorAuthenticationRequired}},
		{"non-bearer scheme", org, "Basic dXNlcjpwYXNz", expectInvalidToken},
		{"bearer without token", org, "Bearer ", expectInvalidToken},
		{"garbage bearer token", org, "Bearer not-a-token", expectInvalidToken},
		{"unknown org slug", "/api/v1/orgs/no-such-org", "Bearer " + f.tokens["owner"], expectNotFound},
		{"non-member org slug", "/api/v1/orgs/" + f.otherOrg.Slug, "Bearer " + f.tokens["owner"], expectNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := newTestRequest(t, http.MethodGet, tc.path, nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			res := send(t, req, f.app.routes())
			if res.StatusCode != tc.want.status || res.ErrorCode() != tc.want.code {
				t.Fatalf("status = %d code = %q, want %d %q", res.StatusCode, res.ErrorCode(), tc.want.status, tc.want.code)
			}
		})
	}
}

func TestInvitationAcceptUnavailableCharacterization(t *testing.T) {
	t.Parallel()
	f := newAccessCharacterizationFixture(t)
	accept := func(plain string) testResponse {
		return send(t, newTestRequest(t, http.MethodPost, "/api/v1/invitations/"+plain+"/accept", map[string]any{"name": "Late Invitee", "password": "securepass99"}), f.app.routes())
	}

	t.Run("expired", func(t *testing.T) {
		_, plain := createCharacterizationInvitation(t, f.app, f.org.Slug, f.tokens["owner"], uniqueEmail(t, "gap-expired"))
		if _, err := testDB(f.app).NewUpdate().Model((*database.OrganizationInvitation)(nil)).
			Set("expires_at = ?", time.Now().Add(-time.Minute)).
			Where("token_hash = ?", token.Hash(plain)).Exec(context.Background()); err != nil {
			t.Fatal(err)
		}
		res := accept(plain)
		if res.StatusCode != http.StatusGone {
			t.Fatalf("status = %d, want 410, body %s", res.StatusCode, res.BodyBytes)
		}
		if got := res.errorField("message"); !strings.Contains(got, "expired") {
			t.Fatalf("message = %q, want an expiry message", got)
		}
		if res.ErrorCode() != apiErrorInvitationExpired {
			t.Fatalf("code = %q, want %q", res.ErrorCode(), apiErrorInvitationExpired)
		}
	})

	t.Run("revoked", func(t *testing.T) {
		id, plain := createCharacterizationInvitation(t, f.app, f.org.Slug, f.tokens["owner"], uniqueEmail(t, "gap-revoked"))
		del := send(t, newAuthRequest(t, http.MethodDelete, f.orgPath()+"/invitations/"+id, nil, f.tokens["owner"]), f.app.routes())
		if del.StatusCode != http.StatusNoContent {
			t.Fatalf("revoke status = %d", del.StatusCode)
		}
		res := accept(plain)
		if res.StatusCode != http.StatusNotFound || res.ErrorCode() != apiErrorNotFound {
			t.Fatalf("status = %d code = %q, want 404 %q, body %s", res.StatusCode, res.ErrorCode(), apiErrorNotFound, res.BodyBytes)
		}
	})
}

func TestOwnOrgAccessSessionRevocationCharacterization(t *testing.T) {
	t.Parallel()
	f := newAccessCharacterizationFixture(t)
	owner := f.tokens["owner"]
	sessions := f.orgPath() + "/members/" + strconv.FormatInt(f.owner.ID, 10) + "/sessions"

	if res := send(t, newAuthRequest(t, http.MethodGet, f.orgPath(), nil, owner), f.app.routes()); res.StatusCode != http.StatusOK {
		t.Fatalf("org read status = %d", res.StatusCode)
	}
	listed := send(t, newAuthRequest(t, http.MethodGet, sessions, nil, owner), f.app.routes())
	if listed.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d, body %s", listed.StatusCode, listed.BodyBytes)
	}
	items, _ := listed.BodyFields["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1: %s", len(items), listed.BodyBytes)
	}
	id, _ := items[0].(map[string]any)["id"].(string)
	if id == "" {
		t.Fatalf("session has no id: %s", listed.BodyBytes)
	}

	revoked := send(t, newAuthRequest(t, http.MethodDelete, sessions+"/"+id, nil, owner), f.app.routes())
	if revoked.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke status = %d, body %s", revoked.StatusCode, revoked.BodyBytes)
	}
	blocked := send(t, newAuthRequest(t, http.MethodGet, f.orgPath(), nil, owner), f.app.routes())
	if blocked.StatusCode != http.StatusForbidden {
		t.Fatalf("org read after revoke = %d, want 403", blocked.StatusCode)
	}
}

func TestMalformedBodyPrecedesAuthorizationCharacterization(t *testing.T) {
	t.Parallel()
	f := newAccessCharacterizationFixture(t)
	routes := []struct {
		name   string
		method string
		path   string
	}{
		{"create workspace", http.MethodPost, f.orgPath() + "/workspaces"},
		{"create invitation", http.MethodPost, f.orgPath() + "/invitations"},
		{"update workspace", http.MethodPatch, f.wsPath()},
	}
	for _, rt := range routes {
		t.Run(rt.name, func(t *testing.T) {
			do := func(token string) testResponse {
				req := httptest.NewRequest(rt.method, rt.path, strings.NewReader("{not json"))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+token)
				return send(t, req, f.app.routes())
			}
			unauthorized := do(f.tokens["member"])
			if unauthorized.StatusCode != http.StatusBadRequest || unauthorized.ErrorCode() != apiErrorBadRequest {
				t.Fatalf("unauthorized member = %d %q, want 400 %q, body %s", unauthorized.StatusCode, unauthorized.ErrorCode(), apiErrorBadRequest, unauthorized.BodyBytes)
			}
			authorized := do(f.tokens["owner"])
			if authorized.StatusCode != http.StatusBadRequest || authorized.ErrorCode() != apiErrorBadRequest {
				t.Fatalf("owner = %d %q, want 400 %q", authorized.StatusCode, authorized.ErrorCode(), apiErrorBadRequest)
			}
		})
	}
}
