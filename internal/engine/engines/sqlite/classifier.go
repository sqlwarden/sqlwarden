package sqlite

import (
	"context"
	"errors"
	"strings"

	rqlitesql "github.com/rqlite/sql"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/parser"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ classifier.AgentClassifier = (*sqliteDriver)(nil)

// AgentStatements implements [classifier.AgentClassifier].
func (*sqliteDriver) AgentStatements() classifier.AgentStatements {
	return classifier.AgentStatements{Read: true, PlainExplain: true, DML: true, DDL: true}
}

// Classify implements [classifier.Classifier]. SQL that does not parse is
// KindUnknown, which needs the broad execute permission. A delegated request with
// a NUL byte is KindUnknown without a parse.
func (d *sqliteDriver) Classify(ctx context.Context, req classifier.Request) (classifier.Result, error) {
	return d.classify(ctx, req, req.AgentChange && sqliteScript(req.SQL))
}

func (d *sqliteDriver) classify(ctx context.Context, req classifier.Request, script bool) (classifier.Result, error) {
	// Only delegated reads and changes set these flags.
	if (req.PlainExplainOnly || req.AgentChange) && sqliteHasNUL(req.SQL) {
		return classifier.Result{Kind: classifier.KindUnknown, Source: "rqlite"}, nil
	}
	stmts, _, err := parseSQLite(ctx, req.SQL)
	if err != nil {
		var se *parser.SyntaxError
		if errors.As(err, &se) {
			return classifier.Result{Kind: classifier.KindUnknown, Source: "rqlite"}, nil
		}
		return classifier.Result{}, err
	}

	kind := classifier.KindUnknown
	for i, stmt := range stmts {
		sk := classifySQLiteStatement(stmt)
		if _, plan := stmt.(*rqlitesql.ExplainStatement); req.AgentChange && (plan || script) {
			sk = classifier.KindUnknown
		}
		if i == 0 {
			kind = sk
		} else {
			kind = combineSQLiteKinds(kind, sk)
		}
	}
	return classifier.Result{Kind: kind, Source: "rqlite", StatementCount: len(stmts)}, nil
}

// ClassifySession implements [transaction.ReadOnlySession]. It admits nothing in
// manual commit mode, which these sessions do not support.
func (d *sqliteDriver) ClassifySession(ctx context.Context, sql string, manual bool) (classifier.Result, error) {
	if manual {
		return classifier.Result{Kind: classifier.KindUnknown}, nil
	}
	return d.classify(ctx, classifier.Request{SQL: sql, AgentChange: true}, parser.HasExtraAgentDelimiter(sql))
}

var _ transaction.AtomicBatch = (*sqliteDriver)(nil)

// ClassifyBatchEntry implements [transaction.AtomicBatch]. It admits a single
// INSERT, UPDATE or DELETE without a leading WITH or a RETURNING clause, on a
// table that is not internal to SQLite. It admits no schema change. The name of a
// virtual table looks like any other, so its module decides what a rollback undoes.
func (d *sqliteDriver) ClassifyBatchEntry(ctx context.Context, sql string) (classifier.Result, error) {
	cl, err := d.Classify(ctx, classifier.Request{SQL: sql, AgentChange: true})
	if err != nil {
		return classifier.Result{}, err
	}
	if cl.Kind == classifier.KindDML && cl.StatementCount == 1 {
		stmts, _, err := parseSQLite(ctx, sql)
		if err != nil {
			return classifier.Result{}, err
		}
		if ordinaryChange(stmts[0]) {
			return cl, nil
		}
	}
	cl.Kind = classifier.KindUnknown
	return cl, nil
}

// ordinaryChange refuses RETURNING because an execution drops its rows and
// counts the changed rows before the statement has ended.
func ordinaryChange(stmt rqlitesql.Statement) bool {
	var table *rqlitesql.Ident
	switch s := stmt.(type) {
	case *rqlitesql.InsertStatement:
		if s.WithClause != nil || s.ReturningClause != nil {
			return false
		}
		table = s.Table
	case *rqlitesql.UpdateStatement:
		if s.WithClause != nil || s.ReturningClause != nil || s.Table == nil {
			return false
		}
		table = s.Table.Name
	case *rqlitesql.DeleteStatement:
		if s.WithClause != nil || s.ReturningClause != nil || s.Table == nil {
			return false
		}
		table = s.Table.Name
	}
	return table != nil && !strings.HasPrefix(strings.ToLower(table.Name), "sqlite_")
}

func classifySQLiteStatement(stmt rqlitesql.Statement) classifier.Kind {
	switch s := stmt.(type) {
	case *rqlitesql.SelectStatement:
		return classifySQLiteSelect(s)
	case *rqlitesql.InsertStatement, *rqlitesql.UpdateStatement, *rqlitesql.DeleteStatement:
		return classifier.KindDML
	case *rqlitesql.CreateTableStatement, *rqlitesql.CreateViewStatement,
		*rqlitesql.CreateIndexStatement, *rqlitesql.CreateTriggerStatement,
		*rqlitesql.CreateVirtualTableStatement, *rqlitesql.AlterTableStatement,
		*rqlitesql.DropTableStatement, *rqlitesql.DropViewStatement,
		*rqlitesql.DropIndexStatement, *rqlitesql.DropTriggerStatement,
		*rqlitesql.ReindexStatement:
		return classifier.KindDDL
	case *rqlitesql.ExplainStatement:
		if s.Stmt == nil {
			return classifier.KindUnknown
		}
		return classifySQLiteStatement(s.Stmt)
	default:
		// AnalyzeStatement, PragmaStatement, Begin/Commit/Rollback/Savepoint/
		// Release, and anything unrecognized: the RBAC layer treats Unknown as
		// maximally privileged, which is the safe default for statements that
		// can mutate schema or data. VACUUM, ATTACH, and DETACH never reach
		// here — rqlite/sql cannot parse them, so they surface as a syntax
		// error and are classified Unknown above.
		return classifier.KindUnknown
	}
}

// classifySQLiteSelect returns KindDQL for a plain read, downgrading to
// KindUnknown if the statement embeds a mutation via a CTE (WITH ... DELETE/
// INSERT/UPDATE ... RETURNING). SQLite has no SELECT ... FOR UPDATE.
func classifySQLiteSelect(s *rqlitesql.SelectStatement) classifier.Kind {
	if s == nil {
		return classifier.KindUnknown
	}
	mutating := false
	_, _ = rqlitesql.Walk(walkFunc(func(n rqlitesql.Node) bool {
		switch n.(type) {
		case *rqlitesql.InsertStatement, *rqlitesql.UpdateStatement, *rqlitesql.DeleteStatement:
			mutating = true
			return false
		}
		return !mutating
	}), s)
	if mutating {
		return classifier.KindUnknown
	}
	return classifier.KindDQL
}

func combineSQLiteKinds(left, right classifier.Kind) classifier.Kind {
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

// walkFunc adapts a func to rqlite/sql's Visitor interface. Returning false
// from the func stops descent into the current node's children.
type walkFunc func(rqlitesql.Node) bool

// Visit implements [rqlitesql.Visitor].
func (f walkFunc) Visit(n rqlitesql.Node) (rqlitesql.Visitor, rqlitesql.Node, error) {
	if f(n) {
		return f, n, nil
	}
	return nil, n, nil
}

// VisitEnd implements [rqlitesql.Visitor].
func (f walkFunc) VisitEnd(n rqlitesql.Node) (rqlitesql.Node, error) { return n, nil }
