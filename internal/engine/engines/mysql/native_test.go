package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	mysqlconfig "github.com/go-sql-driver/mysql"
	"github.com/sqlwarden/internal/engine/transaction"
)

func TestNativeMySQLDiagnostic(t *testing.T) {
	const message = "target diagnostic"
	for _, number := range []uint16{
		1050, 1054, 1213, 1406, 1452, 3819, 4025, 8115, 1644,
	} {
		err := nativeMySQLError(t.Context(), &mysqlconfig.MySQLError{Number: number, Message: message})
		if got, ok := transaction.NativeTargetDiagnostic(err); !ok || got != message || err.Error() != transaction.ErrNativeTarget.Error() {
			t.Errorf("error %d did not confine the diagnostic to the authorized response: %v", number, err)
		}
	}
	cause := &mysqlconfig.MySQLError{Number: 1452, Message: strings.Repeat("x", transaction.MaxStatementDiagnosticBytes+1)}
	if err := nativeMySQLError(t.Context(), cause); err != transaction.ErrNativeTarget {
		t.Fatal("oversized diagnostic must be omitted without changing the outcome")
	}
}

func TestNativeMySQLUnconfirmed(t *testing.T) {
	target := &mysqlconfig.MySQLError{Number: 1452, Message: "foreign key constraint fails"}
	for _, cause := range []error{
		context.Canceled, context.DeadlineExceeded, driver.ErrBadConn, io.ErrUnexpectedEOF,
		mysqlconfig.ErrInvalidConn, mysqlconfig.ErrMalformPkt,
		errors.New("Error 1452 (23000): foreign key constraint fails"),
		fmt.Errorf("cleanup failed: %w", target), errors.Join(target, io.ErrUnexpectedEOF),
		(*mysqlconfig.MySQLError)(nil),
		&mysqlconfig.MySQLError{Number: 9999, SQLState: [5]byte{'0', '8', 'S', '0', '1'}},
		&mysqlconfig.MySQLError{Number: 9999, SQLState: [5]byte{'7', '0', '1', '0', '0'}},
	} {
		if err := nativeMySQLError(t.Context(), cause); err != transaction.ErrNativeOutcome {
			t.Errorf("%v (%T) must not supply a confirmed diagnostic: %v", cause, cause, err)
		}
	}
	for _, number := range []uint16{1053, 1153, 1156, 1317, 1835, 1927, 1969, 2006, 2013, 3024, 3169, 4031, 8253} {
		if err := nativeMySQLError(t.Context(), &mysqlconfig.MySQLError{Number: number}); err != transaction.ErrNativeOutcome {
			t.Errorf("error %d must be unconfirmed: %v", number, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := nativeMySQLError(ctx, target); err != transaction.ErrNativeOutcome {
		t.Errorf("cancellation must take precedence over a target error: %v", err)
	}
}

func TestNativeMySQLInvalidPin(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("mysql", testDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	pin, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pin.Close() }()
	_, cause := pin.PrepareContext(ctx, "SELECT fixture_column_missing")
	if err := confirmNativeMySQLError(ctx, pin, cause); !errors.Is(err, transaction.ErrNativeTarget) {
		t.Fatalf("healthy pin did not confirm the statement error: %v", err)
	}
	// A driver can surface an ERR packet even after it invalidates the pin.
	if err := pin.Raw(func(raw any) error { return raw.(driver.Conn).Close() }); err != nil {
		t.Fatal(err)
	}
	if err := confirmNativeMySQLError(ctx, pin, cause); err != transaction.ErrNativeOutcome {
		t.Fatalf("closed driver connection confirmed a target error: %v", err)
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
