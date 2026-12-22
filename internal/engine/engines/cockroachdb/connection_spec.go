package cockroachdb

import (
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/engines/postgres"
)

var _ engine.ConnectionSpec = (*driver)(nil)

// Fields implements [engine.ConnectionSpec].
func (*driver) Fields() []engine.FieldSpec {
	return postgres.ConnectionFields("26257", false, "", "")
}

// BuildDSN implements [engine.ConnectionSpec].
func (*driver) BuildDSN(params engine.Params, secrets engine.Secrets) (string, error) {
	return postgres.BuildConnectionDSN(params, secrets, false)
}

// ParseDSN implements [engine.ConnectionSpec].
func (*driver) ParseDSN(dsn string) (engine.Params, engine.Secrets, error) {
	return postgres.ParseConnectionDSN(dsn, "26257")
}

// LegacyTLSMode implements [engine.LegacyTLSMapper].
func (*driver) LegacyTLSMode(native string) engine.TLSMode { return postgres.LegacyTLSMode(native) }
