package postgres

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestErrorCode(t *testing.T) {
	d := &Driver{}
	pgErr := &pgconn.PgError{Code: "23505", Message: "duplicate key"}
	for name, err := range map[string]error{"direct": pgErr, "wrapped": fmt.Errorf("exec: %w", pgErr)} {
		if code, ok := d.ErrorCode(err); !ok || code != "23505" {
			t.Errorf("%s: ErrorCode = %q, %v, want 23505", name, code, ok)
		}
	}
	if code, ok := d.ErrorCode(errors.New("boom")); ok {
		t.Errorf("non-driver error returned code %q", code)
	}
}
