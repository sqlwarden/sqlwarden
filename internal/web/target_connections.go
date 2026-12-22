package web

import (
	"errors"

	"github.com/sqlwarden/internal/settings"
)

func isTargetPolicyDenial(err error) bool {
	return errors.Is(err, settings.ErrTargetDenied)
}

func isSQLiteTargetDisabled(err error) bool {
	return errors.Is(err, settings.ErrSQLiteFileTargetDisabled) || errors.Is(err, settings.ErrSQLiteInMemoryTargetDisabled)
}
