package supabase_test

import (
	"testing"

	"github.com/sqlwarden/internal/engine"
	_ "github.com/sqlwarden/internal/engine/engines/supabase"
)

func TestNormalizeLegacyDSN(t *testing.T) {
	spec, ok := engine.ConnectionSpecFor("supabase")
	if !ok {
		t.Fatal("supabase has no connection spec")
	}
	normalizer, ok := spec.(engine.LegacyDSNNormalizer)
	if !ok {
		t.Fatal("supabase does not implement LegacyDSNNormalizer")
	}

	got, _ := normalizer.NormalizeLegacyDSN(engine.Params{"host": "h", "username": "app"}, engine.Secrets{})
	if got["database"] != "app" {
		t.Fatalf("database = %q, want the user name", got["database"])
	}

	got, _ = normalizer.NormalizeLegacyDSN(engine.Params{"host": "h", "username": "app", "database": "appdb"}, engine.Secrets{})
	if got["database"] != "appdb" {
		t.Fatalf("database = %q, want it unchanged", got["database"])
	}
}
