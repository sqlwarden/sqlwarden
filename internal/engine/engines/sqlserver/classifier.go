package sqlserver

import (
	"context"
	"errors"
	"strings"

	"github.com/bytebase/omni/mssql/ast"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/parser"
)

var _ classifier.AgentClassifier = (*Driver)(nil)

// AgentStatements implements [classifier.AgentClassifier].
func (*Driver) AgentStatements() classifier.AgentStatements {
	return classifier.AgentStatements{Read: true, DML: true, DDL: true}
}

// Classify implements [classifier.Classifier]. SQL that does not parse is
// KindUnknown, which needs the broad execute permission.
func (d *Driver) Classify(ctx context.Context, req classifier.Request) (classifier.Result, error) {
	statements, _, err := parseSQLServer(ctx, req.SQL)
	if err != nil {
		var syntaxErr *parser.SyntaxError
		if errors.As(err, &syntaxErr) {
			return classifier.Result{Kind: classifier.KindUnknown, Source: "omni"}, nil
		}
		return classifier.Result{}, err
	}

	kind := classifier.KindUnknown
	returnsRows := len(statements) > 0
	for i, statement := range statements {
		statementKind := classifySQLServerNode(statement.AST)
		selected, ok := statement.AST.(*ast.SelectStmt)
		returnsRows = returnsRows && ok && !selectsInto(selected)
		if i == 0 {
			kind = statementKind
		} else {
			kind = combineSQLServerKinds(kind, statementKind)
		}
	}
	return classifier.Result{
		Kind:           kind,
		Source:         "omni",
		StatementCount: len(statements),
		ReturnsRows:    returnsRows,
	}, nil
}

func classifySQLServerNode(node ast.Node) classifier.Kind {
	switch n := node.(type) {
	case *ast.SelectStmt:
		if takesLastingLock(n) || runsHiddenQuery(n) {
			return classifier.KindUnknown
		}
		if selectsInto(n) {
			return classifier.KindDDL
		}
		return classifier.KindDQL
	case *ast.InsertStmt:
		// EXEC can run any SQL, so it needs the same permission here as alone.
		if _, executes := n.Source.(*ast.ExecStmt); executes || runsHiddenQuery(n) {
			return classifier.KindUnknown
		}
		return classifier.KindDML
	case *ast.UpdateStmt, *ast.DeleteStmt, *ast.MergeStmt, *ast.BulkInsertStmt:
		if runsHiddenQuery(n) {
			return classifier.KindUnknown
		}
		return classifier.KindDML
	case *ast.CreateTableStmt, *ast.AlterTableStmt, *ast.DropStmt,
		*ast.CreateIndexStmt, *ast.AlterIndexStmt,
		*ast.CreateViewStmt, *ast.CreateTriggerStmt,
		*ast.CreateFunctionStmt, *ast.CreateProcedureStmt,
		*ast.CreateDatabaseStmt, *ast.AlterDatabaseStmt,
		*ast.CreateSchemaStmt, *ast.AlterSchemaStmt,
		*ast.CreateSequenceStmt, *ast.AlterSequenceStmt,
		*ast.RenameStmt, *ast.TruncateStmt:
		return classifier.KindDDL
	default:
		return classifier.KindUnknown
	}
}

// selectsInto reports whether statement creates a table with SELECT ... INTO,
// which can also be a temporary table.
func selectsInto(statement *ast.SelectStmt) bool {
	into := false
	ast.Inspect(statement, func(node ast.Node) bool {
		if nested, ok := node.(*ast.SelectStmt); ok && nested.IntoTable != nil {
			into = true
		}
		return !into
	})
	return into
}

// tableHints lists the table hints of SQL Server and whether a read with the
// hint keeps other sessions from changing the data for longer than a plain read
// does. TABLOCK gives its lock back when the statement ends, but until then,
// also while a result is only half read, it locks the whole table. A plain read
// locks one page or row at a time.
var tableHints = map[string]bool{
	"HOLDLOCK":       true,
	"REPEATABLEREAD": true,
	"SERIALIZABLE":   true,
	"TABLOCK":        true,
	"TABLOCKX":       true,
	"UPDLOCK":        true,
	"XLOCK":          true,

	"FORCESCAN":                false,
	"FORCESEEK":                false,
	"IGNORE_CONSTRAINTS":       false,
	"IGNORE_TRIGGERS":          false,
	"INDEX":                    false,
	"KEEPDEFAULTS":             false,
	"KEEPIDENTITY":             false,
	"NOEXPAND":                 false,
	"NOLOCK":                   false,
	"NOWAIT":                   false,
	"PAGLOCK":                  false,
	"READCOMMITTED":            false,
	"READCOMMITTEDLOCK":        false,
	"READPAST":                 false,
	"READUNCOMMITTED":          false,
	"ROWLOCK":                  false,
	"SNAPSHOT":                 false,
	"SPATIAL_WINDOW_MAX_CELLS": false,
}

// takesLastingLock reports whether statement has a table hint that locks data
// against changes by others, or a hint that is not in tableHints.
func takesLastingLock(statement *ast.SelectStmt) bool {
	locks := false
	ast.Inspect(statement, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.TableHint:
			hintLocks, known := tableHints[strings.ToUpper(n.Name)]
			locks = locks || hintLocks || !known
		case *ast.AliasedTableRef:
			call, ok := n.Table.(*ast.FuncCallExpr)
			locks = locks || ok && hasLockingArgument(call)
		}
		return !locks
	})
	return locks
}

// hasLockingArgument reports whether call is a table with a locking hint in the
// old form without WITH, such as prices (UPDLOCK). It parses like a call of a
// table function with a column as its argument. A name that is no hint is such a
// column, because the server refuses unknown hints in this form.
func hasLockingArgument(call *ast.FuncCallExpr) bool {
	if call.Args == nil {
		return false
	}
	for _, argument := range call.Args.Items {
		for {
			paren, ok := argument.(*ast.ParenExpr)
			if !ok {
				break
			}
			argument = paren.Expr
		}
		column, ok := argument.(*ast.ColumnRef)
		if ok && column.Table == "" && tableHints[strings.ToUpper(column.Column)] {
			return true
		}
	}
	return false
}

// runsHiddenQuery reports whether statement passes the text of a query to
// another server with OPENQUERY or OPENROWSET. The text can also change data
// there. OPENROWSET with an object name instead of a query only reads it.
func runsHiddenQuery(statement ast.Node) bool {
	hidden := false
	ast.Inspect(statement, func(node ast.Node) bool {
		call, ok := node.(*ast.FuncCallExpr)
		if !ok || call.Name == nil || call.Name.Schema != "" {
			return !hidden
		}
		switch strings.ToUpper(call.Name.Object) {
		case "OPENQUERY":
			hidden = true
		case "OPENROWSET":
			hidden = hidden || !namesRemoteObject(call)
		}
		return !hidden
	})
	return hidden
}

func namesRemoteObject(openRowset *ast.FuncCallExpr) bool {
	if openRowset.Args == nil || len(openRowset.Args.Items) != 3 {
		return false
	}
	_, ok := openRowset.Args.Items[2].(*ast.TableRef)
	return ok
}

func combineSQLServerKinds(left, right classifier.Kind) classifier.Kind {
	if left == classifier.KindUnknown || right == classifier.KindUnknown {
		return classifier.KindUnknown
	}
	if left == classifier.KindDQL {
		return right
	}
	if right == classifier.KindDQL || left == right {
		return left
	}
	return classifier.KindUnknown
}
