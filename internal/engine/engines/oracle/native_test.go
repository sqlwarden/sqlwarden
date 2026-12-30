package oracle

import (
	"errors"
	"testing"

	"github.com/sqlwarden/internal/engine/transaction"
)

func TestNativeOracleSQL(t *testing.T) {
	for _, tc := range []struct {
		sql  string
		read bool
		ok   bool
	}{
		{"SELECT 'a;b' FROM DUAL", true, true},
		{"SELECT /* a; comment */ 1 FROM DUAL", true, true},
		{"  SeLeCt id FROM edits FOR UPDATE  ", true, true},
		{"INSERT INTO edits VALUES (1)", false, true},
		{"CREATE TABLE other_edits (id NUMBER)", false, true},
		{"SELECT 1 FROM DUAL; SELECT 2 FROM DUAL", false, false},
		{"SELECT 1 FROM DUAL;", false, false},
		{"SELECT 1 FROM DUAL\n/", false, false},
		{"BEGIN NULL; END;", false, false},
		{"COMMIT", false, false},
		{"", false, false},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			read, err := nativeSQL(t.Context(), tc.sql)
			if tc.ok && (err != nil || read != tc.read) || !tc.ok && !errors.Is(err, transaction.ErrNativeStatement) {
				t.Fatalf("SQL admission: returns rows %v, err %v", read, err)
			}
		})
	}
}
