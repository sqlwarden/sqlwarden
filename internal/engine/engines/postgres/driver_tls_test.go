package postgres

import (
	"slices"
	"testing"

	"github.com/sqlwarden/internal/engine"
)

func TestPostgresTLSSpec(t *testing.T) {
	spec := (&Driver{}).TLSSpec()
	if !slices.Equal(spec.Modes, []engine.TLSMode{
		engine.TLSModeDisable, engine.TLSModePrefer, engine.TLSModeRequire,
		engine.TLSModeVerifyCA, engine.TLSModeVerifyFull,
	}) || !spec.SupportsCABundle || !spec.SupportsClientCert || !spec.SupportsServerName {
		t.Fatalf("unexpected spec: %+v", spec)
	}
}

func TestPostgresBuildPgxConfigAppliesStructuredTLS(t *testing.T) {
	cfg := engine.ConnectionConfig{
		DSN: "postgres://u:p@127.0.0.1:5432/db?sslmode=require",
		TLS: &engine.TLSConfig{Mode: engine.TLSModeVerifyFull, ServerName: "override.example"},
	}
	pgxCfg, err := buildPgxConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if pgxCfg.TLSConfig == nil {
		t.Fatal("want TLSConfig set from structured material")
	}
	// Our structured config wins over the DSN's sslmode=require: verify-full
	// means stdlib verification stays on and our ServerName override is kept.
	if pgxCfg.TLSConfig.InsecureSkipVerify {
		t.Fatal("verify-full: want InsecureSkipVerify=false")
	}
	if pgxCfg.TLSConfig.ServerName != "override.example" {
		t.Fatalf("ServerName=%q, want override.example", pgxCfg.TLSConfig.ServerName)
	}
	if _, ok := pgxCfg.RuntimeParams["sslmode"]; ok {
		t.Fatal("want sslmode stripped from RuntimeParams")
	}
}

func TestPostgresBuildPgxConfigServerNameDefaultsToHost(t *testing.T) {
	pgxCfg, err := buildPgxConfig(engine.ConnectionConfig{
		DSN: "postgres://u:p@db.internal:5432/db",
		TLS: &engine.TLSConfig{Mode: engine.TLSModeRequire},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pgxCfg.TLSConfig.ServerName != "db.internal" {
		t.Fatalf("ServerName=%q, want db.internal", pgxCfg.TLSConfig.ServerName)
	}
}

func TestPostgresBuildPgxConfigNoTLS(t *testing.T) {
	if _, err := buildPgxConfig(engine.ConnectionConfig{DSN: "postgres://u:p@127.0.0.1:5432/db"}); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresBuildPgxConfigExplicitDisableForcesPlaintext(t *testing.T) {
	pgxCfg, err := buildPgxConfig(engine.ConnectionConfig{
		DSN: "postgres://u:p@127.0.0.1:5432/db",
		TLS: &engine.TLSConfig{Mode: engine.TLSModeDisable},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pgxCfg.TLSConfig != nil {
		t.Fatalf("want TLSConfig nil for explicit disable, got %+v", pgxCfg.TLSConfig)
	}
	if len(pgxCfg.Fallbacks) != 0 {
		t.Fatalf("want no TLS fallbacks for explicit disable, got %+v", pgxCfg.Fallbacks)
	}
	if _, ok := pgxCfg.RuntimeParams["sslmode"]; ok {
		t.Fatal("want sslmode stripped from RuntimeParams")
	}
}

func TestPostgresBuildPgxConfigVerifiedModesHaveNoPlaintextFallback(t *testing.T) {
	for _, mode := range []engine.TLSMode{engine.TLSModeRequire, engine.TLSModeVerifyCA, engine.TLSModeVerifyFull} {
		t.Run(string(mode), func(t *testing.T) {
			// No sslmode in the DSN makes pgx default to prefer, which adds
			// a plaintext fallback that must not survive structured TLS.
			pgxCfg, err := buildPgxConfig(engine.ConnectionConfig{
				DSN: "postgres://u:p@db.internal:5432/db",
				TLS: &engine.TLSConfig{Mode: mode},
			})
			if err != nil {
				t.Fatal(err)
			}
			if pgxCfg.TLSConfig == nil {
				t.Fatal("want TLSConfig set")
			}
			if len(pgxCfg.Fallbacks) != 0 {
				t.Fatalf("want no fallbacks for %s, got %+v", mode, pgxCfg.Fallbacks)
			}
		})
	}
}

func TestPostgresBuildPgxConfigPreferFallsBackToPlaintext(t *testing.T) {
	pgxCfg, err := buildPgxConfig(engine.ConnectionConfig{
		DSN: "postgres://u:p@db.internal:6543/db?sslmode=disable",
		TLS: &engine.TLSConfig{Mode: engine.TLSModePrefer},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pgxCfg.TLSConfig == nil || !pgxCfg.TLSConfig.InsecureSkipVerify {
		t.Fatalf("prefer: want an unverified TLS first attempt, got %+v", pgxCfg.TLSConfig)
	}
	if pgxCfg.TLSConfig.ServerName != "db.internal" {
		t.Fatalf("ServerName=%q, want db.internal", pgxCfg.TLSConfig.ServerName)
	}
	if len(pgxCfg.Fallbacks) != 1 {
		t.Fatalf("prefer: want one fallback, got %+v", pgxCfg.Fallbacks)
	}
	fallback := pgxCfg.Fallbacks[0]
	if fallback.TLSConfig != nil || fallback.Host != "db.internal" || fallback.Port != 6543 {
		t.Fatalf("prefer: want plaintext fallback to db.internal:6543, got %+v", fallback)
	}
	if _, ok := pgxCfg.RuntimeParams["sslmode"]; ok {
		t.Fatal("want sslmode stripped from RuntimeParams")
	}
}
