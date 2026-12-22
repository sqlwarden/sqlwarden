package sqlite

import (
	"context"
	"errors"
	"slices"
	"strings"

	rqlitesql "github.com/rqlite/sql"

	"github.com/sqlwarden/internal/engine/parser"
	"github.com/sqlwarden/internal/engine/safety"
)

var _ safety.Checker = (*sqliteDriver)(nil)

// Check implements [safety.Checker]. SQL that the parser rejects may still run,
// so it falls back to a check of the tokens of each statement.
func (d *sqliteDriver) Check(ctx context.Context, req safety.Request) (safety.Result, error) {
	stmts, spans, err := parseSQLite(ctx, req.SQL)
	if err != nil {
		var se *parser.SyntaxError
		if errors.As(err, &se) {
			// rqlite/sql's grammar is narrower than the SQLite runtime's (it
			// rejects VACUUM, ATTACH/DETACH, data-modifying CTEs, and more), so a
			// parse failure is not proof the statement is inert. Check the
			// tokens to keep the missing-WHERE confirmation rail.
			unsafe := sqliteTokensMissingWhere(req.SQL)
			return safety.Result{Unsafe: len(unsafe) > 0, Statements: unsafe, Source: "heuristic"}, nil
		}
		return safety.Result{}, err
	}

	var unsafe []safety.UnsafeStatement
	for i, stmt := range stmts {
		if sqliteStatementMissingWhere(stmt) {
			unsafe = append(unsafe, safety.UnsafeStatement{
				Kind:        safety.KindUnsafeMissingWhere,
				StartOffset: spans[i].StartOffset,
				EndOffset:   spans[i].EndOffset,
			})
		}
	}
	return safety.Result{Unsafe: len(unsafe) > 0, Statements: unsafe, Source: "rqlite"}, nil
}

// sqliteStatementMissingWhere reports an UPDATE/DELETE with no bound on the rows
// it touches — the pattern that silently rewrites or removes every row. DELETE
// admits a LIMIT bound; rqlite/sql's UpdateStatement has no LIMIT field (SQLite
// only parses UPDATE ... LIMIT under SQLITE_ENABLE_UPDATE_DELETE_LIMIT), so an
// UPDATE is judged on its WHERE clause alone.
func sqliteStatementMissingWhere(stmt rqlitesql.Statement) bool {
	switch s := stmt.(type) {
	case *rqlitesql.UpdateStatement:
		return s.WhereExpr == nil
	case *rqlitesql.DeleteStatement:
		return s.WhereExpr == nil && s.LimitExpr == nil
	default:
		return false
	}
}

// sqliteTokensMissingWhere applies the rule of sqliteStatementMissingWhere to
// SQL that the parser rejects. Statements inside a trigger body are skipped,
// because creating the trigger does not run them.
func sqliteTokensMissingWhere(sql string) []safety.UnsafeStatement {
	var unsafe []safety.UnsafeStatement
	inTrigger := false
	for _, span := range sqliteStatementSpans(sql) {
		tokens := topLevelTokens(sql[span.StartOffset:span.EndOffset])
		if inTrigger {
			inTrigger = tokens[0] != rqlitesql.END
			continue
		}
		// CREATE [TEMP | TEMPORARY] TRIGGER
		if tokens[0] == rqlitesql.CREATE && slices.Contains(tokens[:min(3, len(tokens))], rqlitesql.TRIGGER) {
			inTrigger = true
			continue
		}
		verb := tokens[0]
		if verb == rqlitesql.WITH {
			// The common table expressions are in parentheses, so the first
			// verb outside them is the statement's own.
			if i := slices.IndexFunc(tokens, func(tok rqlitesql.Token) bool {
				switch tok {
				case rqlitesql.SELECT, rqlitesql.INSERT, rqlitesql.REPLACE, rqlitesql.UPDATE, rqlitesql.DELETE:
					return true
				}
				return false
			}); i >= 0 {
				verb = tokens[i]
			}
		}
		bounded := slices.Contains(tokens, rqlitesql.WHERE) ||
			verb == rqlitesql.DELETE && slices.Contains(tokens, rqlitesql.LIMIT)
		if (verb == rqlitesql.UPDATE || verb == rqlitesql.DELETE) && !bounded {
			unsafe = append(unsafe, safety.UnsafeStatement{
				Kind:        safety.KindUnsafeMissingWhere,
				StartOffset: span.StartOffset,
				EndOffset:   span.EndOffset,
			})
		}
	}
	return unsafe
}

// topLevelTokens returns the tokens of one statement from
// sqliteStatementSpans, without comments and anything in parentheses. It is
// never empty.
func topLevelTokens(statement string) []rqlitesql.Token {
	scanner := rqlitesql.NewScanner(strings.NewReader(statement))
	var tokens []rqlitesql.Token
	depth := 0
	for {
		_, tok, _ := scanner.Scan()
		switch tok {
		case rqlitesql.EOF:
			return tokens
		case rqlitesql.COMMENT:
			continue
		case rqlitesql.RP:
			depth = max(depth-1, 0)
		}
		if depth == 0 {
			tokens = append(tokens, tok)
		}
		if tok == rqlitesql.LP {
			depth++
		}
	}
}
