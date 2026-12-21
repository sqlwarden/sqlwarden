package neon_test

import (
	"testing"

	"github.com/sqlwarden/internal/engine"
	_ "github.com/sqlwarden/internal/engine/engines/neon"
)

func TestNormalizeLegacyDSN(t *testing.T) {
	spec, ok := engine.ConnectionSpecFor("neon")
	if !ok {
		t.Fatal("neon has no connection spec")
	}
	normalizer, ok := spec.(engine.LegacyDSNNormalizer)
	if !ok {
		t.Fatal("neon does not implement LegacyDSNNormalizer")
	}

	got, _ := normalizer.NormalizeLegacyDSN(engine.Params{"host": "h", "username": "app"}, engine.Secrets{})
	if got["database"] != "app" {
		t.Fatalf("database = %q, want the user name", got["database"])
	}

	got, _ = normalizer.NormalizeLegacyDSN(engine.Params{"host": "h", "username": "app", "database": "neondb"}, engine.Secrets{})
	if got["database"] != "neondb" {
		t.Fatalf("database = %q, want it unchanged", got["database"])
	}
}
