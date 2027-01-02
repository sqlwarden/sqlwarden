package mysql

import (
	"context"
	"database/sql"
	"regexp"
	"strings"

	"github.com/bytebase/omni/mysql/ast"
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
	if !analyzeStart.MatchString(bare) || excludedForm.MatchString(bare) || strings.ContainsAny(bare, ";\\\x00@#\"") || strings.Contains(bare, "/*") || strings.Contains(bare, "--") {
		return engine.ErrActualPlan
	}
	tree, _, err := parseMySQL(ctx, query)
	if err != nil || tree.Len() != 1 {
		return engine.ErrActualPlan
	}
	sel, ok := tree.Items[0].(*ast.SelectStmt)
	if !ok || classifyMySQLSelect(sel) != classifier.KindDQL {
		return engine.ErrActualPlan
	}
	return nil
}

// Analyze implements [engine.ActualPlanner].
func (d *registeredDriver) Analyze(ctx context.Context, query string, opts cursor.ScanOptions, guard func() error) (engine.ActualPlan, error) {
	if d.InTransaction() || d.pinned != nil || guard() != nil || d.CheckAnalyze(ctx, query) != nil {
		return engine.ActualPlan{}, engine.ErrActualPlan
	}
	c, ok := ctx.Value(pinnedConnKey{}).(*sql.Conn)
	if !ok {
		return engine.ActualPlan{}, engine.ErrActualPlan
	}
	var version, product string
	if c.QueryRowContext(ctx, "SELECT VERSION(), @@version_comment").Scan(&version, &product) != nil || version != "8.0.36" || product != "MySQL Community Server - GPL" {
		return engine.ActualPlan{}, engine.ErrActualPlan
	}
	a := engine.ActualStatement{Begin: "START TRANSACTION READ ONLY", SQL: "EXPLAIN ANALYZE FORMAT=TREE " + query, Column: "EXPLAIN", Format: "tree", Valid: validActualPlan}
	return a.Execute(ctx, c, opts, guard)
}

const metric = `[0-9]+(?:\.[0-9]+)?(?:e[+-]?[0-9]+)?`

var actualRoot = regexp.MustCompile(`^-> .+  ?\(actual time=` + metric + `\.\.` + metric + ` rows=` + metric + ` loops=[1-9][0-9]*\)$`)

func validActualPlan(plan string) bool {
	root, _, _ := strings.Cut(plan, "\n")
	return actualRoot.MatchString(root)
}
