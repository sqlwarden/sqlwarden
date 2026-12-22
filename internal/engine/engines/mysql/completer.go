package mysql

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	mysqlcatalog "github.com/bytebase/omni/mysql/catalog"
	mysqlcompletion "github.com/bytebase/omni/mysql/completion"
	mysqlparser "github.com/bytebase/omni/mysql/parser"

	"github.com/sqlwarden/internal/engine/completion"
	"github.com/sqlwarden/internal/engine/completion/core"
	coremysql "github.com/sqlwarden/internal/engine/completion/core/mysql"
)

var (
	_                   completion.Completer          = (*Driver)(nil)
	_                   completion.VocabularyProvider = (*Driver)(nil)
	mysqlVocabularyOnce sync.Once
	mysqlVocabulary     completion.Vocabulary
)

// Complete implements [completion.Completer].
func (d *Driver) Complete(ctx context.Context, req completion.Request) (completion.Result, error) {
	if req.CursorOffset < 0 || req.CursorOffset > len(req.SQL) {
		return completion.Result{}, fmt.Errorf("mysql completion cursor offset %d is out of range", req.CursorOffset)
	}
	if err := ctx.Err(); err != nil {
		return completion.Result{}, err
	}

	var resolver *core.SchemaResolver
	var metadataResolver core.MetadataResolver
	if req.Metadata != nil {
		resolver = core.NewSchemaResolver(req.Metadata, "")
		metadataResolver = resolver
	}

	candidates, cursorContext, err := coremysql.Complete(ctx, req.SQL, req.CursorOffset, metadataResolver)
	if err != nil {
		return completion.Result{}, err
	}
	start := mysqlCompletionReplaceStart(req.SQL, req.CursorOffset)
	suggestions := make([]completion.Suggestion, 0, len(candidates))
	for _, candidate := range candidates {
		kind := mysqlCoreCandidateKind(candidate.Type)
		insertText := candidate.Text
		if kind != "keyword" && kind != "type" && kind != "engine" && kind != "charset" {
			insertText = mysqlQuoteCompletionPath(candidate.Text)
			if len(candidate.Qualifier) > 0 {
				parts := make([]string, 0, len(candidate.Qualifier)+1)
				for _, part := range candidate.Qualifier {
					parts = append(parts, mysqlQuoteCompletionIdentifier(part))
				}
				insertText = strings.Join(append(parts, insertText), ".")
			}
		}
		suggestions = append(suggestions, completion.Suggestion{
			Label:        candidate.Text,
			DisplayLabel: candidate.DisplayText,
			Kind:         kind,
			Detail:       mysqlFirstNonEmpty(candidate.Definition, candidate.Comment),
			InsertText:   insertText,
			ReplaceStart: start,
			ReplaceEnd:   req.CursorOffset,
			Score:        completion.KindScore(kind),
		})
	}
	if req.TriggerKind == completion.TriggerAutomatic && isMySQLBareSelect(req.SQL, req.CursorOffset) {
		suggestions = mysqlCuratedSelectSuggestions(start, req.CursorOffset)
	}
	mysqlSortSuggestions(suggestions, req.SQL[start:req.CursorOffset])
	if err := ctx.Err(); err != nil {
		return completion.Result{}, err
	}
	position := cursorContext.Position
	if position == "" {
		position = core.PositionAny
	}
	result := completion.Result{Suggestions: suggestions, Context: position}
	if resolver != nil {
		result.Demands = resolver.Demands()
	}
	return result, nil
}

// CompletionVocabulary implements [completion.VocabularyProvider]. The
// vocabulary is built once per process.
func (d *Driver) CompletionVocabulary() completion.Vocabulary {
	mysqlVocabularyOnce.Do(func() {
		var items []completion.Suggestion
		for token := 0; token < 10000; token++ {
			if name := mysqlparser.TokenName(token); name != "" {
				items = append(items, completion.Suggestion{Label: strings.ToUpper(name), Kind: "keyword", Score: 40})
			}
		}
		for _, candidate := range mysqlcompletion.Complete("SELECT ", len("SELECT "), mysqlcatalog.New()) {
			kind := mysqlCandidateKind(candidate.Type)
			if kind == "function" || kind == "type" || kind == "charset" || kind == "engine" {
				items = append(items, completion.Suggestion{Label: candidate.Text, Kind: kind, Score: completion.KindScore(kind)})
			}
		}
		for _, name := range strings.Fields("bigint binary bit blob boolean char date datetime decimal double enum float int integer json mediumint numeric real set smallint text time timestamp tinyint varbinary varchar year") {
			items = append(items, completion.Suggestion{Label: name, Kind: "type", Score: 35})
		}
		mysqlVocabulary = completion.NewVocabulary("mysql", items)
	})
	return mysqlVocabulary
}

func isMySQLBareSelect(sqlText string, cursor int) bool {
	if cursor < 0 || cursor > len(sqlText) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(sqlText[:cursor]), "select") &&
		strings.TrimSpace(sqlText[cursor:]) == ""
}

