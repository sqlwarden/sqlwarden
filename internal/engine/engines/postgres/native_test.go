package postgres

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sqlwarden/internal/engine/transaction"
)

func TestNativePostgresAdmission(t *testing.T) {
	for _, tc := range []struct {
		sql      string
		admitted bool
	}{
		{"SELECT 'COPY widgets FROM STDIN'", true},
		{"SELECT 1; SELECT 2", true}, // The extended protocol decides.
		{"(VALUES (1))", true},
		{"UPSERT INTO edits VALUES (1)", true},
		{"SHOW CREATE TABLE edits", true},
		{"SELECT id FROM edits AS OF SYSTEM TIME '-1s'", true},
		{"SELECT syntax_error FROM", true}, // The target supplies the diagnostic.
		{"-- comment\r/* outer /* nested */ comment */ SELECT 1", true},
		{"", false},
		{"; -- empty\n ; /* comment */", false},
		{"/* unclosed", false},
		{"SELECT 1\x00", false},
		{"\\copy edits TO STDOUT", false},
		{"COPY edits FROM STDIN", false},
		{"; -- comment\n /* comment */ cOpY (SELECT 1) TO STDOUT", false},
		{"COPY edits TO 'server.csv'", false},
	} {
		err := CheckNativeStatement(t.Context(), tc.sql)
		if tc.admitted && err != nil || !tc.admitted && !errors.Is(err, transaction.ErrNativeStatement) {
			t.Errorf("CheckNativeStatement(%q): %v; admitted want %t", tc.sql, err, tc.admitted)
		}
	}
}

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
