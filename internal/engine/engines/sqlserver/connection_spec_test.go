package sqlserver_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/connectionspectest"
	_ "github.com/sqlwarden/internal/engine/engines/sqlserver"
)

func TestConnectionSpec(t *testing.T) {
	connectionspectest.Run(t, connectionspectest.Case{
		Driver:          "sqlserver",
		Params:          engine.Params{"host": "sql.example.com", "port": "1433", "database": "app db", "username": "sa"},
		Secrets:         engine.Secrets{"password": "sql@secret"},
		LegacyTLSDSN:    "sqlserver://sa:secret@sql.example.com:1433?database=app&encrypt=true",
		ExpectedTLSMode: "true",
	})
}

func TestConnectionSpecAlias(t *testing.T) {
	if _, ok := engine.ConnectionSpecFor("mssql"); !ok {
		t.Fatal("mssql alias did not resolve a ConnectionSpec")
	}
}

func TestConnectionSpecParseLegacyDSN(t *testing.T) {
	spec, ok := engine.ConnectionSpecFor("sqlserver")
	if !ok {
		t.Fatal("sqlserver ConnectionSpec not found")
	}
	cases := []struct {
		name       string
		dsn        string
		wantParams engine.Params
	}{
		{
			name:       "lowercase_keys",
			dsn:        "sqlserver://sa:secret@sql.example.com:1433?database=app&encrypt=disable",
			wantParams: engine.Params{"host": "sql.example.com", "port": "1433", "database": "app", "username": "sa", "tls_mode": "disable"},
		},
		{
			name:       "keys_match_case_insensitively",
			dsn:        "sqlserver://sa:secret@sql.example.com?Database=app&Encrypt=true",
			wantParams: engine.Params{"host": "sql.example.com", "port": "1433", "database": "app", "username": "sa", "tls_mode": "true"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params, secrets, err := spec.ParseDSN(tc.dsn)
			if err != nil {
				t.Fatalf("ParseDSN: %v", err)
			}
			if !reflect.DeepEqual(params, tc.wantParams) {
				t.Errorf("params = %#v, want %#v", params, tc.wantParams)
			}
			if !reflect.DeepEqual(secrets, engine.Secrets{"password": "secret"}) {
				t.Errorf("secrets = %#v", secrets)
			}
		})
	}
}

func TestConnectionSpecRejectsLegacyDSNOptions(t *testing.T) {
	spec, ok := engine.ConnectionSpecFor("sqlserver")
	if !ok {
		t.Fatal("sqlserver ConnectionSpec not found")
	}
	for dsn, naming := range map[string]string{
		"sqlserver://sa:secret@sql.example.com?database=app&TrustServerCertificate=topvalue": "TrustServerCertificate",
		"sqlserver://sa:secret@sql.example.com?database=a&Database=b":                        "database",
	} {
		_, _, err := spec.ParseDSN(dsn)
		if err == nil {
			t.Fatalf("ParseDSN accepted %q", dsn)
		}
		if !strings.Contains(err.Error(), naming) {
			t.Errorf("error %q does not name %q", err, naming)
		}
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "topvalue") {
			t.Error("ParseDSN error echoed a connection value")
		}
	}
}

func TestConnectionSpecEncryptModes(t *testing.T) {
	spec, ok := engine.ConnectionSpecFor("sqlserver")
	if !ok {
		t.Fatal("sqlserver ConnectionSpec not found")
	}
	mapper := spec.(engine.LegacyTLSMapper)
	cases := map[string]engine.TLSMode{
		"disable": engine.TLSModeDisable, "false": engine.TLSModeDisable, "no": engine.TLSModeDisable,
		"f": engine.TLSModeDisable, "0": engine.TLSModeDisable,
		"true": engine.TLSModeVerifyFull, "strict": engine.TLSModeVerifyFull, "yes": engine.TLSModeVerifyFull,
		"t": engine.TLSModeVerifyFull, "1": engine.TLSModeVerifyFull,
		"mandatory": engine.TLSModeRequire,
	}
	for native, want := range cases {
		params, _, err := spec.ParseDSN("sqlserver://sa@sql.example.com?encrypt=" + native)
		if err != nil {
			t.Fatalf("ParseDSN(encrypt=%s): %v", native, err)
		}
		if got := mapper.LegacyTLSMode(params["tls_mode"]); got != want {
			t.Errorf("encrypt=%s: LegacyTLSMode = %q, want %q", native, got, want)
		}
	}
}
