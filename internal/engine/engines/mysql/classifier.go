package mysql

import (
	"context"
	"errors"
	"regexp"

	"github.com/bytebase/omni/mysql/ast"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/parser"
)

var _ classifier.Classifier = (*Driver)(nil)

// executableComment matches the start of a comment whose text some servers run
// as SQL: /*! in MySQL and MariaDB, /*M! in MariaDB, and /*T! in TiDB.
var executableComment = regexp.MustCompile(`/\*[MT]?!`)

// Classify implements [classifier.Classifier]. SQL that does not parse is
// KindUnknown, which needs the broad execute permission.
//
// SQL with an executable comment is never a read. The product and version of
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
		if i == 0 {
			kind = statementKind
		} else {
			kind = combineMySQLKinds(kind, statementKind)
		}
	}
	if kind == classifier.KindDQL && executableComment.MatchString(req.SQL) {
		kind = classifier.KindUnknown
	}
	return classifier.Result{
		Kind:           kind,
		Source:         "omni",
		StatementCount: tree.Len(),
	}, nil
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
