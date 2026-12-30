package postgres

import (
	"context"
	"errors"

	"github.com/bytebase/omni/pg/ast"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/parser"
)

var _ classifier.AgentClassifier = (*Driver)(nil)

// AgentStatements implements [classifier.AgentClassifier].
func (*Driver) AgentStatements() classifier.AgentStatements {
	return classifier.AgentStatements{Read: true, PlainExplain: true, DML: true, DDL: true}
}

// TransactionalDDL marks the table changes admitted by ClassifySession in manual commit mode.
func (*registeredDriver) TransactionalDDL() {}

// ClassifySession implements [transaction.ReadOnlySession].
func (d *registeredDriver) ClassifySession(ctx context.Context, sql string, manual bool) (classifier.Result, error) {
	return ClassifySession(ctx, &d.Driver, sql, manual)
}

// ClassifySession admits only reads and changes that PostgreSQL supports in this
// commit mode. Statements that the PostgreSQL parser does not know are
// KindUnknown.
func ClassifySession(ctx context.Context, d *Driver, sql string, manual bool) (classifier.Result, error) {
	cl, err := d.Classify(ctx, classifier.Request{SQL: sql, AgentChange: true})
	if err != nil || cl.StatementCount != 1 {
		return classifier.Result{}, err
	}
	statements, _, err := parsePostgres(ctx, sql)
	if err != nil {
		return classifier.Result{}, err
	}
	node := statements[0].AST
	if _, ok := node.(*ast.SelectStmt); ok && cl.Kind == classifier.KindDQL {
		return cl, nil
	}
	if batchChange(node) {
		return cl, nil
	}
	if !manual {
		switch node.(type) {
		case *ast.CreateStmt, *ast.AlterTableStmt, *ast.DropStmt:
			return cl, nil
		}
	}
	return classifier.Result{Kind: classifier.KindUnknown}, nil
}

// Classify implements [classifier.Classifier]. SQL that does not parse is
// KindUnknown, which needs the broad execute permission.
func (d *Driver) Classify(ctx context.Context, req classifier.Request) (classifier.Result, error) {
	return classifyPostgres(ctx, req, false)
}

// ClassifyBatchEntry admits only changes PostgreSQL runs in the caller's
// transaction. Compatible engines embed Driver, not registeredDriver.
func (*registeredDriver) ClassifyBatchEntry(ctx context.Context, sql string) (classifier.Result, error) {
	return classifyPostgres(ctx, classifier.Request{SQL: sql, AgentChange: true}, true)
}

func classifyPostgres(ctx context.Context, req classifier.Request, batch bool) (classifier.Result, error) {
	statements, _, err := parsePostgres(ctx, req.SQL)
	if err != nil {
		var syntaxErr *parser.SyntaxError
		if errors.As(err, &syntaxErr) {
			return classifier.Result{Kind: classifier.KindUnknown, Source: "omni"}, nil
		}
		return classifier.Result{}, err
	}

	if batch && (len(statements) != 1 || !batchChange(statements[0].AST)) {
		return classifier.Result{Kind: classifier.KindUnknown, Source: "omni", StatementCount: len(statements)}, nil
	}
	kind := classifier.KindUnknown
	for i, statement := range statements {
		statementKind := classifyPostgresNode(statement.AST)
		if plan, ok := statement.AST.(*ast.ExplainStmt); ok && (req.AgentChange || req.PlainExplainOnly && plan.Options != nil && len(plan.Options.Items) > 0) {
			statementKind = classifier.KindUnknown
		}
		if i == 0 {
			kind = statementKind
		} else {
			kind = combineKinds(kind, statementKind)
		}
	}
	return classifier.Result{
		Kind:           kind,
		Source:         "omni",
		StatementCount: len(statements),
		// The server refuses a script that is run for its rows.
		ReturnsRows: len(statements) == 1 && isLockingRead(statements[0].AST),
	}, nil
}

func batchChange(node ast.Node) bool {
	switch n := node.(type) {
	case *ast.InsertStmt:
		return n.WithClause == nil
	case *ast.UpdateStmt:
		return n.WithClause == nil
	case *ast.DeleteStmt:
		return n.WithClause == nil
	case *ast.CreateStmt:
		return n.AccessMethod == "" && n.InhRelations == nil && n.Partspec == nil && n.Partbound == nil
	case *ast.AlterTableStmt:
		if n.ObjType != int(ast.OBJECT_TABLE) || n.Cmds == nil || n.Cmds.Len() != 1 {
			return false
		}
		cmd, ok := n.Cmds.Items[0].(*ast.AlterTableCmd)
		return ok && cmd.Subtype == int(ast.AT_AddColumn)
	}
	return false
}

