package postgres_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/connectionspectest"
	_ "github.com/sqlwarden/internal/engine/engines/postgres"
)

func TestConnectionSpec(t *testing.T) {
	connectionspectest.Run(t, connectionspectest.Case{
		Driver: "postgres",
		Params: engine.Params{
			"host": "db.example.com", "port": "5432", "database": "app db", "username": "app user",
		},
		Secrets:         engine.Secrets{"password": "p@ss:/ word"},
		LegacyTLSDSN:    "postgresql://app:secret@db.example.com:5432/app?sslmode=verify-full",
		ExpectedTLSMode: "verify-full",
	})
}

func TestConnectionSpecAlias(t *testing.T) {
	if _, ok := engine.ConnectionSpecFor("postgresql"); !ok {
		t.Fatal("postgresql alias did not resolve a ConnectionSpec")
	}
}

func TestConnectionSpecParseLegacyDSN(t *testing.T) { //nolint:funlen // declarative table of DSNs and their parsed values
	spec, ok := engine.ConnectionSpecFor("postgres")
	if !ok {
		t.Fatal("postgres ConnectionSpec not found")
	}
	cases := []struct {
		name        string
		dsn         string
		wantParams  engine.Params
		wantSecrets engine.Secrets
	}{
		{
			name:        "uri",
			dsn:         "postgresql://app:secret@db.example.com:6543/app",
			wantParams:  engine.Params{"host": "db.example.com", "port": "6543", "database": "app", "username": "app"},
			wantSecrets: engine.Secrets{"password": "secret"},
		},
		{
			name:        "uri_default_port",
			dsn:         "postgres://app@db.example.com/app",
			wantParams:  engine.Params{"host": "db.example.com", "port": "5432", "database": "app", "username": "app"},
			wantSecrets: engine.Secrets{},
		},
		{
			name: "uri_query_keywords_override_authority",
			dsn:  "postgresql://ignored@placeholder/ignored?host=db.example.com&port=6000&user=app&password=s3cret&dbname=reports&sslmode=require",
			wantParams: engine.Params{
				"host": "db.example.com", "port": "6000", "database": "reports", "username": "app", "tls_mode": "require",
			},
			wantSecrets: engine.Secrets{"password": "s3cret"},
		},
		{
			name: "uri_user_only_in_query",
			dsn:  "postgresql://db.example.com/app?user=app",
			wantParams: engine.Params{
				"host": "db.example.com", "port": "5432", "database": "app", "username": "app",
			},
			wantSecrets: engine.Secrets{},
		},
		{
			name: "keyword",
			dsn:  "host=db.example.com port=6543 user=app password=secret dbname=app sslmode=verify-full",
			wantParams: engine.Params{
				"host": "db.example.com", "port": "6543", "database": "app", "username": "app", "tls_mode": "verify-full",
			},
			wantSecrets: engine.Secrets{"password": "secret"},
		},
		{
			name:        "keyword_default_port_no_database",
			dsn:         "host=db.example.com user=app",
			wantParams:  engine.Params{"host": "db.example.com", "port": "5432", "database": "", "username": "app"},
			wantSecrets: engine.Secrets{},
		},
		{
			name: "keyword_spaces_around_equals_and_extra_whitespace",
			dsn:  "  host = db.example.com\tport =5432\n user= app  dbname = app ",
			wantParams: engine.Params{
				"host": "db.example.com", "port": "5432", "database": "app", "username": "app",
			},
			wantSecrets: engine.Secrets{},
		},
		{
			name: "keyword_quoted_values",
			dsn:  `host='db.example.com' port='5433' user='app user' password='p=ss word' dbname='my db'`,
			wantParams: engine.Params{
				"host": "db.example.com", "port": "5433", "database": "my db", "username": "app user",
			},
			wantSecrets: engine.Secrets{"password": "p=ss word"},
		},
		{
			name: "keyword_quoted_escapes",
			dsn:  `host=db.example.com user=app password='it\'s a \\ secret' dbname=''`,
			wantParams: engine.Params{
				"host": "db.example.com", "port": "5432", "database": "", "username": "app",
			},
			wantSecrets: engine.Secrets{"password": `it's a \ secret`},
		},
		{
			name: "keyword_unquoted_escapes",
			dsn:  `host=db.example.com user=app password=a\ b\\c`,
			wantParams: engine.Params{
				"host": "db.example.com", "port": "5432", "database": "", "username": "app",
			},
			wantSecrets: engine.Secrets{"password": `a b\c`},
		},
		{
			name: "keyword_repeated_key_keeps_last",
			dsn:  "host=first.example.com host=db.example.com user=app",
			wantParams: engine.Params{
				"host": "db.example.com", "port": "5432", "database": "", "username": "app",
			},
			wantSecrets: engine.Secrets{},
		},
		{
			name: "keyword_ipv6_host",
			dsn:  "host=2001:db8::1 user=app",
			wantParams: engine.Params{
				"host": "2001:db8::1", "port": "5432", "database": "", "username": "app",
			},
			wantSecrets: engine.Secrets{},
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
			if !reflect.DeepEqual(secrets, tc.wantSecrets) {
				t.Errorf("secrets = %#v, want %#v", secrets, tc.wantSecrets)
			}
			delete(params, "tls_mode")
			dsn, err := spec.BuildDSN(params, secrets)
			if err != nil {
				t.Fatalf("BuildDSN: %v", err)
			}
			rebuilt, resealed, err := spec.ParseDSN(dsn)
			if err != nil {
				t.Fatalf("ParseDSN(BuildDSN): %v", err)
			}
			if !reflect.DeepEqual(rebuilt, params) || !reflect.DeepEqual(resealed, secrets) {
				t.Errorf("round trip = %#v %#v, want %#v %#v", rebuilt, resealed, params, secrets)
			}
		})
	}
}

