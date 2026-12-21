package postgres

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sqlwarden/internal/engine/errcode"
)

var _ errcode.Extractor = (*Driver)(nil)

// ErrorCode returns the SQLSTATE of a server error in err's chain.
func (d *Driver) ErrorCode(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code != "" {
		return pgErr.Code, true
	}
	return "", false
}
