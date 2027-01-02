package postgres

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/bytebase/omni/pg/ast"
	"github.com/jackc/pgx/v5"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
)

var excludedForm = regexp.MustCompile(`(?i)\b(table|values|into|lock|for|insert|update|delete|merge|explain)\b`)

var analyzeStart = regexp.MustCompile(`(?i)^(select|with)\b`)

// CheckAnalyze implements [engine.ActualPlanner].
func (*registeredDriver) CheckAnalyze(ctx context.Context, query string) error {
	// Reject ambiguous delimiters even inside literals. The wrapper and the
	// server must not disagree with the offline parser about statement boundaries.
	bare := strings.TrimSuffix(strings.TrimSpace(query), ";")
	if !analyzeStart.MatchString(bare) || excludedForm.MatchString(bare) || strings.ContainsAny(bare, ";\\\x00") || strings.Contains(bare, "/*") || strings.Contains(bare, "--") {
		return engine.ErrActualPlan
	}
	stmts, _, err := parsePostgres(ctx, query)
	if err != nil || len(stmts) != 1 {
		return engine.ErrActualPlan
	}
	sel, ok := stmts[0].AST.(*ast.SelectStmt)
	if !ok || classifyPostgresSelect(sel) != classifier.KindDQL {
		return engine.ErrActualPlan
	}
	return nil
}

// Analyze implements [engine.ActualPlanner].
func (d *registeredDriver) Analyze(ctx context.Context, query string, opts cursor.ScanOptions, guard func() error) (engine.ActualPlan, error) {
	if d.InTransaction() || d.pinned != nil || guard() != nil || d.CheckAnalyze(ctx, query) != nil {
		return engine.ActualPlan{}, engine.ErrActualPlan
	}
	if d.config == nil || d.config.DefaultQueryExecMode != pgx.QueryExecModeCacheStatement {
		return engine.ActualPlan{}, engine.ErrActualPlan
	}
	c, err := d.db.Conn(ctx)
	if err != nil {
		return engine.ActualPlan{}, engine.ErrActualPlan
	}
	defer func() { _ = c.Close() }()
	var version string
	if c.QueryRowContext(ctx, "SELECT pg_catalog.version()").Scan(&version) != nil || !strings.HasPrefix(version, "PostgreSQL 16.") {
		return engine.ActualPlan{}, engine.ErrActualPlan
	}
	a := engine.ActualStatement{Begin: "BEGIN READ ONLY", SQL: "EXPLAIN (ANALYZE, FORMAT JSON) " + query, Column: "QUERY PLAN", Format: "json", Valid: validActualPlan}
	return a.Execute(ctx, c, opts, guard)
}

func validActualPlan(plan string) bool {
	var reports []struct {
		Plan struct {
			Node  string   `json:"Node Type"`
			Rows  *float64 `json:"Actual Rows"`
			Loops *float64 `json:"Actual Loops"`
			Total *float64 `json:"Actual Total Time"`
		}
		Execution *float64 `json:"Execution Time"`
	}
	if json.Unmarshal([]byte(plan), &reports) != nil || len(reports) != 1 {
		return false
	}
	r := reports[0]
	return r.Execution != nil && *r.Execution >= 0 && r.Plan.Node != "" && r.Plan.Rows != nil && *r.Plan.Rows >= 0 && r.Plan.Loops != nil && *r.Plan.Loops > 0 && r.Plan.Total != nil && *r.Plan.Total >= 0
}
