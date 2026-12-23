package executiontest

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/execution"
)

// cancelRounds is how often testCancelRaces interrupts each kind of statement.
// It is low because the suite runs on every engine; use go test -count to look
// for a rare race.
const cancelRounds = 10

// longSpan is the time over which the interrupts of a long statement are spread.
const longSpan = 80 * time.Millisecond

// testCancelRaces interrupts statements at different moments, also just before
// and after they end, and checks after each one that the next statement on the
// session is not hit and that an open transaction holds exactly the changes of
// the statements that succeeded.
func testCancelRaces(t *testing.T, rt execution.Runtime, fx Fixture) {
	const insert = "INSERT INTO widgets(name) VALUES ('raced')"
	statements := []struct {
		name string
		slug string
		run  func(ctx context.Context, s cancelSession) error
	}{
		{"a short read", "read", func(ctx context.Context, s cancelSession) error {
			_, err := rt.Query(ctx, s.scope, execution.QueryRequest{SessionID: s.id, SQL: "SELECT id FROM widgets"})
			return err
		}},
		{"a short cursor", "cursor", func(ctx context.Context, s cancelSession) error {
			_, err := rt.Query(ctx, s.scope, execution.QueryRequest{SessionID: s.id, SQL: "SELECT id FROM widgets", UseCursor: true, PageSize: 1})
			return err
		}},
		{"a short write", "write", func(ctx context.Context, s cancelSession) error {
			_, err := rt.Execute(ctx, s.scope, execution.ExecuteRequest{SessionID: s.id, SQL: insert})
			return err
		}},
		{"a long read", "long", func(ctx context.Context, s cancelSession) error {
			_, err := rt.Query(ctx, s.scope, execution.QueryRequest{SessionID: s.id, SQL: fx.slowQuery()})
			if err == nil {
				return errors.New("the slow query ended by itself")
			}
			return err
		}},
		{"a long fetch", "long-fetch", func(ctx context.Context, s cancelSession) error {
			fetch := s.openPaged(t, fx)
			_, err := rt.Fetch(ctx, s.scope, fetch)
			if err == nil {
				return errors.New("the slow fetch ended by itself")
			}
			return errors.Join(err, rt.CloseCursor(context.Background(), s.scope, s.id, fetch.CursorID))
		}},
	}
	for _, mode := range []execution.TxMode{execution.TxModeAuto, execution.TxModeManual} {
		for _, statement := range statements {
			t.Run(string(mode)+"/"+statement.name, func(t *testing.T) {
				s := newCancelSession(t, rt, fx, mode, "race-"+statement.slug)
				span := longSpan
				if !strings.HasPrefix(statement.slug, "long") {
					span = s.shortestDuration(t, func(ctx context.Context) error { return statement.run(ctx, s) }) * 3 / 2
				}
				rows := rowCount(t, rt, s.scope, s.id)
				interrupted := 0
				for round := range cancelRounds {
					err := s.interruptAfter(t, span*time.Duration(round)/cancelRounds, round%2 == 0, func(ctx context.Context) error {
						return statement.run(ctx, s)
					})
					if err != nil {
						interrupted++
						if !errors.Is(err, context.Canceled) || errors.Is(err, execution.ErrStopUnconfirmed) {
							t.Fatalf("round %d: interrupted statement = %v, want a confirmed context.Canceled", round, err)
						}
					}
					rows = s.requireRaceOutcome(t, round, rows, statement.slug == "write", err)
				}
				t.Logf("%d of %d statements were interrupted", interrupted, cancelRounds)
			})
		}
	}
}

// shortestDuration returns how long the statement takes when nothing interrupts
// it. The first runs on a new session are slower, and a span based on them would
// place most interrupts after the statement.
func (s cancelSession) shortestDuration(t *testing.T, run func(context.Context) error) time.Duration {
	t.Helper()
	shortest := time.Hour
	for range 10 {
		start := time.Now()
		if err := run(context.Background()); err != nil {
			t.Fatal(err)
		}
		shortest = min(shortest, time.Since(start))
	}
	return shortest
}

// interruptAfter runs the statement and interrupts it after delay, through its
// request or through Cancel.
func (s cancelSession) interruptAfter(t *testing.T, delay time.Duration, byRequest bool, run func(context.Context) error) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	started := make(chan time.Time, 1)
	go func() {
		started <- time.Now()
		done <- run(ctx)
	}()
	start := <-started
	time.Sleep(delay - 2*time.Millisecond)
	// A sleep is not exact enough for a statement that takes microseconds.
	for time.Since(start) < delay {
		runtime.Gosched()
	}
	if byRequest {
		cancel()
		return awaitStopped(t, done)
	}
	return cancelUntilDone(t, s.rt, s.scope, s.id, done)
}

// requireRaceOutcome checks the number of widgets after one round and returns
// it. before is the number the round started with.
func (s cancelSession) requireRaceOutcome(t *testing.T, round, before int, write bool, statementErr error) int {
	t.Helper()
	want := before
	if write && statementErr == nil {
		want++
	}
	if s.manual {
		status, err := s.rt.Status(context.Background(), s.scope, s.id)
		if err != nil {
			t.Fatalf("round %d: Status() = %v", round, err)
		}
		// SQLite rolls the transaction back when a write in it is interrupted.
		if !status.Open && write && statementErr != nil {
			want = 0
		} else if !status.Open {
			t.Fatalf("round %d: the transaction is closed", round)
		}
	}
	got := rowCount(t, s.rt, s.scope, s.id)
	if write && !s.manual && statementErr != nil && got == want+1 {
		return got // the outcome of an interrupted write is unknown
	}
	if got != want {
		t.Fatalf("round %d: rows = %d, want %d", round, got, want)
	}
	return got
}
