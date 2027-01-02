package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/identity"
)

type failingVerifier struct{}

func (failingVerifier) Verify(context.Context, string) (identity.VerifiedToken, bool, error) {
	return identity.VerifiedToken{}, true, errors.New("sensitive store failure")
}

func TestAuthenticationErrors(t *testing.T) {
	h := NewHandler(Config{
		Authentication: identity.MCPAuthentication{Verifiers: []identity.TokenVerifier{failingVerifier{}}},
		Attributes:     func(*http.Request) access.RequestAttributes { return access.RequestAttributes{} },
	})
	for _, tc := range []struct {
		header string
		status int
		code   string
	}{
		{"", 401, "authentication_required"},
		{"Bearer sensitive-token", 503, "service_unavailable"},
	} {
		req := httptest.NewRequest("POST", "/mcp", nil)
		req.Header.Set("Authorization", tc.header)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.code) || strings.Contains(rec.Body.String(), "sensitive") {
			t.Fatal("unsafe authentication error", rec.Code)
		}
	}
}
