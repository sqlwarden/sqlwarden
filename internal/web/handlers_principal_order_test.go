package web

import (
	"net/http"
	"testing"
)

// Org outsiders must learn nothing about a route's request shape: a malformed
// body from them is a 404 like any other request, never a 400.
func TestMalformedBodiesFromOrgOutsidersAreNotFound(t *testing.T) {
	t.Parallel()
	malformedName := func(*accessCharacterizationFixture) map[string]any { return map[string]any{"name": 123} }
	expectBadRequest := accessExpect{http.StatusBadRequest, apiErrorBadRequest}
	outsiders := []accessCase{
		{name: "non-member of org", who: "nonMember", want: expectNotFound},
		{name: "member of another org", who: "otherOwner", want: expectNotFound},
		{name: "no authorization header", who: "anonymous", want: accessExpect{http.StatusUnauthorized, apiErrorAuthenticationRequired}},
	}

	routes := []accessRoute{
		{
			name: "update org", method: http.MethodPatch, skipStandard: true,
			path:  func(f *accessCharacterizationFixture) string { return f.orgPath() },
			body:  malformedName,
			extra: outsiders,
			allow: expectBadRequest,
		},
		{
			name: "create team", method: http.MethodPost, skipStandard: true,
			path:  func(f *accessCharacterizationFixture) string { return f.orgPath() + "/teams" },
			body:  malformedName,
			extra: outsiders,
			allow: expectBadRequest,
		},
		{
			name: "create shared workspace file", method: http.MethodPost, skipStandard: true,
			path:  func(f *accessCharacterizationFixture) string { return f.wsPath() + "/files/shared" },
			body:  malformedName,
			extra: outsiders,
			allow: expectBadRequest,
		},
		{
			name: "grant workspace policy", method: http.MethodPost, skipStandard: true,
			path: func(f *accessCharacterizationFixture) string { return f.wsPath() + "/policies" },
			body: func(*accessCharacterizationFixture) map[string]any {
				return map[string]any{"role_id": "not-a-number"}
			},
			extra: outsiders,
			allow: expectBadRequest,
		},
		{
			name: "create workspace role", method: http.MethodPost, skipStandard: true,
			path:  func(f *accessCharacterizationFixture) string { return f.wsPath() + "/roles" },
			body:  malformedName,
			extra: outsiders,
			allow: expectBadRequest,
		},
	}
	runAccessCharacterization(t, newAccessCharacterizationFixture, routes)
}
