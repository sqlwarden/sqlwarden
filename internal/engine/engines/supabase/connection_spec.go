package supabase

import (
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/engines/postgres"
)

var (
	_ engine.ConnectionSpec      = (*driver)(nil)
	_ engine.LegacyDSNNormalizer = (*driver)(nil)
)

// Fields implements [engine.ConnectionSpec].
func (*driver) Fields() []engine.FieldSpec {
	return postgres.ConnectionFields("5432", true, "postgres", "postgres")
}

// BuildDSN implements [engine.ConnectionSpec].
func (*driver) BuildDSN(params engine.Params, secrets engine.Secrets) (string, error) {
	return postgres.BuildConnectionDSN(params, secrets, true)
}

// ParseDSN implements [engine.ConnectionSpec].
func (*driver) ParseDSN(dsn string) (engine.Params, engine.Secrets, error) {
	return postgres.ParseConnectionDSN(dsn, "5432")
}

// LegacyTLSMode implements [engine.LegacyTLSMapper].
func (*driver) LegacyTLSMode(native string) engine.TLSMode { return postgres.LegacyTLSMode(native) }

// NormalizeLegacyDSN implements [engine.LegacyDSNNormalizer].
func (*driver) NormalizeLegacyDSN(params engine.Params, secrets engine.Secrets) (engine.Params, engine.Secrets) {
	return postgres.NormalizeLegacyDSN(params), secrets
}
