package sqlite

import (
	"errors"
	"net/url"
	"strings"

	"github.com/sqlwarden/internal/engine"
)

var _ engine.ConnectionSpec = (*sqliteDriver)(nil)

// Fields implements [engine.ConnectionSpec].
func (*sqliteDriver) Fields() []engine.FieldSpec {
	return []engine.FieldSpec{
		{Key: "path", Label: "Database file path", Type: engine.FieldTypeString, Required: true},
	}
}

// BuildDSN implements [engine.ConnectionSpec].
func (*sqliteDriver) BuildDSN(params engine.Params, _ engine.Secrets) (string, error) {
	path := params["path"]
	if path == "" {
		return "", errors.New("sqlite connection field path is required")
	}
	if strings.ContainsAny(path, "?#") {
		return "", errors.New("sqlite path contains an unsupported delimiter")
	}
	escapedPath := strings.ReplaceAll(url.PathEscape(path), "%2F", "/")
	return "file:" + escapedPath, nil
}

// ParseDSN implements [engine.ConnectionSpec].
func (*sqliteDriver) ParseDSN(dsn string) (engine.Params, engine.Secrets, error) {
	u, err := url.Parse(escapeBarePercents(dsn))
	if err != nil || u.Scheme != "file" || u.Host != "" {
		return nil, nil, errors.New("invalid sqlite connection string")
	}
	if err := engine.RejectUnsupportedDSNParameters(u.Query()); err != nil {
		return nil, nil, err
	}
	path := u.Path
	if path == "" {
		path, err = url.PathUnescape(u.Opaque)
		if err != nil {
			return nil, nil, errors.New("invalid sqlite connection string")
		}
	}
	if path == "" {
		return nil, nil, errors.New("invalid sqlite connection string")
	}
	return engine.Params{"path": path}, engine.Secrets{}, nil
}

// escapeBarePercents escapes each "%" that does not start a two-digit hex
// escape. SQLite's URI parser keeps such a "%" literally, so a path like
// "/data/100%.db" names that file, while net/url rejects it.
func escapeBarePercents(dsn string) string {
	var b strings.Builder
	for i := 0; i < len(dsn); i++ {
		if dsn[i] == '%' && !(i+2 < len(dsn) && isHex(dsn[i+1]) && isHex(dsn[i+2])) {
			b.WriteString("%25")
			continue
		}
		b.WriteByte(dsn[i])
	}
	return b.String()
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}
