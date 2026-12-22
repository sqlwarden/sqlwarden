// Package oracle adapts Bytebase/Omni's Oracle parser-native completion to
// SQLWarden's dialect-neutral completion boundary. Omni exposes no Oracle
// catalog or high-level completion, so grammar candidates come from
// parser.CollectCompletion and every name is resolved from SQLWarden's own
// metadata index via core.MetadataResolver.
package oracle

import (
	"context"
	"slices"
	"sort"
	"strings"
	"unicode"

	oracleparser "github.com/bytebase/omni/oracle/parser"

	"github.com/sqlwarden/internal/engine/completion/core"
)

// Complete returns the Oracle candidates at the byte offset cursor, and the
// context it recognized. A cursor outside sql is moved to the nearest end.
func Complete(
	ctx context.Context,
	sql string,
	cursor int,
	meta core.MetadataResolver,
) ([]core.Candidate, core.Context, error) {
	if err := core.CheckContext(ctx); err != nil {
		return nil, core.Context{}, err
	}
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(sql) {
		cursor = len(sql)
	}

	_, _, prefix, suppressed := CursorWord(sql, cursor)
	if suppressed {
		return nil, core.Context{}, nil
	}
	cc := oracleparser.CollectCompletion(sql, cursor)

	wantColumns, wantRelations, wantSchemas := intentClasses(cc.Intent)
	qualifier := ""
	if cc.Intent != nil {
		qualifier = cc.Intent.Qualifier.Object
		if qualifier == "" {
			qualifier = cc.Intent.Qualifier.Schema
		}
	}

	wantFunctions := wantsKind(cc.Intent, oracleparser.ObjectKindFunction) ||
		wantColumns && qualifier == "" && inExpressionClause(sql, cursor)

	var out []core.Candidate
	if wantFunctions && wantColumns && qualifier == "" {
		out = append(out, builtinFunctionCandidates()...)
	}
	out = append(out, keywordCandidates(cc.Candidates)...)

	if wantRelations && qualifier == "" {
		for _, cte := range cc.CTEs {
			name := parserIdentifier(cte.Name, sql[cte.Loc.Start:cte.Loc.End])
			out = append(out, core.Candidate{Text: name, Type: core.CandidateTable, Definition: "Common table expression"})
		}
	}
	if wantColumns {
		out = append(out, columnCandidates(cc.Scope, qualifier, meta, sql)...)
	}
	if meta != nil {
		if wantRelations {
			out = append(out, relationCandidates(meta, qualifier)...)
		}
		if wantSchemas {
			for _, schema := range meta.SchemaNames(meta.DefaultDatabase()) {
				out = append(out, core.Candidate{Text: schema, Type: core.CandidateSchema})
			}
		}
		if catalog, ok := meta.(core.CatalogResolver); ok {
			out = append(out, catalogCandidates(meta, catalog, cc.Intent, qualifier, wantColumns, wantFunctions)...)
		}
	}

	out = filterByPrefix(dedupe(out), prefix)

	position := core.PositionAny
	switch {
	case wantColumns && hasType(out, core.CandidateColumn):
		position = core.PositionColumn
	case wantRelations && hasType(out, core.CandidateTable):
		position = core.PositionRelation
	case onlyKeywords(out):
		position = core.PositionKeyword
	}

	return out, core.Context{Position: position}, core.CheckContext(ctx)
}

// inExpressionClause reports whether the word at cursor directly follows WHERE,
// ON or BY.
func inExpressionClause(sql string, cursor int) bool {
	start, _, _, _ := CursorWord(sql, cursor)
	tokens := oracleparser.Tokenize(sql[:start])
	if len(tokens) == 0 {
		return false
	}
	switch tokens[len(tokens)-1].Type {
	case oracleparser.WHERE, oracleparser.ON, oracleparser.BY:
		return true
	default:
		return false
	}
}

func builtinFunctionCandidates() []core.Candidate {
	out := make([]core.Candidate, 0, len(builtinFunctions))
	for _, function := range builtinFunctions {
		out = append(out, core.Candidate{
			Text: function.Name, InsertText: function.Name,
			Type: core.CandidateFunction, Definition: function.Detail,
		})
	}
	return out
}

