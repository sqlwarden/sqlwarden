package sqlite

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/sqlwarden/internal/engine/completion"
	"github.com/sqlwarden/internal/engine/completion/core"
	coresqlite "github.com/sqlwarden/internal/engine/completion/core/sqlite"
)

var (
	_                    completion.Completer          = (*sqliteDriver)(nil)
	_                    completion.VocabularyProvider = (*sqliteDriver)(nil)
	sqliteVocabularyOnce sync.Once
	sqliteVocabulary     completion.Vocabulary
)

// Complete implements [completion.Completer].
func (d *sqliteDriver) Complete(ctx context.Context, req completion.Request) (completion.Result, error) {
	if req.CursorOffset < 0 || req.CursorOffset > len(req.SQL) {
		return completion.Result{}, fmt.Errorf("sqlite completion cursor offset %d is out of range", req.CursorOffset)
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

	candidates, cursorContext, err := coresqlite.Complete(ctx, req.SQL, req.CursorOffset, metadataResolver)
	if err != nil {
		return completion.Result{}, err
	}

	start := sqliteCompletionReplaceStart(req.SQL, req.CursorOffset)
	suggestions := make([]completion.Suggestion, 0, len(candidates))
	for _, candidate := range candidates {
		kind := sqliteCoreCandidateKind(candidate.Type)
		insertText := candidate.Text
		if kind != "keyword" && kind != "type" && !sqliteIsBareIdent(candidate.Text) {
			insertText = sqliteQuoteIdent(candidate.Text)
		}
		suggestions = append(suggestions, completion.Suggestion{
			Label:        candidate.Text,
			Kind:         kind,
			InsertText:   insertText,
			ReplaceStart: start,
			ReplaceEnd:   req.CursorOffset,
			Score:        completion.KindScore(kind),
		})
	}
	sqliteSortSuggestions(suggestions, req.SQL[start:req.CursorOffset])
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
func (d *sqliteDriver) CompletionVocabulary() completion.Vocabulary {
	sqliteVocabularyOnce.Do(func() {
		var items []completion.Suggestion
		for _, keyword := range coresqlite.Keywords() {
			items = append(items, completion.Suggestion{Label: keyword, Kind: "keyword", Score: 40})
		}
		for _, function := range coresqlite.Functions() {
			items = append(items, completion.Suggestion{Label: function, Kind: "function", Score: 60})
		}
		for _, affinity := range coresqlite.TypeAffinities() {
			items = append(items, completion.Suggestion{Label: affinity, Kind: "type", Score: 35})
		}
		sqliteVocabulary = completion.NewVocabulary("sqlite", items)
	})
	return sqliteVocabulary
}

func sqliteCompletionReplaceStart(sql string, cursor int) int {
	start := cursor
	for start > 0 {
		c := sql[start-1]
		if c == '_' || (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			start--
			continue
		}
		break
	}
	if start > 0 && sql[start-1] == '"' {
		start--
	}
	return start
}

func sqliteCoreCandidateKind(candidateType core.CandidateType) string {
	switch candidateType {
	case core.CandidateColumn:
		return "column"
	case core.CandidateTable:
		return "table"
	case core.CandidateView:
		return "view"
	case core.CandidateDatabase:
		return "database"
	case core.CandidateKeyword:
		return "keyword"
	case core.CandidateFunction:
		return "function"
	default:
		return "text"
	}
}

func sqliteSortSuggestions(suggestions []completion.Suggestion, prefix string) {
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
