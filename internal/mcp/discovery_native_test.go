package mcp

import (
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/catalog"
	_ "github.com/sqlwarden/internal/engine/engines/oracle"
	_ "github.com/sqlwarden/internal/engine/engines/postgres"
)

func TestOneShotNativeDiscoveryDoesNotOfferPersistentSession(t *testing.T) {
	for _, tc := range []struct {
		driver string
		open   bool
	}{
		{"oracle", false},
		{"postgres", true},
	} {
		tools, managed := availableTools([]catalog.ConnectionLabel{{Driver: tc.driver, Operations: []string{access.PermConnExecute}, NativeExecution: true}})
		if !tools[nativeName] || tools[openSessionName] != tc.open || managed {
			t.Errorf("%s: execute=%v, open=%v, managed=%v", tc.driver, tools[nativeName], tools[openSessionName], managed)
		}
	}
}
