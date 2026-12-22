// Package completion defines the SQL completion capability: cursor-aware
// suggestions for an in-progress statement. An engine provides completion by
// implementing Completer; it is stateless and never touches a live connection —
// any schema context it needs is passed in by the caller.
package completion

import (
	"context"

	"github.com/sqlwarden/internal/engine/metadata"
)

// Completer returns suggestions for the text at a cursor position, optionally
// informed by cached schema metadata. Stateless: the caller supplies the
// metadata rather than the completer fetching it, so completion needs no
// connection.
type Completer interface {
	// Complete returns ranked suggestions for the cursor in req.
	Complete(ctx context.Context, req Request) (Result, error)
}

// VocabularyProvider exposes connection-independent lexical completions for a
// dialect. Vocabulary never contains customer schema metadata.
type VocabularyProvider interface {
	// CompletionVocabulary returns the keywords, functions and types of the
	// dialect.
	CompletionVocabulary() Vocabulary
}

// Request is the editor state to complete: the SQL, the cursor offset into it,
// and optional schema metadata view for name-aware suggestions.
type Request struct {
	SQL          string
	CursorOffset int
	Metadata     *metadata.CompletionView
	ConnectionID string
	TriggerKind  TriggerKind
	TriggerChar  string
}

// TriggerKind says why the editor asked for completion.
type TriggerKind string

// The reasons an editor reports.
const (
	TriggerInvoked   TriggerKind = "invoked"
	TriggerAutomatic TriggerKind = "automatic"
)

// Result is the ranked list of suggestions for the cursor position.
type Result struct {
	Suggestions []Suggestion      `json:"suggestions"`
	Context     string            `json:"context,omitempty"`
	Demands     []metadata.Demand `json:"-"`
}

// Suggestion is a single completion candidate. ReplaceStart/ReplaceEnd delimit
// the span the editor should replace with InsertText; Score orders candidates.
type Suggestion struct {
	Label        string `json:"label"`
	DisplayLabel string `json:"display_label,omitempty"`
	Kind         string `json:"kind"`
	Detail       string `json:"detail,omitempty"`
	InsertText   string `json:"insert_text,omitempty"`
	ReplaceStart int    `json:"replace_start"`
	ReplaceEnd   int    `json:"replace_end"`
	Score        int    `json:"score,omitempty"`
}

// Vocabulary is immutable for a SQLWarden build. Version is a deterministic
// content hash so clients can identify identical payloads across engines.
type Vocabulary struct {
	Dialect     string       `json:"dialect"`
	Version     string       `json:"version"`
	Suggestions []Suggestion `json:"suggestions"`
}
