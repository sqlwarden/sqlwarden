package query

import (
	"errors"
	"testing"

	"github.com/sqlwarden/internal/execution"
)

// SQLite stops reading SQL at a NUL byte, so the service must refuse one before
// it opens the target.
func TestDelegatedNULNeverOpensSQLite(t *testing.T) {
	delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
		r, changer := changeHarness(h)
		h.target.engine = "sqlite"
		reader := delegatedPrincipal("h", "cred")
		// A failed open shows that valid SQL got past the authorization.
		r.onOpen = func(*execution.SessionInfo) error { return execution.ErrAgentSessionLimit }

		read := func(sql string) error {
			_, err := h.svc.RunDelegatedRead(t.Context(), reader, RunDelegatedReadInput{RequestID: "1", ConnectionID: testConn, SQL: sql})
			return err
		}
		change := func(statements ...string) (ChangeResult, error) {
			return h.svc.RunDelegatedChange(t.Context(), changer, RunDelegatedChangeInput{ConnectionID: testConn, Statements: statements})
		}

		for _, sql := range []string{"SELECT 'a\x00b'", "SELECT\x00"} {
			if err := read(sql); err != ErrUnsupportedRead { //nolint:errorlint // the refusal must carry no detail
				t.Errorf("read %q: error = %v, want exactly %v", sql, err, ErrUnsupportedRead)
			}
		}
		for _, sql := range []string{"INSERT INTO edits VALUES ('a\x00b')", "INSERT INTO\x00"} {
			out, err := change(sql)
			if !errors.Is(err, ErrUnsupportedChange) || err.Error() != "statement 1: "+ErrUnsupportedChange.Error() || out.Outcome != "not_started" || out.FailedStatement != 1 {
				t.Errorf("change %q = %+v, %v", sql, out, err)
			}
		}
		if r.calls != 0 || r.executed != 0 {
			t.Fatalf("runtime calls = %d, executions = %d, want none", r.calls, r.executed)
		}

		if err := read("SELECT 'ab'"); !errors.Is(err, ErrAgentSessionLimit) || r.calls != 1 {
			t.Errorf("valid read: error = %v, calls = %d, want one open", err, r.calls)
		}
		if _, err := change("INSERT INTO edits VALUES ('ab')"); !errors.Is(err, ErrAgentSessionLimit) || r.calls != 2 {
			t.Errorf("valid change: error = %v, calls = %d, want one more open", err, r.calls)
		}
	})
}
