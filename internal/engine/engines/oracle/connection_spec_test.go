package oracle_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/connectionspectest"
	_ "github.com/sqlwarden/internal/engine/engines/oracle"
)

func TestConnectionSpec(t *testing.T) {
	connectionspectest.Run(t, connectionspectest.Case{
		Driver:          "oracle",
		Params:          engine.Params{"host": "oracle.example.com", "port": "1521", "serviceName": "ORCLPDB1", "username": "system"},
		Secrets:         engine.Secrets{"password": "ora@secret"},
		LegacyTLSDSN:    "oracle://system:secret@oracle.example.com:1521/ORCLPDB1?SSL=enable",
		ExpectedTLSMode: "enable",
	})
}

func TestConnectionSpecParseLegacyDSN(t *testing.T) {
	spec, ok := engine.ConnectionSpecFor("oracle")
	if !ok {
		t.Fatal("oracle ConnectionSpec not found")
	}
	params, secrets, err := spec.ParseDSN("oracle://system:secret@oracle.example.com/ORCLPDB1?ssl=true")
	if err != nil {
		t.Fatalf("ParseDSN: %v", err)
	}
	want := engine.Params{"host": "oracle.example.com", "port": "1521", "serviceName": "ORCLPDB1", "username": "system", "tls_mode": "true"}
	if !reflect.DeepEqual(params, want) {
		t.Errorf("params = %#v, want %#v", params, want)
	}
	if !reflect.DeepEqual(secrets, engine.Secrets{"password": "secret"}) {
		t.Errorf("secrets = %#v", secrets)
	}
}

func TestConnectionSpecRejectsLegacyDSNOptions(t *testing.T) {
	spec, ok := engine.ConnectionSpecFor("oracle")
	if !ok {
		t.Fatal("oracle ConnectionSpec not found")
	}
	for dsn, naming := range map[string]string{
		"oracle://system:secret@oracle.example.com/ORCLPDB1?TRACE+FILE=topvalue": "TRACE FILE",
		"oracle://system:secret@oracle.example.com/ORCLPDB1?SSL=true&ssl=false":  "SSL",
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

func TestConnectionSpecSSLModes(t *testing.T) {
	spec, ok := engine.ConnectionSpecFor("oracle")
	if !ok {
		t.Fatal("oracle ConnectionSpec not found")
	}
	mapper := spec.(engine.LegacyTLSMapper)
	cases := map[string]engine.TLSMode{
		"false": engine.TLSModeDisable, "disable": engine.TLSModeDisable, "no": engine.TLSModeDisable,
		"true": engine.TLSModeRequire, "enable": engine.TLSModeRequire,
	}
	for native, want := range cases {
		params, _, err := spec.ParseDSN("oracle://system@oracle.example.com/ORCLPDB1?SSL=" + native)
		if err != nil {
			t.Fatalf("ParseDSN(SSL=%s): %v", native, err)
		}
		if got := mapper.LegacyTLSMode(params["tls_mode"]); got != want {
			t.Errorf("SSL=%s: LegacyTLSMode = %q, want %q", native, got, want)
		}
	}
}
