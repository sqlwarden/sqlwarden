package sqlserver

import (
	"errors"
	"strconv"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/sqlwarden/internal/engine/errcode"
)

var _ errcode.Extractor = (*Driver)(nil)

// ErrorCode returns the numeric SQL Server code of a server error in err's chain.
func (*Driver) ErrorCode(err error) (string, bool) {
	var target mssql.Error
	if errors.As(err, &target) && target.Number != 0 {
		return strconv.Itoa(int(target.Number)), true
	}
	return "", false
}
