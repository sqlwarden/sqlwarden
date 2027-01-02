package query

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/execution"
)

func TestBatchCapability(t *testing.T) {
	for _, tc := range []struct {
		driver, operation string
		want              bool
	}{
		{"postgres", access.PermConnDML, true},
		{"postgres", access.PermConnDDL, true},
		{"sqlite", access.PermConnDML, true},
		{"sqlite", access.PermConnDDL, false}, // no schema change fits in a batch
		{"sqlite", access.PermConnDQL, false},
		{"mysql", access.PermConnDML, false},
	} {
		if got := DelegatedCapabilities(tc.driver, []string{tc.operation}).AtomicBatchEligible; got != tc.want {
			t.Errorf("%s with %s: eligible = %t, want %t", tc.driver, tc.operation, got, tc.want)
		}
	}
}

// slowRuntime lets time pass after each statement.
type slowRuntime struct {
	*execution.LocalRuntime
	pause time.Duration
	ran   int
}

func (r *slowRuntime) Execute(ctx context.Context, sc execution.Scope, req execution.ExecuteRequest) (execution.ExecuteResult, error) {
	out, err := r.LocalRuntime.Execute(ctx, sc, req)
	r.ran++
	time.Sleep(r.pause)
	return out, err
}

// The time limit covers the whole batch, not each statement.
func TestBatchDeadlineSQLite(t *testing.T) {
	for _, tc := range []struct {
		pause     time.Duration
		outcome   string
		ran, rows int
		err       error
	}{
		{20 * time.Second, "applied", 2, 2, nil},
		{40 * time.Second, "rolled_back", 2, 0, context.DeadlineExceeded},
		{2 * time.Minute, "rolled_back", 1, 0, context.DeadlineExceeded},
	} {
		t.Run(tc.pause.String(), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "target.db")
			admin, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = admin.Close() }()
			if _, err := admin.ExecContext(t.Context(), "CREATE TABLE edits (id INTEGER)"); err != nil {
				t.Fatal(err)
			}
			delegatedTest(t, func(t *testing.T, h *delegatedHarness) {
				_, p := changeHarness(h)
				h.target.engine = "sqlite"
				local := execution.NewLocal(execution.LocalConfig{Credentials: fileCredentials(path), Policy: openPolicy{}, IdleTimeout: time.Hour})
				defer local.Shutdown()
				r := &slowRuntime{LocalRuntime: local, pause: tc.pause}
				h.svc.deps.Runtime = r
				out, err := h.svc.RunDelegatedChange(t.Context(), p, RunDelegatedChangeInput{ConnectionID: testConn, Statements: []string{"INSERT INTO edits VALUES (1)", "INSERT INTO edits VALUES (2)"}})
				if out.Outcome != tc.outcome || r.ran != tc.ran || !errors.Is(err, tc.err) {
					t.Fatalf("batch %+v, %v after %d statements", out, err, r.ran)
				}
			})
			var rows int
			if err := admin.QueryRowContext(t.Context(), "SELECT count(*) FROM edits").Scan(&rows); err != nil || rows != tc.rows {
				t.Fatalf("committed rows = %d, %v, want %d", rows, err, tc.rows)
			}
		})
	}
}
