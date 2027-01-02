package postgres

import (
	"context"
	"strings"

	omnpg "github.com/bytebase/omni/pg"
	"github.com/bytebase/omni/pg/ast"
	"github.com/sqlwarden/internal/engine/classifier"
)

// ClassifyBasicManualStatement admits ordinary reads and simple row changes for
// PostgreSQL-compatible managed sessions. It does not verify any target state.
func ClassifyBasicManualStatement(ctx context.Context, sql string) (classifier.Result, error) {
	if err := ctx.Err(); err != nil {
		return classifier.Result{}, err
	}
	unknown := classifier.Result{Kind: classifier.KindUnknown}
	if strings.ContainsRune(sql, 0) {
		return unknown, nil
	}
	stmts, err := omnpg.Parse(sql)
	if ctx.Err() != nil {
		return classifier.Result{}, ctx.Err()
	}
	if err != nil || len(stmts) != 1 {
		return unknown, nil
	}
	root := stmts[0].AST
	kind := manualKind(root)
	if kind == classifier.KindUnknown {
		return unknown, nil
	}
	admitted := true
	ast.Inspect(root, func(node ast.Node) bool {
		if node != nil && node != root && !manualNode(node) {
			admitted = false
		}
		return admitted
	})
	if !admitted {
		return unknown, nil
	}
	return classifier.Result{Kind: kind, Source: "omni", StatementCount: 1}, nil
}

func manualKind(node ast.Node) classifier.Kind {
	switch n := node.(type) {
	case *ast.SelectStmt:
		if manualNode(n) && n.ValuesLists == nil {
			return classifier.KindDQL
		}
	case *ast.InsertStmt:
		values, ok := n.SelectStmt.(*ast.SelectStmt)
		if ok && values.ValuesLists != nil && n.WithClause == nil && n.OnConflictClause == nil && n.ReturningList == nil && n.Override == 0 {
			return classifier.KindDML
		}
	case *ast.UpdateStmt:
		if n.WithClause == nil && n.FromClause == nil && n.ReturningList == nil {
			return classifier.KindDML
		}
	case *ast.DeleteStmt:
		if n.WithClause == nil && n.UsingClause == nil && n.ReturningList == nil {
			return classifier.KindDML
		}
	}
	return classifier.KindUnknown
}

func manualNode(node ast.Node) bool {
	switch n := node.(type) {
	case *ast.SelectStmt:
		return n.WithClause == nil && n.IntoClause == nil && n.LockingClause == nil && n.WindowClause == nil
	case *ast.RangeVar:
		return n.Catalogname == ""
	case *ast.A_Expr:
		return n.Name == nil || n.Name.Len() == 1
	case *ast.SortBy:
		return n.UseOp == nil
	case *ast.FuncCall:
		return manualCount(n)
	case *ast.List, *ast.RangeSubselect, *ast.JoinExpr, *ast.Alias, *ast.ResTarget, *ast.ColumnRef, *ast.A_Star,
		*ast.A_Const, *ast.Integer, *ast.Float, *ast.Boolean, *ast.String, *ast.BitString,
		*ast.BoolExpr, *ast.NullTest, *ast.BooleanTest:
		return true
	default:
		return false
	}
}

func manualCount(n *ast.FuncCall) bool {
	if !n.AggStar || n.Funcname == nil || n.Funcname.Len() != 1 || n.Args != nil || n.AggOrder != nil || n.AggFilter != nil || n.Over != nil {
		return false
	}
	name, ok := n.Funcname.Items[0].(*ast.String)
	return ok && name.Str == "count"
}
