package credentials

import (
	"encoding/json"
	"testing"

	"github.com/sqlwarden/internal/engine"
)

func TestSplitLegacyRejectsDSNThatCannotRoundTrip(t *testing.T) {
	_, err := splitLegacy(engine.ConnectionSpecFor, "sqlite", "file:/data/report%231.db", TLSDocument{}, false, SSHDocument{}, false)
	if err == nil {
		t.Fatal("a path that BuildDSN rejects must not convert")
	}
}

func TestSplitLegacyDefaultsDatabaseToUserWhenAbsent(t *testing.T) {
	got, err := splitLegacy(engine.ConnectionSpecFor, "neon", "postgres://app:pw@ep-x.neon.tech/?sslmode=require", TLSDocument{}, false, SSHDocument{}, false)
	if err != nil {
		t.Fatal(err)
	}
	var params map[string]string
	if err := json.Unmarshal(got.params, &params); err != nil {
		t.Fatal(err)
	}
	if params["database"] != "app" {
		t.Fatalf("params = %v, want database filled with the user", params)
	}
}
