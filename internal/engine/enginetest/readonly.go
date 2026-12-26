package enginetest

import (
	"errors"
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
)

// RunReadOnlyContract checks buffered and cursor actions against a connected driver.
// write must call a writing function from a SELECT. unchanged checks the target
// after each attempt, including a script that tries to end the transaction.
func RunReadOnlyContract(t *testing.T, driver engine.ReadOnlyDriver, write, script string, unchanged func(*testing.T)) {
	t.Helper()
	for _, stream := range []bool{false, true} {
		for _, test := range []struct {
			sql       string
			violation bool
		}{{write, true}, {script, false}, {"CREATE TABLE implicit_commit (id int)", false}, {"SELECT 1; SELECT 2", false}} {
			q, err := driver.ReadOnly()
			if err != nil {
				t.Fatal(err)
			}
			if stream {
				var c cursor.QueryCursor
				c, err = q.StartQuery(t.Context(), cursor.QueryRequest{SQL: test.sql})
				if err == nil {
					_, _, err = c.Fetch(t.Context(), cursor.ScanOptions{})
					_ = c.Close()
				}
			} else {
				_, err = q.QueryWithOptions(t.Context(), test.sql, cursor.ScanOptions{})
			}
			if err == nil || test.violation && !errors.Is(err, engine.ErrReadOnlyViolation) {
				t.Errorf("cursor=%t, writing function=%t: unexpected error %T", stream, test.violation, err)
			}
			unchanged(t)
		}
	}
}
