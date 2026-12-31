package sqlserver

import (
	"errors"
	"io"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/sqlwarden/internal/engine/transaction"
)

func TestNativeBatchDiagnosticPriority(t *testing.T) {
	const message = "invalid column name fixture_column_missing"
	s := &batchMessages{}
	s.recordError(mssql.Error{Number: 207, Class: 16, Message: message, ServerName: "fixture server"})
	s.recordError(mssql.Error{Number: 3621, Class: 16, Message: "statement terminated"})
	err := s.failure.Load().err
	if got, ok := transaction.NativeTargetDiagnostic(err); !ok || got != message || err.Error() != transaction.ErrNativeTarget.Error() {
		t.Fatalf("first primary diagnostic not preserved: %v", err)
	}
	s.recordError(io.ErrUnexpectedEOF)
	s.recordError(mssql.Error{Number: 207, Class: 16, Message: message})
	if err := s.failure.Load().err; !errors.Is(err, transaction.ErrNativeOutcome) {
		t.Fatalf("a diagnostic survived a stream failure: %v", err)
	}
}
