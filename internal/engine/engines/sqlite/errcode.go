package sqlite

import (
	"errors"
	"strconv"

	moderncsqlite "modernc.org/sqlite"

	"github.com/sqlwarden/internal/engine/errcode"
)

var _ errcode.Extractor = (*sqliteDriver)(nil)

// ErrorCode returns the SQLite extended result code of an error in err's
// chain.
func (d *sqliteDriver) ErrorCode(err error) (string, bool) {
	var sqliteErr *moderncsqlite.Error
	if errors.As(err, &sqliteErr) {
		return strconv.Itoa(sqliteErr.Code()), true
	}
	return "", false
}
