package engine

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sqlwarden/internal/engine/cursor"
)

type planTarget struct {
	driver.Conn
	calls  []string
	mode   string
	closed bool
}

func (p *planTarget) Connect(context.Context) (driver.Conn, error) {
	if len(p.calls) > 0 {
		panic("reconnected")
	}
	return p, nil
}
func (*planTarget) Driver() driver.Driver { return nil }
func (p *planTarget) Close() error        { p.closed = true; return nil }
func (p *planTarget) ExecContext(ctx context.Context, s string, _ []driver.NamedValue) (driver.Result, error) {
	p.calls = append(p.calls, s)
	if s == "ROLLBACK" && p.mode == "stall" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return driver.RowsAffected(0), nil
}
func (p *planTarget) Prepare(s string) (driver.Stmt, error) {
	p.calls = append(p.calls, s)
	if p.mode == "refuse" {
		return nil, errors.New("private")
	}
	return &planStmt{target: p}, nil
}

type planStmt struct {
	driver.Stmt
	target *planTarget
}

func (*planStmt) NumInput() int { return 0 }
func (*planStmt) Close() error  { return nil }
func (s *planStmt) Query([]driver.Value) (driver.Rows, error) {
	s.target.calls = append(s.target.calls, "execute")
	return &planRows{mode: s.target.mode}, nil
}

type planRows struct {
	mode  string
	count int
}

func (r *planRows) Columns() []string {
	if r.mode == "ordinary" {
		return []string{"id"}
	}
	return []string{"plan"}
}
func (*planRows) Close() error { return nil }
func (r *planRows) Next(row []driver.Value) error {
	r.count++
	if r.count > 1 {
		if r.mode == "incomplete" {
			return errors.New("broken")
		}
		if r.mode != "extra" || r.count > 2 {
			return io.EOF
		}
	}
	row[0] = "actual"
	return nil
}
func TestActualStatementCleanup(t *testing.T) {
	for _, mode := range []string{"success", "stall", "refuse", "ordinary", "extra", "incomplete"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &planTarget{mode: mode}
				db := sql.OpenDB(p)
				defer func() { _ = db.Close() }()
				ctx := t.Context()
				c, err := db.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = c.Close() }()
				a := ActualStatement{Begin: "BEGIN READ ONLY", SQL: "wrapper", Column: "plan", Valid: func(s string) bool { return s == "actual" }}
				start := time.Now()
				out, err := a.Execute(ctx, c, cursor.ScanOptions{MaxRows: 1, MaxBytes: 100}, ctx.Err)
				want := []string{"BEGIN READ ONLY", "wrapper"}
				if mode != "refuse" {
					want = append(want, "execute")
				}
				if !slices.Equal(p.calls, append(want, "ROLLBACK")) || (err == nil) != (mode == "success") || (out.Plan != "") != (err == nil) {
					t.Fatalf("calls=%v err=%v", p.calls, err)
				}
				if mode == "stall" && (!errors.Is(err, ErrPlanStopUnconfirmed) || !p.closed || time.Since(start) != rollbackTimeout) {
					t.Fatal("uncertain connection not discarded within deadline")
				}
			})
		})
	}
}
