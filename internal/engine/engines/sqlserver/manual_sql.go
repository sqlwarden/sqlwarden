package sqlserver

import (
	"context"
	"strings"
	"unicode/utf8"

	omnimssql "github.com/bytebase/omni/mssql"
	"github.com/bytebase/omni/mssql/ast"
	"github.com/sqlwarden/internal/engine/classifier"
)

// ClassifyManualCommit admits one ordinary read or row change. Its checks cover
// direct SQL only; target objects may still have effects outside the transaction.
func (*Driver) ClassifyManualCommit(ctx context.Context, sql string) (classifier.Result, error) {
	unknown := classifier.Result{Kind: classifier.KindUnknown, Source: "omni"}
	if err := ctx.Err(); err != nil {
		return unknown, err
	}
	if !utf8.ValidString(sql) || asciiSpacing.Replace(sql) != sql || clientBulkCopy(sql) || !languageBatch(sql) {
		return unknown, nil
	}
	// Unlike the editor parser this must not skip client batch delimiters.
	parsed, err := omnimssql.Parse(sql)
	if ctx.Err() != nil {
		return unknown, ctx.Err()
	}
	if err != nil || len(parsed) != 1 {
		return unknown, nil
	}
	end := parsed[0].ByteEnd
	if end <= 0 || end > len(sql) || strings.TrimSpace(sql[end:]) != "" {
		return unknown, nil
	}
	root := parsed[0].AST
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

func manualRootKind(root ast.Node) classifier.Kind {
	switch n := root.(type) {
	case *ast.SelectStmt:
		if manualSelect(n) {
			return classifier.KindDQL
		}
	case *ast.InsertStmt:
		_, table := n.Relation.(*ast.TableRef)
		if _, values := n.Source.(*ast.ValuesClause); table && values && n.OutputClause == nil {
			return classifier.KindDML
		}
	case *ast.UpdateStmt:
		if _, table := n.Relation.(*ast.TableRef); table && n.FromClause == nil && n.OutputClause == nil {
			return classifier.KindDML
		}
	case *ast.DeleteStmt:
		if _, table := n.Relation.(*ast.TableRef); table && n.FromClause == nil && n.OutputClause == nil {
			return classifier.KindDML
		}
	}
	return classifier.KindUnknown
}

func manualSelect(n *ast.SelectStmt) bool {
	return n.IntoTable == nil && n.WithClause == nil && n.ForClause == nil && n.OptionClause == nil
}

// New AST kinds are not admitted by default. In particular the grammar has
// distinct nodes for sequence access, variable assignment and method calls.
func manualChild(node ast.Node, read bool) bool {
	switch n := node.(type) {
	case *ast.List, *ast.String, *ast.StarExpr, *ast.Literal,
		*ast.ResTarget, *ast.BinaryExpr, *ast.UnaryExpr, *ast.ParenExpr,
		*ast.BetweenExpr, *ast.InExpr, *ast.LikeExpr, *ast.IsExpr,
		*ast.OrderByItem, *ast.TopClause, *ast.FetchClause, *ast.JoinClause, *ast.ValuesClause:
		return true
	case *ast.ColumnRef:
		return n.Server == "" && n.Database == ""
	case *ast.TableRef:
		return n.Server == "" && n.Database == "" && !strings.HasPrefix(n.Object, "#") && n.Hints == nil
	case *ast.SetExpr:
		return n.Column != nil && n.Variable == "" && n.VarColumn == nil && !n.WriteMethod
	case *ast.FuncCallExpr:
		return read && n.Star && n.Name != nil && n.Name.Schema == "" && strings.EqualFold(n.Name.Object, "COUNT")
	case *ast.SelectStmt:
		return read && manualSelect(n)
	default:
		return false
	}
}
