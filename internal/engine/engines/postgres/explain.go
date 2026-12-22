package postgres

import (
	"context"
	"fmt"

	"github.com/bytebase/omni/pg/ast"

	"github.com/sqlwarden/internal/engine/explain"
)

var _ explain.Explainer = (*Driver)(nil)

var postgresExplainSpec = explain.Spec{SupportsAnalyze: true}

// ExplainSpec implements [explain.Explainer].
func (*Driver) ExplainSpec() explain.Spec { return postgresExplainSpec }

// Explain implements [explain.Explainer].
func (*Driver) Explain(sql string, mode explain.Mode) (explain.Plan, error) {
	if err := validateExplainable(sql); err != nil {
		return explain.Plan{}, err
	}
	switch mode {
	case explain.ModePlain:
		return explain.Plan{Statement: fmt.Sprintf("EXPLAIN (FORMAT TEXT) %s", sql)}, nil
	case explain.ModeAnalyze:
		return explain.Plan{Statement: fmt.Sprintf("EXPLAIN (ANALYZE, FORMAT TEXT) %s", sql)}, nil
	default:
		return explain.Plan{}, explain.ErrUnsupported
	}
}

// validateExplainable checks that sql is exactly one statement and not
// already an EXPLAIN, returning explain.ErrMultipleStatements or
// explain.ErrAlreadyExplained respectively. A parse failure is left for the
// target database to report, so it does not fail validation here.
func validateExplainable(sql string) error {
	statements, _, err := parsePostgres(context.Background(), sql)
	if err != nil {
		return nil
	}
	if len(statements) != 1 {
		return explain.ErrMultipleStatements
	}
	if _, ok := statements[0].AST.(*ast.ExplainStmt); ok {
		return explain.ErrAlreadyExplained
	}
	return nil
}
