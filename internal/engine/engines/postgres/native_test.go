package postgres

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sqlwarden/internal/engine/transaction"
)

func TestNativePostgresDiagnostic(t *testing.T) {
	const message = "column fixture_column_missing does not exist"
	for _, tc := range []struct {
		name   string
		code   string
		closed bool
		ok     bool
	}{
		{name: "undefined column", code: "42703", ok: true},
		{name: "closed connection", code: "42703", closed: true},
		{name: "connection failure", code: "08006"},
		{name: "statement completion unknown", code: "40003"},
		{name: "query cancellation", code: "57014"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := nativePostgresError(tc.closed, &pgconn.PgError{Code: tc.code, SeverityUnlocalized: "ERROR", Message: message, Detail: "fixture private detail"})
			got, ok := transaction.NativeTargetDiagnostic(err)
			if strings.Contains(err.Error(), message) || ok != tc.ok || ok && got != message || !ok && !errors.Is(err, transaction.ErrNativeOutcome) {
				t.Fatalf("unexpected native error: %v; diagnostic present: %t", err, ok)
			}
		})
	}
	if err := nativePostgresError(false, io.ErrUnexpectedEOF); !errors.Is(err, transaction.ErrNativeOutcome) {
		t.Fatalf("connection failure classified as a statement error: %v", err)
	}
}
