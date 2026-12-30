package mysql

import (
	"errors"
	"testing"

	"github.com/sqlwarden/internal/engine/transaction"
)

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
