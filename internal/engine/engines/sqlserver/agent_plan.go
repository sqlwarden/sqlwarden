package sqlserver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/engine/result"
)

var _ engine.ReadOnlyPlanner = (*Driver)(nil)

// CheckPlainPlan implements [engine.ReadOnlyPlanner].
func (*Driver) CheckPlainPlan(ctx context.Context, query string) error {
	c, err := (agentActionClassifier{}).Classify(ctx, classifier.Request{SQL: query, PlainExplainOnly: true})
	if err != nil {
		return err
	}
	if c.StatementCount != 1 || c.Kind != classifier.KindDQL {
		return engine.ErrReadOnlyViolation
	}
	return nil
}

// QueryPlainPlan implements [engine.ReadOnlyPlanner].
func (d *Driver) QueryPlainPlan(ctx context.Context, query string, opts cursor.ScanOptions) (*result.ResultSet, error) {
	if d.InTransaction() {
		return nil, engine.ErrReadOnlyTransactionOpen
	}
	if err := d.CheckPlainPlan(ctx, query); err != nil {
		return nil, err
	}
	plan, err := d.Explain(query, explain.ModePlain)
	if err != nil {
		return nil, err
	}
	c, err := d.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	// The connection is unsafe to pool until both session settings are restored.
	clean := false
	defer func() {
		if !clean {
			_ = c.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = c.Close()
	}()
	// Track the driver's confirmation even when a cleanup deadline, rather
	// than the request, triggers the attention.
	outcome, ok := ctx.Value(stopOutcomeKey{}).(*stopOutcome)
	if !ok {
		outcome = &stopOutcome{}
		ctx = context.WithValue(ctx, stopOutcomeKey{}, outcome)
	}
	for _, cmd := range []string{"BEGIN TRANSACTION", plan.Setup[0]} {
		_, err = c.ExecContext(ctx, cmd)
		if outcome.unanswered.Load() {
			return nil, engine.ErrPlanStopUnconfirmed
		}
		if err != nil {
			return nil, err
		}
	}
	rs, err := scanPlainPlan(ctx, c, plan.Statement, opts)
	if outcome.unanswered.Load() {
		return nil, engine.ErrPlanStopUnconfirmed
	}
	// ROLLBACK itself only produces a plan while SHOWPLAN_XML is on.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelAnswerTimeout)
	defer cancel()
	for _, cmd := range []string{plan.Teardown[0], "IF @@TRANCOUNT > 0 ROLLBACK TRANSACTION"} {
		_, failure := c.ExecContext(cleanup, cmd)
		if outcome.unanswered.Load() {
			return nil, engine.ErrPlanStopUnconfirmed
		}
		if failure != nil {
			return nil, errors.Join(err, failure)
		}
	}
	clean = true
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return rs, nil
}

var errInvalidPlan = errors.New("sqlserver: expected one estimated plan")

func scanPlainPlan(ctx context.Context, c *sql.Conn, query string, opts cursor.ScanOptions) (*result.ResultSet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// QueryPlainPlan admits one read and enables SHOWPLAN_XML on this pinned
	// connection before calling here. SQL Server estimates without executing it.
	// codeql[go/sql-injection]
	rows, err := c.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	opts.MaxRows = 1
	rs, err := cursor.ScanRowsClosing(rows, opts, func(rows *sql.Rows) error {
		if rows.NextResultSet() {
			return errInvalidPlan
		}
		return errors.Join(rows.Err(), rows.Close())
	})
	if err != nil {
		return nil, err
	}
	if rs.TruncationReason == cursor.TruncationReasonMaxBytes {
		return rs, nil
	}
	if rs.Truncated || len(rs.Rows) != 1 || len(rs.Rows[0]) != 1 || !estimatedXML(rs.Rows[0][0].Text) {
		return nil, errInvalidPlan
	}
	return rs, nil
}

func estimatedXML(body string) bool {
	decoder := xml.NewDecoder(strings.NewReader(body))
	const namespace = "http://schemas.microsoft.com/sqlserver/2004/07/showplan"
	depth := 0
	seen, batch := false, false
	for {
		token, err := decoder.Token()
		if err != nil {
			return errors.Is(err, io.EOF) && depth == 0 && batch
		}
		switch v := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if seen || v.Name.Space != namespace || v.Name.Local != "ShowPlanXML" {
					return false
				}
				seen = true
			}
			if v.Name.Local == "RunTimeCountersPerThread" {
				return false
			}
			// A constant SELECT can have a statement without a QueryPlan element.
			if v.Name.Space == namespace && v.Name.Local == "BatchSequence" && depth == 1 {
				batch = true
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(string(v)) != "" {
				return false
			}
		case xml.Directive:
			return false
		}
	}
}
