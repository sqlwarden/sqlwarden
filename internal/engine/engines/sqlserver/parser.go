package sqlserver

import (
	"context"
	"errors"
	"strings"

	omnimssql "github.com/bytebase/omni/mssql"
	"github.com/bytebase/omni/mssql/ast"
	omniparser "github.com/bytebase/omni/mssql/parser"

	"github.com/sqlwarden/internal/engine/parser"
)

var _ parser.Parser = (*Driver)(nil)

// Parse implements [parser.Parser].
func (d *Driver) Parse(ctx context.Context, req parser.Request) (parser.Result, error) {
	statements, spans, err := parseSQLServer(ctx, req.SQL)
	if err != nil {
		return parser.Result{}, err
	}
	return parser.Result{
		AST:            parser.NewOpaqueAST(statements),
		Statements:     spans,
		StatementCount: len(statements),
	}, nil
}

// asciiSpacing replaces the characters that SQL Server reads as spacing and the
// omni lexer does not with ASCII ones. To the lexer they are part of a name, or
// of a comment that a carriage return ends on the server, so a no-break space
// before INTO, or a write after "-- note\r", would stay hidden. A NUL is
// spacing too, but ends the script for the omni parser. Every
// replacement has the same length in bytes, so offsets keep their meaning. Text
// in quotes changes too, which is harmless because the result is only parsed.
var asciiSpacing = func() *strings.Replacer {
	pairs := []string{"\r", "\n", "\x00", " "}
	for _, space := range "\u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007" +
		"\u2008\u2009\u200a\u200b\u2028\u2029\u202f\u205f\u3000" {
		pairs = append(pairs, string(space), strings.Repeat(" ", len(string(space))))
	}
	return strings.NewReplacer(pairs...)
}()

// parseSQLServer parses a full script, excluding GO batch separators (a
// sqlcmd/SSMS client convention, not valid T-SQL) from both the returned
// statement list and the span list — forwarding "GO" to the server as a
// statement is a syntax error.
func parseSQLServer(ctx context.Context, sql string) ([]omnimssql.Statement, []parser.Statement, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	statements, err := omnimssql.Parse(asciiSpacing.Replace(sql))
	if err != nil {
		var parseErr *omniparser.ParseError
		if errors.As(err, &parseErr) {
			offset := parser.ClampOffset(sql, parseErr.Position)
			line, column := parser.Position(sql, offset)
			return nil, nil, &parser.SyntaxError{
				Message: parseErr.Message,
				Offset:  offset,
				Line:    line,
				Column:  column,
			}
		}
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	filtered := make([]omnimssql.Statement, 0, len(statements))
	spans := make([]parser.Statement, 0, len(statements))
	for _, statement := range statements {
		if statement.AST == nil {
			continue
		}
		if _, isGo := statement.AST.(*ast.GoStmt); isGo {
			continue
		}
		start, end := statement.ByteStart, statement.ByteEnd
		if end > start && end <= len(sql) && sql[end-1] == ';' {
			end--
		}
		filtered = append(filtered, statement)
		spans = append(spans, parser.Statement{StartOffset: start, EndOffset: end})
	}
	return filtered, spans, nil
}
