package sqlserver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
)

// planProbe intercepts commands on the real watched TDS connection. It omits
// ResetSession so pool checkout cannot conceal a leaked transaction or toggle.
type planProbe struct {
	driver.Connector
	before func(context.Context, *conn, string) error
}

func (p planProbe) Connect(ctx context.Context) (driver.Conn, error) {
	opened, err := p.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &planConn{Conn: opened, probe: p}, nil
}

type planConn struct {
	driver.Conn
	probe planProbe
}

func (c *planConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	inner := c.Conn.(*conn)
	if err := c.probe.before(ctx, inner, q); err != nil {
		return nil, err
	}
	return inner.PrepareContext(ctx, q)
}

func TestAgentPlanLifecycle(t *testing.T) {
	const (
		begin    = "BEGIN TRANSACTION"
		on       = "SET SHOWPLAN_XML ON"
		query    = "SELECT 1"
		off      = "SET SHOWPLAN_XML OFF"
		rollback = "IF @@TRANCOUNT > 0 ROLLBACK TRANSACTION"
	)
	sequence := []string{begin, on, query, off, rollback}
	for _, tc := range []struct {
		name, fail string
		commands   int
		discard    bool
	}{
		{"success", "", 5, false}, {"failed begin", begin, 1, true}, {"lost ON reply", on, 2, true},
		{"query failure", query, 5, false}, {"cancel at OFF", off, 5, false}, {"cancel during query", query, 5, false},
		{"lost stop", query, 3, true}, {"failed OFF", off, 4, true}, {"failed rollback", rollback, 5, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var seen []string
			probe := func(step context.Context, c *conn, q string) error {
				if q == "SELECT @@SPID,@@TRANCOUNT" {
					return nil
				}
				seen = append(seen, q)
				if q == off || q == rollback {
					if _, ok := step.Deadline(); !ok || step.Err() != nil {
						t.Fatal("cleanup must have an independent deadline")
					}
				}
				if q != tc.fail {
					return nil
				}
				switch tc.name {
				case "lost ON reply":
					stmt, err := c.PrepareContext(step, q)
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = stmt.Close() }()
					if _, err = stmt.(driver.StmtExecContext).ExecContext(step, nil); err != nil {
						t.Fatal(err)
					}
				case "cancel at OFF":
					cancel()
					return step.Err()
				case "cancel during query":
					cancel()
					return step.Err()
				case "lost stop":
					step.Value(stopOutcomeKey{}).(*stopOutcome).unanswered.Store(true)
					return nil
				}
				return errors.New("injected failure")
			}
			d := probeDriver(t, probe)
			id := planSession(t, d)
			rs, err := d.QueryPlainPlan(ctx, query, cursor.ScanOptions{MaxRows: 1, MaxBytes: 100000})
			if tc.fail == "" && (err != nil || rs == nil) || tc.fail != "" && (err == nil || rs != nil) {
				t.Fatalf("unexpected result: error %v", err)
			}
			if errors.Is(err, engine.ErrPlanStopUnconfirmed) != (tc.name == "lost stop") {
				t.Fatal("wrong stop outcome")
			}
			if !slices.Equal(seen, sequence[:tc.commands]) {
				t.Fatalf("commands: %v", seen)
			}
			if tc.discard {
				requirePlanDisconnected(t, id, d)
			} else if planSession(t, d) != id {
				t.Fatal("connection replaced")
			}
		})
	}
}

func probeDriver(t *testing.T, before func(context.Context, *conn, string) error) *Driver {
	t.Helper()
	inner, err := mssql.NewConnector(testDSN)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(planProbe{Connector: connector{Connector: inner}, before: before})
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return &Driver{db: db}
}

func planSession(t *testing.T, d *Driver) int {
	t.Helper()
	var id, tx int
	if err := d.db.QueryRowContext(t.Context(), "SELECT @@SPID,@@TRANCOUNT").Scan(&id, &tx); err != nil || tx != 0 {
		t.Fatalf("ordinary query: %v, open transactions: %d", err, tx)
	}
	return id
}

func requirePlanDisconnected(t *testing.T, id int, d *Driver) {
	t.Helper()
	if d.db.Stats().OpenConnections != 0 {
		t.Fatal("unsafe connection pooled")
	}
	observer := newConnectedDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		var n int
		if err := observer.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sys.dm_exec_sessions WHERE session_id=@p1 AND session_id<>@@SPID", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	planSession(t, d)
}

func TestAgentPlanDocument(t *testing.T) {
	const root = `<ShowPlanXML xmlns="http://schemas.microsoft.com/sqlserver/2004/07/showplan">`
	const valid = root + "<BatchSequence/></ShowPlanXML>"
	if !estimatedXML(valid) {
		t.Fatal("valid plan refused")
	}
	for _, s := range []string{"", root, valid + " garbage", "garbage" + valid, valid + valid, "<other/>", root + "<BatchSequence><RunTimeCountersPerThread/></BatchSequence></ShowPlanXML>"} {
		if estimatedXML(s) {
			t.Errorf("accepted %q", s)
		}
	}
}
