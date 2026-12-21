package mysql

import (
	"errors"
	"strconv"

	mysqlconfig "github.com/go-sql-driver/mysql"

	"github.com/sqlwarden/internal/engine/errcode"
)

var _ errcode.Extractor = (*Driver)(nil)

// ErrorCode returns the server errno of a MySQL error in err's chain.
func (d *Driver) ErrorCode(err error) (string, bool) {
	var myErr *mysqlconfig.MySQLError
	if errors.As(err, &myErr) {
		return strconv.Itoa(int(myErr.Number)), true
	}
	return "", false
}