func keywordCandidates(candidates *oracleparser.CandidateSet) []core.Candidate {
	if candidates == nil {
		return nil
	}
	var out []core.Candidate
	for _, tok := range candidates.Tokens {
		if name := oracleparser.TokenName(tok); name != "" && isWord(name) {
			out = append(out, core.Candidate{
				Text: strings.ToUpper(name), Type: core.CandidateKeyword,
			})
		}
	}
	return out
}

// catalogCandidates offers functions, procedures and sequences, and the members
// of a sequence that qualifies the cursor word.
func catalogCandidates(meta core.MetadataResolver, catalog core.CatalogResolver, intent *oracleparser.CompletionIntent, qualifier string, wantColumns, wantFunctions bool) []core.Candidate {
	var out []core.Candidate
	kinds := []string{}
	schemaQualifier := false
	if qualifier != "" && wantColumns {
		for _, schema := range meta.SchemaNames(meta.DefaultDatabase()) {
			if strings.EqualFold(schema, qualifier) {
				schemaQualifier = true
				break
			}
		}
	}
	if schemaQualifier {
		kinds = append(kinds, "function", "sequence")
	}
	if wantFunctions {
		kinds = append(kinds, "function")
	}
	if wantsKind(intent, oracleparser.ObjectKindProcedure) {
		kinds = append(kinds, "procedure")
	}
	if wantsKind(intent, oracleparser.ObjectKindSequence) || (wantFunctions && qualifier == "") {
		kinds = append(kinds, "sequence")
	}
	for _, object := range catalog.CatalogObjects(meta.DefaultDatabase(), qualifier, kinds...) {
		out = append(out, core.Candidate{Text: object.Name, Type: core.CandidateType(object.Kind), Definition: object.Scope.Name("schema") + " · " + object.Kind})
	}
	if qualifier != "" && wantsKind(intent, oracleparser.ObjectKindSequenceMember) {
		schema := intent.Qualifier.Schema
		for _, sequence := range catalog.CatalogObjects(meta.DefaultDatabase(), schema, "sequence") {
			if strings.EqualFold(sequence.Name, qualifier) {
				for _, member := range []string{"NEXTVAL", "CURRVAL"} {
					out = append(out, core.Candidate{Text: member, InsertText: member, Type: core.CandidateKeyword, Definition: "Sequence value"})
				}
			}
		}
	}
	return out
}

// intentClasses maps omni ObjectKinds onto the catalog classes to emit. With no
// intent, default to relations + keywords (a conservative FROM-ish position).
func intentClasses(intent *oracleparser.CompletionIntent) (columns, relations, schemas bool) {
	if intent == nil || len(intent.ObjectKinds) == 0 {
		return false, true, true
	}
	for _, kind := range intent.ObjectKinds {
		switch kind {
		case oracleparser.ObjectKindColumn:
			columns = true
		case oracleparser.ObjectKindTable, oracleparser.ObjectKindView:
			relations = true
		case oracleparser.ObjectKindSchema, oracleparser.ObjectKindUser:
			schemas = true
		}
	}
	return columns, relations, schemas
}

func wantsKind(intent *oracleparser.CompletionIntent, kind oracleparser.ObjectKind) bool {
	return intent != nil && slices.Contains(intent.ObjectKinds, kind)
}

