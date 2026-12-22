package postgres

import (
	"context"
	"database/sql"

	"github.com/sqlwarden/internal/engine/metadata"
	build "github.com/sqlwarden/internal/engine/metadata/build"
)

var _ metadata.DefinitionInspector = (*Driver)(nil)

// InspectObjects buckets refs by kind and composes RelationalObjects,
// MaterializedViewObjects, FunctionObjects, SequenceObjects, ProcedureObjects,
// TriggerObjects, TypeObjects, DomainObjects, and ForeignTableObjects from
// catalog.go and inspector_objects.go. A compatible engine overrides this
// method with InspectObjectsWith and its own per-database inspect function.
func (d *Driver) InspectObjects(ctx context.Context, refs []metadata.ObjectRef) ([]metadata.Object, error) {
	return d.InspectObjectsWith(ctx, refs, InspectObjectsIn)
}

// InspectObjectsWith runs inspect once per database the refs span, against
// that database's pool, and qualifies results with the database scope.
// Compatible engines pass their own inspect to add or replace kinds.
func (d *Driver) InspectObjectsWith(ctx context.Context, refs []metadata.ObjectRef,
	inspect func(context.Context, *sql.DB, []metadata.ObjectRef) ([]metadata.Object, error)) ([]metadata.Object, error) {
	var out []metadata.Object
	for database, group := range groupRefsByDatabase(refs) {
		db, err := d.databaseFor(ctx, database)
		if err != nil {
			return nil, err
		}
		objs, err := inspect(ctx, db, group)
		if err != nil {
			return nil, err
		}
		qualifyObjects(objs, database)
		out = append(out, objs...)
	}
	return out, nil
}

// InspectObjectsIn returns the details of the objects named by refs, which must
// all be in the database that db is connected to. Objects that do not exist are
// left out.
func InspectObjectsIn(ctx context.Context, db *sql.DB, refs []metadata.ObjectRef) ([]metadata.Object, error) {
	return build.ObjectsByKind(ctx, db, refs, []build.KindLoader{
		{Kinds: []string{"table", "view"}, Load: RelationalObjects},
		{Kinds: []string{"materialized_view"}, Load: MaterializedViewObjects},
		{Kinds: []string{"function"}, Load: FunctionObjects},
		{Kinds: []string{"sequence"}, Load: SequenceObjects},
		{Kinds: []string{"procedure"}, Load: ProcedureObjects},
		{Kinds: []string{"trigger"}, Load: TriggerObjects},
		{Kinds: []string{"type"}, Load: TypeObjects},
		{Kinds: []string{"domain"}, Load: DomainObjects},
		{Kinds: []string{"foreign_table"}, Load: ForeignTableObjects},
	})
}

// InspectDefinition serves one object's canonical text definition on demand so
// bulk InspectObjects (and every schema snapshot) skips the per-object cost:
// table, sequence, domain, type, and foreign table DDL are reconstructed from
// the catalog; views and materialized views come from pg_get_viewdef, functions
// and procedures from pg_get_functiondef, and triggers from pg_get_triggerdef.
// An unrecognized kind, or an object that no longer exists, yields a nil
// descriptor with a nil error. A compatible engine
// overrides this method to special-case a kind and delegate everything else to
// this default via d.Driver.InspectDefinition(ctx, ref).
func (d *Driver) InspectDefinition(ctx context.Context, ref metadata.ObjectRef) (*metadata.Descriptor, error) {
	db, err := d.databaseFor(ctx, ref.Scope.Name("database"))
	if err != nil {
		return nil, err
	}
	return inspectDefinitionIn(ctx, db, ref)
}

func inspectDefinitionIn(ctx context.Context, db *sql.DB, ref metadata.ObjectRef) (*metadata.Descriptor, error) {
	if definition, ok := sqlDefinitions[ref.Kind]; ok {
		body, err := definition.load(ctx, db, ref)
		if err != nil {
			return nil, err
		}
		return SourceDescriptor(definition.title, "sql", body), nil
	}
	switch ref.Kind {
	case "function":
		language, def, err := FunctionDefinition(ctx, db, ref)
		if err != nil {
			return nil, err
		}
		return SourceDescriptor("Definition", language, def), nil
	case "procedure":
		language, def, err := ProcedureDefinition(ctx, db, ref)
		if err != nil {
			return nil, err
		}
		return SourceDescriptor("Definition", language, def), nil
	default:
		return nil, nil
	}
}

// sqlDefinitions holds the object kinds whose definition is always SQL. A
// function or procedure reports its own language.
var sqlDefinitions = map[string]struct {
	title string
	load  func(context.Context, *sql.DB, metadata.ObjectRef) (string, error)
}{
	"table":             {"DDL", TableDDL},
	"view":              {"Definition", ViewDefinition},
	"materialized_view": {"DDL", MaterializedViewDefinition},
	"trigger":           {"Definition", TriggerDefinition},
	"sequence":          {"DDL", SequenceDefinition},
	"domain":            {"DDL", DomainDefinition},
	"type":              {"DDL", TypeDefinition},
	"foreign_table":     {"DDL", ForeignTableDefinition},
}
