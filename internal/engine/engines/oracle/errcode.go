package oracle

import (
	"errors"
	"strconv"

	"github.com/sijms/go-ora/v2/network"

	"github.com/sqlwarden/internal/engine/errcode"
)

var _ errcode.Extractor = (*oracleDriver)(nil)

// ErrorCode returns the numeric Oracle code of a server error in err's chain.
func (*oracleDriver) ErrorCode(err error) (string, bool) {
	var target *network.OracleError
	if errors.As(err, &target) && target.ErrCode != 0 {
		return strconv.Itoa(target.ErrCode), true
	}
	return "", false
}
