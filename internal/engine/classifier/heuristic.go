//go:build engine_onboarding && !enterprise

package classifier

import (
	"context"
	"slices"
	"strings"
)

type heuristic struct{}

// NewHeuristic returns a dialect-agnostic keyword classifier for bringing up a
// new engine before it has a classifier of its own. It is compiled only with
// the engine_onboarding build tag and never into an enterprise build.
//
// It reports a read only for statements that start with a reading keyword and
// name no writing keyword anywhere, quoted text and comments included, because
// quoting rules differ between databases. It cannot see what a called function
// does.
func NewHeuristic() Classifier { return heuristic{} }

var (
	ddlKeywords  = []string{"CREATE", "ALTER", "DROP", "TRUNCATE", "RENAME"}
	dmlKeywords  = []string{"INSERT", "UPDATE", "DELETE", "MERGE", "UPSERT"}
	readKeywords = []string{"SELECT", "WITH", "SHOW", "DESCRIBE", "EXPLAIN", "VALUES"}
	// otherEffects can follow a reading keyword in a statement that is not a
	// plain read, such as SELECT ... INTO or SELECT ... FOR SHARE.
	otherEffects = []string{"INTO", "REPLACE", "LOCK", "FOR", "CALL", "EXEC", "EXECUTE", "DO", "SET", "COPY", "GRANT", "REVOKE"}
)

// Classify implements [Classifier]. Anything it does not recognize is
// KindUnknown, which needs the broad execute permission.
func (heuristic) Classify(_ context.Context, req Request) (Result, error) {
	kind := KindUnknown
	first := true
	for _, statement := range strings.Split(req.SQL, ";") {
		words := keywords(statement)
		if len(words) == 0 {
			continue
		}
		next := guessKind(words)
		if first {
			kind, first = next, false
			continue
		}
		kind = combineGuesses(kind, next)
	}
	return Result{Kind: kind, Source: "heuristic"}, nil
}

// keywords returns the upper-cased ASCII words of the statement. Every other
// character separates two words, so a keyword is found whatever whitespace,
// comment or parenthesis follows it.
func keywords(statement string) []string {
	return strings.FieldsFunc(strings.ToUpper(statement), func(r rune) bool {
		return r != '_' && r != '$' && (r < '0' || r > '9') && (r < 'A' || r > 'Z')
	})
}

func guessKind(words []string) Kind {
	contains := func(set []string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return slices.Contains(set, word) })
	}
	verb := words[0]
	switch {
	case slices.Contains(ddlKeywords, verb):
		return KindDDL
	case slices.Contains(dmlKeywords, verb):
		return KindDML
	case !slices.Contains(readKeywords, verb), contains(ddlKeywords):
		return KindUnknown
	case contains(dmlKeywords):
		if verb == "WITH" || verb == "EXPLAIN" {
			return KindDML
		}
		return KindUnknown
	case contains(otherEffects):
		return KindUnknown
	default:
		return KindDQL
	}
}

func combineGuesses(left, right Kind) Kind {
	switch {
	case left == right, right == KindDQL && left != KindUnknown:
		return left
	case left == KindDQL && right != KindUnknown:
		return right
	default:
		return KindUnknown
	}
}
