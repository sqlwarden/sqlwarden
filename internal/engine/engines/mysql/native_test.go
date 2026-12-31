package mysql

import (
	"errors"
	"io"
	"testing"

	mysqlconfig "github.com/go-sql-driver/mysql"
	"github.com/sqlwarden/internal/engine/transaction"
)

func TestNativeMySQLDiagnostic(t *testing.T) {
	const message = "unknown column fixture_column_missing"
	err := nativeMySQLError(&mysqlconfig.MySQLError{Number: 1054, Message: message})
	if got, ok := transaction.NativeTargetDiagnostic(err); !ok || got != message || err.Error() != transaction.ErrNativeTarget.Error() {
		t.Fatalf("statement diagnostic not confined to authorized response: %v", err)
	}
	for _, cause := range []error{io.ErrUnexpectedEOF, &mysqlconfig.MySQLError{Number: 2013, Message: "lost connection"}} {
		if err := nativeMySQLError(cause); !errors.Is(err, transaction.ErrNativeOutcome) {
			t.Fatalf("connection failure classified as a statement error: %v", err)
		}
	}
}

func TestNativeStatementBoundary(t *testing.T) {
	for _, tc := range []struct {
		sql        string
		admitted   bool
		fixedTxSQL bool
	}{
		{"EXPLAIN ANALYZE SELECT 1", true, false},
		{"SELECT 'value; value'", true, false},
		{"\tBegin ;\n", true, true},
		{"ROLLBACK WORK", true, true},
		{"COMMIT /* note */", true, false},
		{"SELECT 1; SELECT 2", false, false},
		{"BEGIN; COMMIT", false, false},
		{"LOAD DATA LOCAL INFILE 'fixture.csv' INTO TABLE edits", false, false},
		{"LOAD XML LOCAL INFILE 'fixture.xml' INTO TABLE edits", false, false},
		{"-- comment only", false, false},
		{"SELECT 1\x00", false, false},
		{"ROLLBACK TO SAVEPOINT checkpoint", true, false},
	} {
		err := CheckNativeStatement(t.Context(), tc.sql)
		if tc.admitted && err != nil || !tc.admitted && !errors.Is(err, transaction.ErrNativeStatement) {
			t.Errorf("CheckNativeStatement(%q): %v", tc.sql, err)
		}
		if got := nativeTxCommand(tc.sql); got != tc.fixedTxSQL {
			t.Errorf("nativeTxCommand(%q): %t, want %t", tc.sql, got, tc.fixedTxSQL)
		}
	}
}
