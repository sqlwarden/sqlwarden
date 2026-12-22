package postgres

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/sqlwarden/internal/engine"
)

var _ engine.ConnectionSpec = (*Driver)(nil)

// ConnectionFields returns PostgreSQL-wire connection fields with the supplied
// engine defaults. Compatible engines use it while retaining their own driver
// method sets and registration identities.
func ConnectionFields(defaultPort string, databaseRequired bool, databaseDefault, usernameDefault string) []engine.FieldSpec {
	databaseLabel := "Database"
	if !databaseRequired {
		databaseLabel = "Database (optional)"
	}
	return []engine.FieldSpec{
		{Key: "host", Label: "Host", Type: engine.FieldTypeString, Required: true},
		{Key: "port", Label: "Port", Type: engine.FieldTypeInt, Required: true, Default: defaultPort},
		{Key: "database", Label: databaseLabel, Type: engine.FieldTypeString, Required: databaseRequired, Default: databaseDefault, NonNetwork: true},
		{Key: "username", Label: "Username", Type: engine.FieldTypeString, Required: true, Default: usernameDefault, NonNetwork: true},
		{Key: "password", Label: "Password", Type: engine.FieldTypeString, Secret: true},
	}
}

// BuildConnectionDSN builds the URL form accepted by pgx without emitting TLS
// parameters, which are applied later from engine.ConnectionConfig.TLS.
func BuildConnectionDSN(params engine.Params, secrets engine.Secrets, databaseRequired bool) (string, error) {
	required := []string{"host", "port", "username"}
	if databaseRequired {
		required = append(required, "database")
	}
	for _, key := range required {
		if params[key] == "" {
			return "", errors.New("postgres connection field " + key + " is required")
		}
	}

	u := &url.URL{
		Scheme: "postgresql",
		Host:   net.JoinHostPort(params["host"], params["port"]),
		Path:   "/" + params["database"],
	}
	if password := secrets["password"]; password != "" {
		u.User = url.UserPassword(params["username"], password)
	} else {
		u.User = url.User(params["username"])
	}
	return u.String(), nil
}

// postgresDSNKeys are the libpq connection keywords the structured fields
// model. Any other keyword is rejected rather than dropped.
var postgresDSNKeys = []string{"host", "port", "dbname", "user", "password", "sslmode"}

var errInvalidPostgresDSN = errors.New("invalid postgres connection string")

// ParseConnectionDSN parses a PostgreSQL connection string in either libpq
// form: a postgres:// or postgresql:// URI, or a keyword/value list such as
// "host=db port=5432 user=app dbname=app sslmode=require". URI query
// keywords override the authority and path, as in libpq. defaultPort applies
// when no port is given. A legacy sslmode is returned as Params["tls_mode"].
func ParseConnectionDSN(dsn, defaultPort string) (engine.Params, engine.Secrets, error) {
	var settings map[string]string
	var err error
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		settings, err = parseURISettings(dsn)
	} else {
		settings, err = parseKeywordSettings(dsn)
	}
	if err != nil {
		return nil, nil, errInvalidPostgresDSN
	}
	keys := make(url.Values, len(settings))
	for key := range settings {
		keys[key] = nil
	}
	if err := engine.RejectUnsupportedDSNParameters(keys, postgresDSNKeys...); err != nil {
		return nil, nil, err
	}

	host := settings["host"]
	// A comma lists multiple hosts and a leading slash names a Unix socket
	// directory; the structured host field models neither.
	if host == "" || strings.Contains(host, ",") || strings.HasPrefix(host, "/") {
		return nil, nil, errInvalidPostgresDSN
	}
	port := settings["port"]
	if port == "" {
		port = defaultPort
	} else if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return nil, nil, errInvalidPostgresDSN
	}
	if settings["user"] == "" {
		return nil, nil, errInvalidPostgresDSN
	}

	params := engine.Params{
		"host":     host,
		"port":     port,
		"database": settings["dbname"],
		"username": settings["user"],
	}
	if tlsMode := settings["sslmode"]; tlsMode != "" {
		params["tls_mode"] = tlsMode
	}
	secrets := engine.Secrets{}
	if password := settings["password"]; password != "" {
		secrets["password"] = password
	}
	return params, secrets, nil
}