func TestConnectionSpecRejectsLegacyDSN(t *testing.T) {
	spec, ok := engine.ConnectionSpecFor("postgres")
	if !ok {
		t.Fatal("postgres ConnectionSpec not found")
	}
	cases := []struct {
		name    string
		dsn     string
		naming  string
		secrets []string
	}{
		{name: "uri_empty_username", dsn: "postgresql://:topsecret@db.example.com/app", secrets: []string{"topsecret"}},
		{name: "uri_no_user", dsn: "postgresql://db.example.com/app"},
		{name: "keyword_empty_username", dsn: "host=db.example.com user='' password=topsecret", secrets: []string{"topsecret"}},
		{name: "keyword_no_user", dsn: "host=db.example.com password=topsecret", secrets: []string{"topsecret"}},
		{name: "keyword_no_host", dsn: "user=app password=topsecret", secrets: []string{"topsecret"}},
		{name: "keyword_unix_socket", dsn: "host=/var/run/postgresql user=app"},
		{name: "keyword_multiple_hosts", dsn: "host=a.example.com,b.example.com user=app"},
		{name: "uri_multiple_hosts", dsn: "postgresql://app@a.example.com:5432,b.example.com:5432/app"},
		{name: "keyword_bad_port", dsn: "host=db.example.com port=abc user=app"},
		{name: "keyword_port_out_of_range", dsn: "host=db.example.com port=70000 user=app"},
		{name: "keyword_missing_equals", dsn: "host=db.example.com user"},
		{name: "keyword_space_in_key", dsn: "host db.example.com user=app"},
		{name: "keyword_text_after_quote", dsn: "host=db.example.com user=app password='top''secret'", secrets: []string{"top"}},
		{name: "keyword_unterminated_quote", dsn: "host=db.example.com user=app password='topsecret", secrets: []string{"topsecret"}},
		{name: "keyword_unsupported_option", dsn: "host=db.example.com user=app connect_timeout=topsecret", naming: "connect_timeout", secrets: []string{"topsecret"}},
		{name: "uri_unsupported_option", dsn: "postgresql://app@db.example.com/app?application_name=topsecret", naming: "application_name", secrets: []string{"topsecret"}},
		{name: "keyword_sslrootcert", dsn: "host=db.example.com user=app sslmode=verify-ca sslrootcert=/etc/ca.pem", naming: "sslrootcert"},
		{name: "empty", dsn: ""},
		{name: "whitespace", dsn: "   "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := spec.ParseDSN(tc.dsn)
			if err == nil {
				t.Fatal("ParseDSN accepted the connection string")
			}
			if tc.naming != "" && !strings.Contains(err.Error(), tc.naming) {
				t.Errorf("error %q does not name %q", err, tc.naming)
			}
			for _, secret := range tc.secrets {
				if strings.Contains(err.Error(), secret) {
					t.Error("ParseDSN error echoed a connection value")
				}
			}
		})
	}
}

func TestConnectionSpecSSLModes(t *testing.T) {
	spec, ok := engine.ConnectionSpecFor("postgres")
	if !ok {
		t.Fatal("postgres ConnectionSpec not found")
	}
	mapper, ok := spec.(engine.LegacyTLSMapper)
	if !ok {
		t.Fatal("postgres ConnectionSpec does not map legacy TLS modes")
	}
	cases := []struct {
		sslmode string
		want    engine.TLSMode
	}{
		{"disable", engine.TLSModeDisable},
		{"allow", engine.TLSModePrefer},
		{"prefer", engine.TLSModePrefer},
		{"require", engine.TLSModeRequire},
		{"verify-ca", engine.TLSModeVerifyCA},
		{"verify-full", engine.TLSModeVerifyFull},
		{"VERIFY-FULL", engine.TLSModeVerifyFull},
	}
	for _, tc := range cases {
		for _, dsn := range []string{
			"postgresql://app@db.example.com/app?sslmode=" + tc.sslmode,
			"host=db.example.com user=app dbname=app sslmode=" + tc.sslmode,
		} {
			t.Run(dsn, func(t *testing.T) {
				params, _, err := spec.ParseDSN(dsn)
				if err != nil {
					t.Fatalf("ParseDSN: %v", err)
				}
				if params["tls_mode"] != tc.sslmode {
					t.Fatalf("tls_mode = %q, want %q", params["tls_mode"], tc.sslmode)
				}
				if got := mapper.LegacyTLSMode(params["tls_mode"]); got != tc.want {
					t.Errorf("LegacyTLSMode(%q) = %q, want %q", tc.sslmode, got, tc.want)
				}
			})
		}
	}
}
