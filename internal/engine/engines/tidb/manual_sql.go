package tidb

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/bytebase/omni/tidb/ast"
	"github.com/bytebase/omni/tidb/parser"

	"github.com/sqlwarden/internal/engine/classifier"
)

// ClassifyManualCommit implements [transaction.ManualCommitSession].
func (*driver) ClassifyManualCommit(ctx context.Context, sql string) (classifier.Result, error) {
	unknown := classifier.Result{Kind: classifier.KindUnknown, Source: "omni"}
	if err := ctx.Err(); err != nil {
		return unknown, err
	}
	// TiDB can execute vendor comments as SQL. Restrict string syntax to
	// quoting rules shared by the parser and TiDB.
	if !utf8.ValidString(sql) || strings.ContainsAny(sql, "\x00\\\"") || strings.Contains(sql, "/*") {
		return unknown, nil
	}
	sql = strings.Trim(sql, " \t\n\r")
	parts := parser.Split(sql)
	if len(parts) != 1 || parts[0].ByteStart != 0 {
		return unknown, nil
	}
	if tail := sql[parts[0].ByteEnd:]; tail != "" && tail != ";" {
		return unknown, nil
	}
	tree, err := parser.Parse(sql)
	if ctx.Err() != nil {
		return unknown, ctx.Err()
	}
	if err != nil || tree.Len() != 1 {
		return unknown, nil
	}
	root := tree.Items[0]
	kind := manualKind(root)
	if kind == classifier.KindUnknown {
		return unknown, nil
	}
	allowed := true
	ast.Inspect(root, func(node ast.Node) bool {
		allowed = allowed && (node == root || manualChild(node, kind == classifier.KindDQL))
		return allowed
	})
	if !allowed {
		return unknown, nil
	}
	return classifier.Result{Kind: kind, Source: "omni", StatementCount: 1}, nil
}

func manualKind(node ast.Node) classifier.Kind {
	switch n := node.(type) {
	case *ast.SelectStmt:
		if n.Into == nil && n.ForUpdate == nil && !n.CalcFoundRows && n.SetOp == ast.SetOpNone && n.ParenSource == nil {
			return classifier.KindDQL
		}
	case *ast.InsertStmt:
		if n.Table != nil && len(n.Values) > 0 && !n.IsReplace && n.Priority == ast.InsertPriorityNone && !n.Ignore &&
			n.Select == nil && n.TableSource == nil && len(n.OnDuplicateKey)+len(n.Partitions)+len(n.Returning)+len(n.SetList) == 0 && n.RowAlias == "" {
			return classifier.KindDML
		}
	case *ast.UpdateStmt:
		if manualTable(n.Tables) && !n.Ignore && !n.LowPriority {
			return classifier.KindDML
		}
	case *ast.DeleteStmt:
		if manualTable(n.Tables) && len(n.Using) == 0 && !n.Ignore && !n.LowPriority && !n.Quick {
			return classifier.KindDML
		}
	}
	return classifier.KindUnknown
}

func manualTable(tables []ast.TableExpr) bool {
	if len(tables) != 1 {
		return false
	}
	_, ok := tables[0].(*ast.TableRef)
	return ok
}

func manualChild(node ast.Node, read bool) bool {
	switch n := node.(type) {
	case *ast.ResTarget, *ast.Assignment, *ast.ColumnRef, *ast.StarExpr,
		*ast.StringLit, *ast.IntLit, *ast.FloatLit, *ast.BoolLit, *ast.NullLit, *ast.HexLit, *ast.BitLit, *ast.TemporalLit,
		*ast.UnaryExpr, *ast.ParenExpr, *ast.InExpr, *ast.BetweenExpr, *ast.IsExpr, *ast.LikeExpr,
		*ast.CaseExpr, *ast.CaseWhen, *ast.OrderByItem, *ast.Limit:
		return true
	case *ast.TableRef:
		return len(n.Partitions) == 0 && len(n.IndexHints) == 0
	case *ast.BinaryExpr:
		return n.Op != ast.BinOpAssign
	case *ast.JoinClause:
		return read
	case *ast.FuncCallExpr:
		return read && n.Star && n.Schema == "" && strings.EqualFold(n.Name, "COUNT") && n.Over == nil
	default:
		return false
	}
}
