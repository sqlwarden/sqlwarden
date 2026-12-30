package engine

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"unicode/utf8"

	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/cursor"
)

// ActualPlanner opts a registered driver into executing a protected actual plan.
type ActualPlanner interface {
	ReadOnlyDriver
	cancel.StatementCanceler
	// CheckAnalyze rejects anything but one bare nonlocking SELECT offline.
	CheckAnalyze(context.Context, string) error
	// Analyze repeats the check on a private connection and returns a complete
	// plan only after confirmed rollback. The guard reports cancellation even
	// when the driver detaches its statement context to stop work out of band.
	Analyze(context.Context, string, cursor.ScanOptions, func() error) (ActualPlan, error)
}

// ActualPlan contains only a complete plan with verified execution metrics.
type ActualPlan struct {
	Format     string `json:"format"`
	Plan       string `json:"plan"`
	DurationMS int64  `json:"duration_ms"`
}

// ErrActualPlan means a protected actual plan could not be produced or verified.
var ErrActualPlan = errors.New("actual plan unavailable")

// ErrPlanTooLarge means the complete plan exceeds the output budget.
var ErrPlanTooLarge = errors.New("actual plan exceeds output limit")

// ActualStatement describes an engine-generated wrapper and its expected single cell.
type ActualStatement struct {
	Begin, SQL, Column, Format string
	Valid                      func(string) bool
}

// Execute runs the prepared wrapper once on the caller's pinned connection.
// It confirms rollback before returning and discards an uncertain connection.
// The caller releases the connection only after the cancellation watcher stops.
func (a ActualStatement) Execute(ctx context.Context, c *sql.Conn, opts cursor.ScanOptions, guard func() error) (out ActualPlan, err error) {
	if opts.MaxRows < 1 || opts.MaxBytes < 1 || guard() != nil {
		return ActualPlan{}, ErrActualPlan
	}
	discard := func() { _ = c.Raw(func(any) error { return driver.ErrBadConn }) }
	if _, err = c.ExecContext(ctx, a.Begin); err != nil {
		discard()
		return ActualPlan{}, ErrPlanStopUnconfirmed
	}
	var stmt *sql.Stmt
	defer func() {
		cleanup, cancelRollback := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
		defer cancelRollback()
		if _, rollbackErr := c.ExecContext(cleanup, "ROLLBACK"); rollbackErr != nil {
			discard()
			out, err = ActualPlan{}, ErrPlanStopUnconfirmed
		}
		if stmt != nil && stmt.Close() != nil {
			discard()
			out, err = ActualPlan{}, ErrPlanStopUnconfirmed
		}
	}()
	if guard() != nil {
		return ActualPlan{}, ErrActualPlan
	}
	// The engine adds its fixed EXPLAIN ANALYZE wrapper only after checking
	// for one bare, nonlocking SELECT. The pinned transaction is read-only.
	// codeql[go/sql-injection]
	stmt, err = c.PrepareContext(ctx, a.SQL)
	if err != nil || guard() != nil {
		return ActualPlan{}, ErrActualPlan
	}
	rows, err := stmt.QueryContext(ctx)
	if err != nil {
		return ActualPlan{}, ErrActualPlan
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil || len(columns) != 1 || columns[0] != a.Column || !rows.Next() {
		return ActualPlan{}, ErrActualPlan
	}
	var plan string
	if rows.Scan(&plan) != nil || rows.Next() || rows.NextResultSet() || rows.Err() != nil || rows.Close() != nil {
		return ActualPlan{}, ErrActualPlan
	}
	if int64(len(plan)) > opts.MaxBytes {
		return ActualPlan{}, ErrPlanTooLarge
	}
	if !utf8.ValidString(plan) || !a.Valid(plan) || guard() != nil {
		return ActualPlan{}, ErrActualPlan
	}
	return ActualPlan{Format: a.Format, Plan: plan}, nil
}
