package sqlite

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/rqlite/sql"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/parser"
)

// ClassifyManualCommit implements [transaction.ManualCommitSession].
func (*sqliteDriver) ClassifyManualCommit(ctx context.Context, statement string) (classifier.Result, error) {
	cl, _, err := parseManualSQL(ctx, statement)
	return cl, err
}

func parseManualSQL(ctx context.Context, statement string) (classifier.Result, map[string]struct{}, error) {
	unknown := classifier.Result{Kind: classifier.KindUnknown, Source: "rqlite"}
	if !utf8.ValidString(statement) || sqliteHasNUL(statement) || parser.HasExtraAgentDelimiter(statement) {
		return unknown, nil, nil
	}
	stmts, _, err := parseSQLite(ctx, statement)
	var syntax *parser.SyntaxError
	if err != nil && !errors.As(err, &syntax) {
		return unknown, nil, err
	}
	if len(stmts) != 1 {
		return unknown, nil, nil
	}
	tables := make(map[string]struct{})
	kind := manualRoot(stmts[0], tables)
	if kind == classifier.KindUnknown {
		return unknown, nil, nil
	}
	allowed := true
	_, err = sql.Walk(walkFunc(func(node sql.Node) bool {
		allowed = allowed && (node == stmts[0] || manualChild(node, kind == classifier.KindDQL, tables))
		return allowed
	}), stmts[0])
	if err != nil || !allowed {
		return unknown, nil, err
	}
	return classifier.Result{Kind: kind, Source: "rqlite", StatementCount: 1}, tables, nil
}

func manualRoot(stmt sql.Statement, tables map[string]struct{}) classifier.Kind {
	switch n := stmt.(type) {
	case *sql.SelectStatement:
		if n.Select.IsValid() && n.WithClause == nil && n.Compound == nil {
			return classifier.KindDQL
		}
	case *sql.InsertStatement:
		if ordinaryChange(n) && n.Insert.IsValid() && !n.InsertOr.IsValid() && n.Select == nil &&
			n.UpsertClause == nil && len(n.ValueLists) > 0 && manualTable(n.Schema, n.Table, tables) {
			return classifier.KindDML
		}
	case *sql.UpdateStatement:
		if ordinaryChange(n) && !n.UpdateOr.IsValid() && n.Source == nil {
			return classifier.KindDML
		}
	case *sql.DeleteStatement:
		if ordinaryChange(n) && n.LimitExpr == nil && len(n.OrderingTerms) == 0 {
			return classifier.KindDML
		}
	}
	return classifier.KindUnknown
}

func manualChild(node sql.Node, read bool, tables map[string]struct{}) bool {
	switch n := node.(type) {
	case *sql.Ident, *sql.QualifiedRef, *sql.ResultColumn, *sql.Assignment, *sql.ExprList, *sql.Range,
		*sql.StringLit, *sql.NumberLit, *sql.NullLit, *sql.BoolLit, *sql.BlobLit,
		*sql.BinaryExpr, *sql.UnaryExpr, *sql.ParenExpr, *sql.OrderingTerm:
		return true
	case *sql.JoinClause, *sql.JoinOperator, *sql.OnConstraint, *sql.UsingConstraint:
		return read
	case *sql.QualifiedTableName:
		return n.Index == nil && manualTable(n.Schema, n.Name, tables)
	case *sql.Call:
		return read && n.Name != nil && strings.EqualFold(n.Name.Name, "count") && n.Star.IsValid() &&
			!n.Distinct.IsValid() && len(n.Args) == 0 && n.Filter == nil && n.Over == nil
	default:
		return false
	}
}

func manualTable(schema, name *sql.Ident, tables map[string]struct{}) bool {
	if schema != nil && !strings.EqualFold(schema.Name, "main") {
		return false
	}
	if name == nil || name.Name == "" || strings.HasPrefix(strings.ToLower(name.Name), "sqlite_") {
		return false
	}
	tables[name.Name] = struct{}{}
	return true
}
