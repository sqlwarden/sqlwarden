package mariadb

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/bytebase/omni/mysql/ast"
	omniparser "github.com/bytebase/omni/mysql/parser"

	"github.com/sqlwarden/internal/engine/classifier"
)

// ClassifyManualCommit implements [transaction.ManualCommitSession].
func (*driver) ClassifyManualCommit(ctx context.Context, sql string) (classifier.Result, error) {
	unknown := classifier.Result{Kind: classifier.KindUnknown, Source: "omni"}
	if err := ctx.Err(); err != nil {
		return unknown, err
	}
	// MariaDB can execute some block comments as SQL. Do not depend on a
	// MySQL parser interpreting comment or escape syntax the same way.
	if !utf8.ValidString(sql) || strings.ContainsAny(sql, "\x00\\\"") || strings.Contains(sql, "/*") {
		return unknown, nil
	}
	// Split consumes client DELIMITER directives, which aren't server SQL.
	sql = strings.Trim(sql, " \t\n\r")
	segments := omniparser.Split(sql)
	if len(segments) != 1 || segments[0].ByteStart != 0 {
		return unknown, nil
	}
	if tail := sql[segments[0].ByteEnd:]; tail != "" && tail != ";" {
		return unknown, nil
	}
	tree, err := omniparser.Parse(sql)
	if ctx.Err() != nil {
		return unknown, ctx.Err()
	}
	if err != nil || tree.Len() != 1 {
		return unknown, nil
	}
	root := tree.Items[0]
	kind := manualRootKind(root)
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

func manualRootKind(node ast.Node) classifier.Kind {
	switch n := node.(type) {
	case *ast.SelectStmt:
		if manualSelect(n) {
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

func manualSelect(n *ast.SelectStmt) bool {
	return n.Into == nil && n.ForUpdate == nil && !n.CalcFoundRows && n.TableSource == nil && n.ValuesSource == nil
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
	case *ast.JoinClause, *ast.SubqueryExpr, *ast.ExistsExpr:
		return read
	case *ast.SelectStmt:
		return read && manualSelect(n)
	case *ast.FuncCallExpr:
		return read && n.Star && n.Schema == "" && strings.EqualFold(n.Name, "COUNT") && n.Over == nil
	default:
		return false
	}
}