func columnCandidates(scope *oracleparser.ScopeSnapshot, qualifier string, meta core.MetadataResolver, sql string) []core.Candidate {
	if scope == nil {
		return nil
	}
	refs := append([]oracleparser.RangeReference{}, scope.LocalReferences...)
	for _, outer := range scope.OuterReferences { // nearest first
		refs = append(refs, outer...)
	}
	var out []core.Candidate
	seen := map[string]bool{}
	seenRefs := map[string]bool{}
	for _, ref := range refs {
		if ref.Unsupported {
			continue
		}
		visibleName := ref.Alias
		if visibleName == "" {
			visibleName = ref.Name
		}
		refKey := strings.ToUpper(visibleName)
		if visibleName != "" && seenRefs[refKey] {
			continue
		}
		if visibleName != "" {
			seenRefs[refKey] = true
		}
		name := ref.Name
		if name == "" {
			name = ref.Alias
		}
		if qualifier != "" && !strings.EqualFold(qualifier, visibleName) {
			continue
		}
		var relation core.Relation
		var ok bool
		if meta != nil && ref.Kind != oracleparser.RangeReferenceCTE && ref.Kind != oracleparser.RangeReferenceSubquery && ref.Kind != oracleparser.RangeReferenceJoinAlias {
			relation, ok = meta.FindRelation(meta.DefaultDatabase(), ref.Schema, name)
		}
		if !ok {
			// Subquery / CTE with parser-known columns.
			for _, col := range ref.Columns {
				col = parserIdentifier(col, sql)
				if col != "" && col != "*" && !seen[strings.ToUpper(col)] {
					seen[strings.ToUpper(col)] = true
					out = append(out, core.Candidate{Text: col, Type: core.CandidateColumn})
				}
			}
			continue
		}
		for _, col := range relation.Columns {
			key := strings.ToUpper(col.Name)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, core.Candidate{
				Text: col.Name, Type: core.CandidateColumn,
				Definition: core.ColumnDefinition(relation, col), Comment: col.Comment,
			})
		}
	}
	return out
}

func relationCandidates(meta core.MetadataResolver, qualifier string) []core.Candidate {
	schema := meta.DefaultSchema()
	if qualifier != "" {
		schema = qualifier
	}
	var out []core.Candidate
	for _, relation := range meta.Relations(meta.DefaultDatabase(), schema) {
		kind := relation.Kind
		if kind == "" {
			kind = core.CandidateTable
		}
		out = append(out, core.Candidate{Text: relation.Name, Type: kind, Definition: relation.Definition})
	}
	if catalog, ok := meta.(core.CatalogResolver); ok {
		for _, ref := range catalog.CatalogObjects(meta.DefaultDatabase(), schema, "table", "view", "materialized_view") {
			out = append(out, core.Candidate{Text: ref.Name, Type: core.CandidateType(ref.Kind)})
		}
	}
	return out
}

func isWord(s string) bool {
	for _, r := range s {
		if !unicode.IsLetter(r) && r != '_' {
			return false
		}
	}
	return s != ""
}

func hasType(cands []core.Candidate, t core.CandidateType) bool {
	for _, c := range cands {
		if c.Type == t {
			return true
		}
	}
	return false
}

func onlyKeywords(cands []core.Candidate) bool {
	if len(cands) == 0 {
		return false
	}
	for _, c := range cands {
		if c.Type != core.CandidateKeyword {
			return false
		}
	}
	return true
}

func dedupe(cands []core.Candidate) []core.Candidate {
	seen := map[string]bool{}
	functions := map[string]bool{}
	for _, candidate := range cands {
		if candidate.Type == core.CandidateFunction {
			functions[strings.ToUpper(candidate.Text)] = true
		}
	}
	out := make([]core.Candidate, 0, len(cands))
	for _, c := range cands {
		if c.Type == core.CandidateKeyword && functions[strings.ToUpper(c.Text)] {
			continue
		}
		key := string(c.Type) + "\x00" + strings.ToLower(c.Text)
		if c.Text == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return strings.ToLower(out[i].Text) < strings.ToLower(out[j].Text)
	})
	return out
}

func filterByPrefix(cands []core.Candidate, prefix string) []core.Candidate {
	if prefix == "" {
		return cands
	}
	lower := strings.ToLower(prefix)
	out := make([]core.Candidate, 0, len(cands))
	for _, c := range cands {
		if strings.HasPrefix(strings.ToLower(c.Text), lower) {
			out = append(out, c)
		}
	}
	return out
}

// Omni folds bare names to lower case; Oracle folds them to upper case.
// Quoted names retain the source spelling.
func parserIdentifier(name, sql string) string {
	for _, token := range oracleparser.Tokenize(sql) {
		if token.Str == name && token.Loc < len(sql) && sql[token.Loc] == '"' {
			return name
		}
	}
	return strings.ToUpper(name)
}
