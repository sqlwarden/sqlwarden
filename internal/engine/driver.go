package engine

import (
	"context"
	"net"

	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/result"
)

// Driver is the connection capability every engine must implement. An engine
// type also implements whichever optional capability interfaces it supports
// (classifier.Classifier, parser.Parser, rewriter.Rewriter, completion.Completer,
// metadata.SchemaInspector, cursor.QueryCursorDriver, ddl.Executor, and
// statement.Generator), resolved by type assertion.
type Driver interface {
	// Connect opens the target described by cfg. It is called once, before any
	// other method that uses the connection.
	Connect(ctx context.Context, cfg ConnectionConfig) error
	// Ping checks that the target still answers.
	Ping(ctx context.Context) error
	// Close releases the connection. End an open transaction first, because
	// Close does not.
	Close() error
	// Query runs a statement that returns rows and reads all of them.
	Query(ctx context.Context, sql string, args ...any) (*result.ResultSet, error)
	// Execute runs a statement for its effect and returns the affected row
	// count. Rows that the statement returns are discarded.
	Execute(ctx context.Context, sql string, args ...any) (*result.ResultSet, error)
	// Dialect returns the SQL dialect of the engine. Compatible engines share one:
	// Neon reports the PostgreSQL dialect.
	Dialect() Dialect
}

// Dialect identifies the SQL grammar and quoting of an engine. It is not the
// registry key, which is the EngineID: Neon and Supabase both use
// DialectPostgres.
type Dialect string

// The dialects SQLWarden ships engines for.
const (
	DialectPostgres    Dialect = "postgres"
	DialectMySQL       Dialect = "mysql"
	DialectMariaDB     Dialect = "mariadb"
	DialectCockroachDB Dialect = "cockroachdb"
	DialectSQLite      Dialect = "sqlite"
	DialectOracle      Dialect = "oracle"
	DialectSQLServer   Dialect = "sqlserver"
)

// ConnectionConfig holds the configuration an engine needs to open a connection.
type ConnectionConfig struct {
	DSN            string
	Driver         string
	MaxResultRows  int
	MaxResultBytes int64
	DefaultScope   metadata.ScopePath
	// Native allows an opted-in engine to configure its private native transport.
	Native bool
	// TLS carries structured TLS material for network engines. Nil means no
	// explicit TLS configuration.
	TLS *TLSConfig
	// SSHDialer, when non-nil, is the context dialer a network engine must
	// route its TCP transport through (SSH tunnel). It composes with TLS: the
	// DB TLS handshake still targets the real ServerName, never the bastion.
	SSHDialer func(ctx context.Context, network, addr string) (net.Conn, error)
}

// NormalizeName returns the canonical engine name for a user-facing name or
// known alias ("postgresql" -> "postgres", "sqlite3" -> "sqlite"). MariaDB is
// its own registered engine, not an alias of "mysql" — a connection
// configured with the "mysql" engine against a MariaDB server keeps working
// (MariaDB is MySQL-wire-compatible), but only the "mariadb" engine reports
// MariaDB's own capabilities (native sequences, branding).
func NormalizeName(name string) string {
	switch name {
	case "postgresql":
		return "postgres"
	case "sqlite3":
		return "sqlite"
	case "mssql":
		return "sqlserver"
	default:
		return name
	}
}
