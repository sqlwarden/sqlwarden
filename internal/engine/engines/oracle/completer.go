package oracle

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	oracleparser "github.com/bytebase/omni/oracle/parser"

	"github.com/sqlwarden/internal/engine/completion"
	"github.com/sqlwarden/internal/engine/completion/core"
	oraclecompletion "github.com/sqlwarden/internal/engine/completion/core/oracle"
)

var (
	_ completion.Completer          = (*oracleDriver)(nil)
	_ completion.VocabularyProvider = (*oracleDriver)(nil)

	oracleVocabularyOnce sync.Once
	oracleVocabulary     completion.Vocabulary
)

// Complete implements [completion.Completer].
func (d *oracleDriver) Complete(ctx context.Context, req completion.Request) (completion.Result, error) {
	if req.CursorOffset < 0 || req.CursorOffset > len(req.SQL) {
		return completion.Result{}, fmt.Errorf("oracle completion cursor offset %d is out of range", req.CursorOffset)
	}
	if err := ctx.Err(); err != nil {
		return completion.Result{}, err
	}

	var resolver *core.SchemaResolver
	var metadataResolver core.MetadataResolver
	if req.Metadata != nil {
		resolver = core.NewSchemaResolver(req.Metadata, req.Metadata.DefaultScope().Name("schema"))
		metadataResolver = resolver
	}

	candidates, cursorContext, err := oraclecompletion.Complete(ctx, req.SQL, req.CursorOffset, metadataResolver)
	if err != nil {
		return completion.Result{}, err
	}

	start, end, prefix, _ := oraclecompletion.CursorWord(req.SQL, req.CursorOffset)
	suggestions := make([]completion.Suggestion, 0, len(candidates))
	for _, candidate := range candidates {
		kind := oracleCandidateKind(candidate.Type)
		insertText := candidate.Text
		if candidate.InsertText != "" {
			insertText = candidate.InsertText
		} else if kind != "keyword" && !isSafeOracleIdentifier(candidate.Text) {
			insertText = oracleQuoteIdent(candidate.Text)
		}
		suggestions = append(suggestions, completion.Suggestion{
			Label:        candidate.Text,
			DisplayLabel: candidate.DisplayText,
			Kind:         kind,
			Detail:       firstNonEmpty(candidate.Definition, candidate.Comment),
			InsertText:   insertText,
			ReplaceStart: start,
			ReplaceEnd:   end,
			Score:        completion.KindScore(kind),
		})
	}
	oracleSortSuggestions(suggestions, prefix)

	position := cursorContext.Position
	if position == "" {
		position = core.PositionAny
	}
	result := completion.Result{Suggestions: suggestions, Context: position}
	if resolver != nil {
		result.Demands = resolver.Demands()
	}
	return result, ctx.Err()
}

// CompletionVocabulary implements [completion.VocabularyProvider]. The
// vocabulary is built once per process.
func (d *oracleDriver) CompletionVocabulary() completion.Vocabulary {
	oracleVocabularyOnce.Do(func() {
		var items []completion.Suggestion
		seen := map[string]bool{}
		for token := 0; token < 20000; token++ {
			name := oracleparser.TokenName(token)
			if name == "" || !isAlphaWord(name) {
				continue
			}
			upper := strings.ToUpper(name)
			if seen[upper] {
				continue
			}
			seen[upper] = true
			items = append(items, completion.Suggestion{Label: upper, Kind: "keyword", Score: 40})
		}
		for _, name := range strings.Fields(
			"NUMBER VARCHAR2 NVARCHAR2 CHAR NCHAR CLOB NCLOB BLOB RAW DATE TIMESTAMP " +
				"BINARY_FLOAT BINARY_DOUBLE FLOAT INTERVAL",
		) {
			items = append(items, completion.Suggestion{Label: name, Kind: "type", Score: 35})
		}
		for _, function := range oraclecompletion.BuiltinFunctions() {
			items = append(items, completion.Suggestion{Label: function.Name, InsertText: function.Name, Detail: function.Detail, Kind: "function", Score: completion.KindScore("function")})
		}
		oracleVocabulary = completion.NewVocabulary("oracle", items)
	})
	return oracleVocabulary
}

func oracleCandidateKind(t core.CandidateType) string {
	switch t {
	case core.CandidateColumn:
		return "column"
	case core.CandidateTable:
		return "table"
	case core.CandidateView:
		return "view"
	case core.CandidateMaterializedView:
		return "materialized_view"
	case core.CandidateSchema:
		return "schema"
	case core.CandidateSequence:
		return "sequence"
	case core.CandidateFunction:
		return "function"
	case core.CandidateProcedure:
		return "procedure"
	case core.CandidateKeyword:
		return "keyword"
	default:
		return "text"
	}
}

func isSafeOracleIdentifier(identifier string) bool {
	if identifier == "" || oracleparser.IsReservedKeyword(identifier) {
		return false
	}
	// Bare Oracle identifiers are folded to upper case; only emit unquoted when
	// already all-upper and lexically simple.
	if identifier != strings.ToUpper(identifier) {
		return false
	}
	for i := 0; i < len(identifier); i++ {
		c := identifier[i]
		alpha := c >= 'A' && c <= 'Z'
		digit := c >= '0' && c <= '9'
		if i == 0 && !alpha {
			return false
		}
		if !alpha && !digit && c != '_' && c != '$' && c != '#' {
			return false
		}
	}
	return true
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func isAlphaWord(s string) bool {
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_') {
			return false
		}
	}
	return s != ""
}

func oracleSortSuggestions(suggestions []completion.Suggestion, prefix string) {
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
