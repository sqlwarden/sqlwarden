package oracle

import (
	"errors"
	"testing"

	"github.com/sijms/go-ora/v2/network"
	"github.com/sqlwarden/internal/engine/transaction"
)

func TestNativeOracleDiagnostic(t *testing.T) {
	const message = `ORA-00904: "FIXTURE_COLUMN_MISSING": invalid identifier`
	err := nativeOracleDiagnostic(&network.OracleError{ErrCode: 904, ErrMsg: message})
	if got, ok := transaction.NativeTargetDiagnostic(err); !ok || got != message || err.Error() != transaction.ErrNativeTarget.Error() {
		t.Fatalf("statement diagnostic not confined to authorized response: %v", err)
	}
	for _, cause := range []error{
		network.NewOracleError(904),
		&network.OracleError{ErrCode: 3113, ErrMsg: "connection lost"},
		&network.OracleError{ErrCode: 12564, ErrMsg: "connection refused"},
		&network.OracleError{ErrCode: 28041, ErrMsg: "authentication protocol error"},
	} {
		if _, ok := transaction.NativeTargetDiagnostic(nativeOracleDiagnostic(cause)); ok {
			t.Fatalf("non-statement diagnostic extracted from %T", cause)
		}
	}
}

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