// isLockingRead reports whether node is a SELECT that locks rows and does
// nothing else that a plain read does not.
func isLockingRead(node ast.Node) bool {
	if _, ok := node.(*ast.SelectStmt); !ok {
		return false
	}
	locks, writes := false, false
	ast.Inspect(node, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.SelectStmt:
			locks = locks || n.LockingClause != nil && n.LockingClause.Len() > 0
			writes = writes || n.IntoClause != nil
		case *ast.InsertStmt, *ast.UpdateStmt, *ast.DeleteStmt, *ast.MergeStmt:
			writes = true
		}
		return !writes
	})
	return locks && !writes
}

func classifyPostgresNode(node ast.Node) classifier.Kind {
	switch n := node.(type) {
	case *ast.SelectStmt:
		return classifyPostgresSelect(n)
	case *ast.VariableShowStmt:
		return classifier.KindDQL
	case *ast.ExplainStmt:
		return classifyPostgresNode(n.Query)
	case *ast.CopyStmt:
		if n.IsProgram || n.Filename != "" {
			return classifier.KindUnknown
		}
		return classifier.KindDML
	case *ast.InsertStmt, *ast.UpdateStmt, *ast.DeleteStmt, *ast.MergeStmt,
		*ast.RefreshMatViewStmt:
		return classifier.KindDML
	case *ast.CreateStmt, *ast.DropStmt, *ast.AlterTableStmt,
		*ast.CreateTableAsStmt, *ast.CreateSeqStmt, *ast.CreateSchemaStmt,
		*ast.CreatedbStmt, *ast.CreateFunctionStmt, *ast.IndexStmt,
		*ast.CreateExtensionStmt, *ast.CreateTrigStmt, *ast.CreateEventTrigStmt,
		*ast.CreateDomainStmt, *ast.CreateConversionStmt, *ast.CreateCastStmt,
		*ast.CreateOpClassStmt, *ast.CreateOpFamilyStmt, *ast.CreatePolicyStmt,
		*ast.CreateAmStmt, *ast.CreateTransformStmt, *ast.CreateStatsStmt,
		*ast.CreateTableSpaceStmt, *ast.CreateFdwStmt,
		*ast.CreateForeignServerStmt, *ast.CreateForeignTableStmt,
		*ast.CreatePLangStmt, *ast.ViewStmt, *ast.AlterSeqStmt,
		*ast.AlterDatabaseStmt, *ast.AlterDatabaseSetStmt,
		*ast.AlterFunctionStmt, *ast.AlterCollationStmt,
		*ast.AlterDomainStmt, *ast.AlterExtensionStmt,
		*ast.AlterExtensionContentsStmt, *ast.AlterFdwStmt,
		*ast.AlterForeignServerStmt, *ast.AlterOpFamilyStmt,
		*ast.AlterEventTrigStmt, *ast.AlterObjectDependsStmt,
		*ast.AlterObjectSchemaStmt, *ast.AlterOwnerStmt,
		*ast.AlterOperatorStmt, *ast.AlterTypeStmt, *ast.AlterEnumStmt,
		*ast.AlterStatsStmt, *ast.AlterTableSpaceOptionsStmt,
		*ast.CompositeTypeStmt, *ast.AlterTSConfigurationStmt,
		*ast.AlterTSDictionaryStmt, *ast.DropdbStmt, *ast.TruncateStmt,
		*ast.CommentStmt, *ast.RenameStmt, *ast.SecLabelStmt,
		*ast.RuleStmt, *ast.ReindexStmt:
		return classifier.KindDDL
	default:
		// Statements with no DQL/DML/DDL class (privileges, session and
		// transaction control, procedure calls, administration) stay Unknown
		// so they require the broadest execute permission.
		return classifier.KindUnknown
	}
}

func classifyPostgresSelect(statement *ast.SelectStmt) classifier.Kind {
	if statement == nil {
		return classifier.KindUnknown
	}
	kind := classifier.KindDQL
	ast.Inspect(statement, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.SelectStmt:
			if n.IntoClause != nil {
				kind = combineKinds(kind, classifier.KindDDL)
			}
			if n.LockingClause != nil && n.LockingClause.Len() > 0 {
				kind = classifier.KindUnknown
			}
		case *ast.InsertStmt, *ast.UpdateStmt, *ast.DeleteStmt, *ast.MergeStmt,
			*ast.CopyStmt, *ast.RefreshMatViewStmt:
			kind = combineKinds(kind, classifier.KindDML)
		}
		return kind != classifier.KindUnknown
	})
	return kind
}

func combineKinds(left, right classifier.Kind) classifier.Kind {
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