func parseURISettings(dsn string) (map[string]string, error) {
	u, err := url.Parse(dsn)
	if err != nil || strings.Contains(u.Host, ",") {
		return nil, errInvalidPostgresDSN
	}
	settings := map[string]string{}
	if host := u.Hostname(); host != "" {
		settings["host"] = host
	}
	if port := u.Port(); port != "" {
		settings["port"] = port
	}
	if database := strings.TrimPrefix(u.Path, "/"); database != "" {
		settings["dbname"] = database
	}
	if u.User != nil {
		settings["user"] = u.User.Username()
		if password, present := u.User.Password(); present {
			settings["password"] = password
		}
	}
	for key, values := range u.Query() {
		if len(values) > 0 {
			settings[key] = values[len(values)-1]
		}
	}
	return settings, nil
}

// parseKeywordSettings parses a libpq keyword/value connection string. Pairs
// are separated by whitespace and spaces around "=" are allowed. A value is
// either single-quoted, where backslash escapes a quote or backslash, or runs
// to the next whitespace, where backslash escapes the following character.
// A repeated keyword keeps its last value.
func parseKeywordSettings(dsn string) (map[string]string, error) {
	settings := map[string]string{}
	rest := dsn
	for {
		rest = strings.TrimLeftFunc(rest, isLibpqSpace)
		if rest == "" {
			break
		}
		eq := strings.IndexByte(rest, '=')
		if eq < 0 {
			return nil, errInvalidPostgresDSN
		}
		key := strings.TrimRightFunc(rest[:eq], isLibpqSpace)
		if key == "" || strings.IndexFunc(key, isLibpqSpace) >= 0 {
			return nil, errInvalidPostgresDSN
		}
		rest = strings.TrimLeftFunc(rest[eq+1:], isLibpqSpace)

		var value strings.Builder
		if strings.HasPrefix(rest, "'") {
			closed := false
			i := 1
			for ; i < len(rest); i++ {
				c := rest[i]
				if c == '\\' {
					i++
					if i == len(rest) {
						return nil, errInvalidPostgresDSN
					}
					value.WriteByte(rest[i])
					continue
				}
				if c == '\'' {
					closed = true
					break
				}
				value.WriteByte(c)
			}
			if !closed {
				return nil, errInvalidPostgresDSN
			}
			rest = rest[i+1:]
		} else {
			i := 0
			for ; i < len(rest) && !isLibpqSpace(rune(rest[i])); i++ {
				if rest[i] == '\\' && i+1 < len(rest) {
					i++
				}
				value.WriteByte(rest[i])
			}
			rest = rest[i:]
		}
		settings[key] = value.String()
	}
	if len(settings) == 0 {
		return nil, errInvalidPostgresDSN
	}
	return settings, nil
}

func isLibpqSpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '\f', '\v':
		return true
	default:
		return false
	}
}

// Fields implements [engine.ConnectionSpec].
func (*Driver) Fields() []engine.FieldSpec {
	return ConnectionFields("5432", false, "", "")
}

// BuildDSN implements [engine.ConnectionSpec].
func (*Driver) BuildDSN(params engine.Params, secrets engine.Secrets) (string, error) {
	return BuildConnectionDSN(params, secrets, false)
}

// ParseDSN implements [engine.ConnectionSpec].
func (*Driver) ParseDSN(dsn string) (engine.Params, engine.Secrets, error) {
	return ParseConnectionDSN(dsn, "5432")
}

// LegacyTLSMode maps a PostgreSQL sslmode value to a structured TLS mode.
// allow and prefer both connect without TLS when the server refuses it, so
// they map to prefer; prefer tries TLS first where allow tries plaintext
// first, which only ever upgrades an allow connection.
func LegacyTLSMode(native string) engine.TLSMode {
	switch strings.ToLower(strings.TrimSpace(native)) {
	case "", "disable":
		return engine.TLSModeDisable
	case "allow", "prefer":
		return engine.TLSModePrefer
	case "verify-ca":
		return engine.TLSModeVerifyCA
	case "verify-full":
		return engine.TLSModeVerifyFull
	default:
		return engine.TLSModeRequire
	}
}

// LegacyTLSMode implements [engine.LegacyTLSMapper].
func (*Driver) LegacyTLSMode(native string) engine.TLSMode { return LegacyTLSMode(native) }

// NormalizeLegacyDSN fills an absent database with the user name, the libpq
// default that a legacy DSN without a database path relied on.
func NormalizeLegacyDSN(params engine.Params) engine.Params {
	if params["database"] == "" && params["username"] != "" {
		params["database"] = params["username"]
	}
	return params
}
