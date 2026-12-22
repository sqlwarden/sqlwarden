package mariadb

import (
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/engines/mysql"
)

var _ engine.ConnectionSpec = (*driver)(nil)

// Fields implements [engine.ConnectionSpec].
func (*driver) Fields() []engine.FieldSpec { return mysql.ConnectionFields("3306") }

// BuildDSN implements [engine.ConnectionSpec].
func (*driver) BuildDSN(params engine.Params, secrets engine.Secrets) (string, error) {
	return mysql.BuildConnectionDSN(params, secrets)
}

// ParseDSN implements [engine.ConnectionSpec].
func (*driver) ParseDSN(dsn string) (engine.Params, engine.Secrets, error) {
	return mysql.ParseConnectionDSN(dsn, "3306")
}

// LegacyTLSMode implements [engine.LegacyTLSMapper].
func (*driver) LegacyTLSMode(native string) engine.TLSMode { return mysql.LegacyTLSMode(native) }
