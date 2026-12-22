// Package core contains SQLWarden's dialect-neutral completion
// boundary. The dialect implementations are adapted from Bytebase's MIT
// licensed completion implementation, while metadata remains owned by
// SQLWarden.
//
// Keeping parser candidates and metadata resolution against SQLWarden's
// metadata.CompletionView behind this package is intentional: as Omni grows
// complete semantic resolvers, a dialect can delegate more work to Omni
// without changing the engine or HTTP contracts.
package core

import (
	"context"
	"fmt"

	"github.com/sqlwarden/internal/engine/metadata"
)

// CandidateType classifies a semantic completion item independently of a
// parser's native enums.
type CandidateType string

// The kinds of candidate a dialect engine suggests.
const (
	CandidateKeyword          CandidateType = "keyword"
	CandidateDatabase         CandidateType = "database"
	CandidateSchema           CandidateType = "schema"
	CandidateTable            CandidateType = "table"
	CandidateForeignTable     CandidateType = "foreign_table"
	CandidateView             CandidateType = "view"
	CandidateMaterializedView CandidateType = "materialized_view"
	CandidateSynonym          CandidateType = "synonym"
	CandidateColumn           CandidateType = "column"
	CandidateFunction         CandidateType = "function"
	CandidateProcedure        CandidateType = "procedure"
	CandidateSequence         CandidateType = "sequence"
	CandidateIndex            CandidateType = "index"
	CandidateTrigger          CandidateType = "trigger"
	CandidateEvent            CandidateType = "event"
	CandidateCharset          CandidateType = "charset"
	CandidateEngine           CandidateType = "engine"
	CandidateTypeName         CandidateType = "type"
	CandidateVariable         CandidateType = "variable"
)

// Candidate is the transport-neutral result produced by a dialect completion
// engine. Priority follows Bytebase's convention: smaller values rank first.
type Candidate struct {
	Text string
	// InsertText, when present, is engine-generated SQL rather than an identifier.
	InsertText   string
	DisplayText  string
	Type         CandidateType
	Definition   string
	Comment      string
	Priority     int
	ReplaceStart int
	// Qualifier holds unquoted name parts the dialect adapter prepends, each
	// quoted individually, when the connection has no default scope.
	Qualifier []string
}

// Column is the metadata needed by completion. It intentionally excludes
// keys, indexes, and other schema-inspector details.
type Column struct {
	Name     string
	Type     string
	Nullable bool
	Comment  string
}

// Relation is a table-like object visible to completion.
type Relation struct {
	Database   string
	Schema     string
	Name       string
	Kind       CandidateType
	Definition string
	Columns    []Column
}

// MetadataResolver is the completion-specific view over an immutable schema
// index. Implementations adapt canonical schema metadata into completion
// relations without owning another prepared lookup structure.
// Implementations must not fetch a live database.
type MetadataResolver interface {
	// DefaultDatabase returns the database that unqualified names refer to, or
	// an empty string.
	DefaultDatabase() string
	// DefaultSchema returns the schema that unqualified names refer to, or an
	// empty string.
	DefaultSchema() string
	// DatabaseNames returns the names of the known databases.
	DatabaseNames() []string
	// SchemaNames returns the names of the known schemas in database. An empty
	// database means the default one.
	SchemaNames(database string) []string
	// Relations returns the table-like objects of a schema. Empty names mean
	// the defaults.
	Relations(database, schema string) []Relation
	// FindRelation returns the named relation with its columns, or false when
	// it is not known. Empty qualifiers mean the defaults.
	FindRelation(database, schema, name string) (Relation, bool)
}

// CatalogResolver optionally exposes non-relational names from the same
// immutable index used for tables and columns.
type CatalogResolver interface {
	// CatalogObjects returns the objects of the given kinds in a schema. Empty
	// names mean the defaults.
	CatalogObjects(database, schema string, kinds ...string) []metadata.ObjectRef
}

// CheckContext lets CPU-bound completion loops remain cancellation-aware.
func CheckContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

var relationKinds = []string{"table", "foreign_table", "external_table", "view", "materialized_view"}

func relationFromObject(object metadata.Object) (Relation, bool) {
	kind, ok := relationCandidateType(object.Ref.Kind)
	if !ok {
		return Relation{}, false
	}
	relation := Relation{
		Database:   object.Ref.Scope.Name("database"),
		Schema:     object.Ref.Scope.Name("schema"),
		Name:       object.Ref.Name,
		Kind:       kind,
		Definition: objectSource(object),
	}
	if object.Relational != nil {
		relation.Columns = make([]Column, 0, len(object.Relational.Columns))
		for _, column := range object.Relational.Columns {
			relation.Columns = append(relation.Columns, Column{
				Name: column.Name, Type: column.DataType, Nullable: column.Nullable,
				Comment: stringAttribute(column.Attributes, "comment"),
			})
		}
	}
	return relation, true
}

func relationCandidateType(kind string) (CandidateType, bool) {
	switch kind {
	case "table":
		return CandidateTable, true
	case "foreign_table", "external_table":
		return CandidateForeignTable, true
	case "view":
		return CandidateView, true
	case "materialized_view":
		return CandidateMaterializedView, true
	default:
		return "", false
	}
}

func objectSource(object metadata.Object) string {
	for _, descriptor := range object.Descriptors {
		if descriptor.Source != nil && descriptor.Source.Language == "sql" {
			return descriptor.Source.Body
		}
	}
	return ""
}

func stringAttribute(attributes map[string]any, key string) string {
	if attributes == nil {
		return ""
	}
	value, _ := attributes[key].(string)
	return value
}

// ColumnDefinition formats details consistently across dialect adapters.
func ColumnDefinition(relation Relation, column Column) string {
	owner := relation.Name
	if relation.Schema != "" {
		owner = relation.Schema + "." + owner
	}
	result := fmt.Sprintf("%s | %s", owner, column.Type)
	if !column.Nullable {
		result += ", NOT NULL"
	}
	return result
}
