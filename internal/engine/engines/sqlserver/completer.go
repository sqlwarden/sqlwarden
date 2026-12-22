package sqlserver

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/sqlwarden/internal/engine/completion"
	"github.com/sqlwarden/internal/engine/completion/core"
	"github.com/sqlwarden/internal/engine/completion/core/mssql"
)

// Complete implements [completion.Completer].
func (d *Driver) Complete(ctx context.Context, req completion.Request) (completion.Result, error) {
	if req.CursorOffset < 0 || req.CursorOffset > len(req.SQL) {
		return completion.Result{}, fmt.Errorf("sqlserver completion cursor offset %d is out of range", req.CursorOffset)
	}
	if err := ctx.Err(); err != nil {
		return completion.Result{}, err
	}

	var resolver *core.SchemaResolver
	if req.Metadata != nil {
		resolver = core.NewSchemaResolver(req.Metadata, req.Metadata.DefaultScope().Name("schema"))
	}
	candidates, cursorContext, err := mssql.Complete(ctx, req.SQL, req.CursorOffset, resolver)
	if err != nil {
		return completion.Result{}, err
	}

	start, end, prefix, _ := mssql.CursorWord(req.SQL, req.CursorOffset)
	suggestions := make([]completion.Suggestion, 0, len(candidates))
	for _, candidate := range candidates {
		kind := string(candidate.Type)
		insertText := candidate.InsertText
		if insertText == "" {
			insertText = candidate.Text
			if candidate.Type != core.CandidateKeyword && candidate.Type != core.CandidateTypeName {
				insertText = mssql.QuoteIdentifier(candidate.Text)
			}
		}
		suggestions = append(suggestions, completion.Suggestion{
			Label:        candidate.Text,
			DisplayLabel: candidate.DisplayText,
			Kind:         kind,
			Detail:       sqlServerFirstNonEmpty(candidate.Definition, candidate.Comment),
			InsertText:   insertText,
			ReplaceStart: start,
			ReplaceEnd:   end,
			Score:        completion.KindScore(kind),
		})
	}
	sqlServerSortSuggestions(suggestions, prefix)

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

func sqlServerFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func sqlServerSortSuggestions(suggestions []completion.Suggestion, prefix string) {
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

var _ completion.Completer = (*Driver)(nil)
