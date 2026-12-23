package oracle

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/bytebase/omni/oracle"
	oracleparser "github.com/bytebase/omni/oracle/parser"

	"github.com/sqlwarden/internal/engine/parser"
)

var _ parser.Parser = (*oracleDriver)(nil)

// Parse implements [parser.Parser].
func (d *oracleDriver) Parse(ctx context.Context, req parser.Request) (parser.Result, error) {
	statements, spans, err := parseOracle(ctx, req.SQL)
	if err != nil {
		return parser.Result{}, err
	}
	return parser.Result{
		AST:            parser.NewOpaqueAST(statements),
		Statements:     spans,
		StatementCount: len(statements),
	}, nil
}

// oracleOnlySpacing holds the characters that Oracle reads as spacing and the
// omni lexer does not. To the lexer the ideographic space is part of a name, so
// one between FOR and UPDATE would hide the lock, and a NUL ends the script.
// Oracle refuses other Unicode spaces, such as a no-break space, outside quotes.
const oracleOnlySpacing = "\x00\v\u3000"

// asciiSpacing replaces oracleOnlySpacing outside quotes and comments with ASCII
// spaces of the same length in bytes, so offsets keep their meaning. Quoted text
// must not change, because the character after q' decides where the text ends.
func asciiSpacing(sql string) string {
	if !strings.ContainsAny(sql, oracleOnlySpacing) {
		return sql
	}
	var spaced strings.Builder
	written := 0
	for pos := 0; pos < len(sql); {
		lexer := oracleparser.NewLexerRange(sql, pos, len(sql))
		token := lexer.NextToken()
		if lexer.Err != nil || token.End <= pos {
			break
		}
		pos = token.End
		text := sql[token.Loc:token.End]
		if strings.ContainsAny(text, `'"`) || strings.HasPrefix(text, "/*") {
			continue
		}
		if space := strings.IndexAny(text, oracleOnlySpacing); space >= 0 {
			// The rest of the token is a token of its own after the space.
			start := token.Loc + space
			_, size := utf8.DecodeRuneInString(sql[start:])
			pos = start + size
			spaced.WriteString(sql[written:start])
			spaced.WriteString(strings.Repeat(" ", size))
			written = pos
		}
	}
	spaced.WriteString(sql[written:])
	return spaced.String()
}

// parseOracle parses a full script, returning the omni statements alongside
// SQLWarden statement spans. A syntax error is returned as *parser.SyntaxError.
func parseOracle(ctx context.Context, sql string) ([]oracle.Statement, []parser.Statement, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	spaced := asciiSpacing(sql)
	parsed, err := oracle.Parse(spaced)
	if err != nil {
		var parseErr *oracleparser.ParseError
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

	statements := make([]oracle.Statement, 0, len(parsed))
	spans := make([]parser.Statement, 0, len(parsed))
	for _, stmt := range parsed {
		if stmt.Empty() {
			continue
		}
		start, end := stmt.ByteStart, stmt.ByteEnd
		if start < 0 {
			start = 0
		}
		if end > len(sql) {
			end = len(sql)
		}
		// omni's ByteStart on non-first statements includes the leading
		// inter-statement separator; trim both ends so the span covers only
		// statement text. None of these characters can open a real statement
		// (a bare ";" is caught by stmt.Empty above).
		for start < end && (spaced[start] == ';' || spaced[start] == '\n' || spaced[start] == '\r' || spaced[start] == '\t' || spaced[start] == ' ') {
			start++
		}
		for end > start && (spaced[end-1] == ';' || spaced[end-1] == '\n' || spaced[end-1] == '\r' || spaced[end-1] == '\t' || spaced[end-1] == ' ') {
			end--
		}
		statements = append(statements, stmt)
		spans = append(spans, parser.Statement{StartOffset: start, EndOffset: end})
	}
	return statements, spans, nil
}
