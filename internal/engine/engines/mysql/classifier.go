package mysql

import (
	"context"
	"errors"
	"regexp"

	"github.com/bytebase/omni/mysql/ast"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/parser"
)

var _ classifier.AgentClassifier = (*Driver)(nil)

// AgentStatements implements [classifier.AgentClassifier].
func (*Driver) AgentStatements() classifier.AgentStatements {
	return classifier.AgentStatements{Read: true, PlainExplain: true, DML: true, DDL: true}
}

// executableComment matches the start of a comment whose text some servers run
// as SQL: /*! in MySQL and MariaDB, /*M! in MariaDB, and /*T! in TiDB.
var executableComment = regexp.MustCompile(`/\*[MT]?!`)

// ClassifySession implements [transaction.ReadOnlySession].
func (d *registeredDriver) ClassifySession(ctx context.Context, sql string, manual bool) (classifier.Result, error) {
	return ClassifySession(ctx, &d.Driver, sql, manual)
}

// ClassifySession admits only reads and changes that MySQL supports in this
// commit mode. Statements that the MySQL parser does not know are KindUnknown.
func ClassifySession(ctx context.Context, d *Driver, sql string, manual bool) (classifier.Result, error) {
	cl, err := d.Classify(ctx, classifier.Request{SQL: sql, AgentChange: true})
	if err != nil || cl.StatementCount != 1 {
		return classifier.Result{}, err
	}
	tree, _, err := parseMySQL(ctx, sql)
	if err != nil {
		return classifier.Result{}, err
	}
	switch tree.Items[0].(type) {
	case *ast.SelectStmt:
		if cl.Kind == classifier.KindDQL {
			return cl, nil
		}
	case *ast.InsertStmt, *ast.UpdateStmt, *ast.DeleteStmt:
		if cl.Kind == classifier.KindDML {
			return cl, nil
		}
	case *ast.CreateTableStmt, *ast.AlterTableStmt, *ast.DropTableStmt:
		if !manual && cl.Kind == classifier.KindDDL {
			return cl, nil
		}
	}
	return classifier.Result{Kind: classifier.KindUnknown}, nil
}

// Classify implements [classifier.Classifier]. SQL that does not parse is
// KindUnknown, which needs the broad execute permission.
//
// SQL with an executable comment is KindUnknown. The product and version of
// the server decide whether it runs the text of the comment, so what the parser
// sees can differ from what runs. For example, MySQL 8.0 skips the comment in
// SELECT 1 /*!99999 , '*/ INTO OUTFILE "f" -- ' and writes a file, while the
// parser sees a string. The search ignores quotes, because the parser and the
// server can disagree about where a string starts.
func (d *Driver) Classify(ctx context.Context, req classifier.Request) (classifier.Result, error) {
	tree, _, err := parseMySQL(ctx, req.SQL)
	if err != nil {
		var syntaxErr *parser.SyntaxError
		if errors.As(err, &syntaxErr) {
			return classifier.Result{Kind: classifier.KindUnknown, Source: "omni"}, nil
		}
		return classifier.Result{}, err
	}

	kind := classifier.KindUnknown
	for i, node := range tree.Items {
		statementKind := classifyMySQLNode(node)
		if plan, ok := node.(*ast.ExplainStmt); ok && (req.AgentChange || req.PlainExplainOnly && (plan.Analyze || plan.Format != "" || plan.Extended || plan.Partitions)) {
			statementKind = classifier.KindUnknown
		}
		if i == 0 {
			kind = statementKind
		} else {
			kind = combineMySQLKinds(kind, statementKind)
		}
	}
	returnsRows := tree.Len() == 1 && isLockingRead(tree.Items[0])
	if executableComment.MatchString(req.SQL) {
		kind, returnsRows = classifier.KindUnknown, false
	}
	return classifier.Result{
		Kind:           kind,
		Source:         "omni",
		StatementCount: tree.Len(),
		ReturnsRows:    returnsRows,
	}, nil
}

// isLockingRead reports whether node is a SELECT that locks rows and does not
// send them to a file or a variable.
func isLockingRead(node ast.Node) bool {
	if _, ok := node.(*ast.SelectStmt); !ok {
		return false
	}
	locks, diverted := false, false
	ast.Inspect(node, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.SelectStmt:
			locks = locks || n.ForUpdate != nil
			diverted = diverted || n.Into != nil
		case *ast.TableStmt:
			diverted = diverted || n.Into != nil
		}
		return !diverted
	})
	return locks && !diverted
}

func classifyMySQLNode(node ast.Node) classifier.Kind {
	switch n := node.(type) {
	case *ast.SelectStmt:
		return classifyMySQLSelect(n)
	case *ast.TableStmt:
		if n.Into != nil {
			return classifier.KindUnknown
		}
		return classifier.KindDQL
	case *ast.ValuesStmt, *ast.ShowStmt:
		return classifier.KindDQL
	case *ast.ExplainStmt:
		if n.Stmt == nil {
			return classifier.KindUnknown
		}
		return classifyMySQLNode(n.Stmt)
	case *ast.InsertStmt, *ast.UpdateStmt, *ast.DeleteStmt, *ast.LoadDataStmt:
		return classifier.KindDML
	case *ast.CreateDatabaseStmt, *ast.CreateTableStmt, *ast.CreateIndexStmt,
		*ast.CreateViewStmt, *ast.CreateEventStmt, *ast.CreateTriggerStmt,
		*ast.CreateFunctionStmt, *ast.CreateSpatialRefSysStmt,
		*ast.AlterDatabaseStmt,
		*ast.AlterTableStmt, *ast.AlterViewStmt, *ast.AlterEventStmt,
		*ast.AlterRoutineStmt,
		*ast.DropDatabaseStmt, *ast.DropTableStmt, *ast.DropIndexStmt,
		*ast.DropViewStmt, *ast.DropEventStmt, *ast.DropTriggerStmt,
		*ast.DropRoutineStmt, *ast.DropSpatialRefSysStmt,
		*ast.RenameTableStmt, *ast.TruncateStmt:
		return classifier.KindDDL
	default:
		// Statements with no DQL/DML/DDL class (privileges, session and
		// transaction control, procedure calls, administration) stay Unknown
		// so they require the broadest execute permission.
		return classifier.KindUnknown
	}
}

func classifyMySQLSelect(statement *ast.SelectStmt) classifier.Kind {
	if statement == nil {
		return classifier.KindUnknown
	}
	kind := classifier.KindDQL
	ast.Inspect(statement, func(node ast.Node) bool {
		if nested, ok := node.(*ast.SelectStmt); ok && (nested.Into != nil || nested.ForUpdate != nil) {
			kind = classifier.KindUnknown
		}
		return kind != classifier.KindUnknown
	})
	return kind
}

func combineMySQLKinds(left, right classifier.Kind) classifier.Kind {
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