func mysqlCuratedSelectSuggestions(start, end int) []completion.Suggestion {
	order := []string{"*", "DISTINCT", "CASE", "NULL", "COUNT", "SUM", "AVG", "MIN", "MAX", "COALESCE"}
	result := make([]completion.Suggestion, 0, len(order))
	for _, label := range order {
		kind := "keyword"
		if label == "COUNT" || label == "SUM" || label == "AVG" || label == "MIN" || label == "MAX" || label == "COALESCE" {
			kind = "function"
		}
		result = append(result, completion.Suggestion{
			Label: label, Kind: kind, InsertText: label, ReplaceStart: start, ReplaceEnd: end, Score: 60,
		})
	}
	return result
}

func mysqlCandidateKind(candidateType mysqlcompletion.CandidateType) string {
	switch candidateType {
	case mysqlcompletion.CandidateColumn:
		return "column"
	case mysqlcompletion.CandidateDatabase:
		return "database"
	case mysqlcompletion.CandidateTable:
		return "table"
	case mysqlcompletion.CandidateView:
		return "view"
	case mysqlcompletion.CandidateFunction:
		return "function"
	case mysqlcompletion.CandidateProcedure:
		return "procedure"
	case mysqlcompletion.CandidateIndex:
		return "index"
	case mysqlcompletion.CandidateTrigger:
		return "trigger"
	case mysqlcompletion.CandidateEvent:
		return "event"
	case mysqlcompletion.CandidateEngine:
		return "engine"
	case mysqlcompletion.CandidateCharset:
		return "charset"
	case mysqlcompletion.CandidateType_:
		return "type"
	case mysqlcompletion.CandidateKeyword:
		return "keyword"
	default:
		return "text"
	}
}

func mysqlCoreCandidateKind(candidateType core.CandidateType) string {
	switch candidateType {
	case core.CandidateColumn:
		return "column"
	case core.CandidateTable:
		return "table"
	case core.CandidateView:
		return "view"
	case core.CandidateDatabase:
		// Prefer relations in ordinary unqualified slots. Database names remain
		// available for explicit qualification and prefix matching.
		return "database"
	case core.CandidateFunction:
		return "function"
	case core.CandidateProcedure:
		return "procedure"
	case core.CandidateIndex:
		return "index"
	case core.CandidateTrigger:
		return "trigger"
	case core.CandidateEvent:
		return "event"
	case core.CandidateEngine:
		return "engine"
	case core.CandidateCharset:
		return "charset"
	case core.CandidateTypeName:
		return "type"
	case core.CandidateKeyword:
		return "keyword"
	default:
		return "text"
	}
}

func mysqlCompletionQuoteIdent(identifier string) string {
	return "`" + strings.ReplaceAll(identifier, "`", "``") + "`"
}

func mysqlQuoteCompletionIdentifier(identifier string) string {
	if isSafeMySQLIdentifier(identifier) {
		return identifier
	}
	return mysqlCompletionQuoteIdent(identifier)
}

func mysqlQuoteCompletionPath(identifier string) string {
	parts := strings.Split(identifier, ".")
	for i, part := range parts {
		parts[i] = mysqlQuoteCompletionIdentifier(part)
	}
	return strings.Join(parts, ".")
}

func isSafeMySQLIdentifier(identifier string) bool {
	if identifier == "" || mysqlparser.IsKeyword(identifier) || !isMySQLIdentifierStart(identifier[0]) {
		return false
	}
	for i := 1; i < len(identifier); i++ {
		c := identifier[i]
		if !isMySQLIdentifierStart(c) && (c < '0' || c > '9') && c != '$' {
			return false
		}
	}
	return true
}

func isMySQLIdentifierStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func mysqlCompletionReplaceStart(sql string, cursor int) int {
	start := cursor
	for start > 0 {
		c := sql[start-1]
		if isMySQLIdentifierStart(c) || (c >= '0' && c <= '9') || c == '$' {
			start--
			continue
		}
		break
	}
	if start > 0 && sql[start-1] == '`' {
		start--
	}
	return start
}

func mysqlFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func mysqlSortSuggestions(suggestions []completion.Suggestion, prefix string) {
	sort.SliceStable(suggestions, func(i, j int) bool {
		leftTier := completion.MatchTier(suggestions[i].Label, prefix)
		rightTier := completion.MatchTier(suggestions[j].Label, prefix)
		if leftTier != rightTier {
			return leftTier > rightTier
		}
		if suggestions[i].Score != suggestions[j].Score {
			return suggestions[i].Score > suggestions[j].Score
		}
		if suggestions[i].Kind != suggestions[j].Kind {
			return suggestions[i].Kind < suggestions[j].Kind
		}
		return strings.ToLower(suggestions[i].Label) < strings.ToLower(suggestions[j].Label)
	})
}
