package mysql

import (
	"context"
	"database/sql"

	"github.com/sqlwarden/internal/engine/metadata"
	build "github.com/sqlwarden/internal/engine/metadata/build"
)

var _ metadata.DefinitionInspector = (*Driver)(nil)

// InspectObjects buckets refs by kind and composes RelationalObjects,
// RoutineObjects, TriggerObjects, and EventObjects from catalog.go. A compatible engine
// overrides this method entirely to drop or add kinds.
func (d *Driver) InspectObjects(ctx context.Context, refs []metadata.ObjectRef) ([]metadata.Object, error) {
	q, err := d.Querier(ctx, "")
	if err != nil {
		return nil, err
	}
	type loader = func(context.Context, metadata.Querier, []metadata.ObjectRef) ([]metadata.Object, error)
	on := func(load loader) func(context.Context, *sql.DB, []metadata.ObjectRef) ([]metadata.Object, error) {
		return func(ctx context.Context, _ *sql.DB, refs []metadata.ObjectRef) ([]metadata.Object, error) {
			return load(ctx, q, refs)
		}
	}
	return build.ObjectsByKind(ctx, d.db, refs, []build.KindLoader{
		{Kinds: []string{"table", "view"}, Load: on(RelationalObjects)},
		{Kinds: []string{"function", "procedure"}, Load: on(RoutineObjects)},
		{Kinds: []string{"trigger"}, Load: on(TriggerObjects)},
		{Kinds: []string{"event"}, Load: on(EventObjects)},
		{Kinds: []string{"index"}, Load: on(IndexObjects)},
		{Kinds: []string{"constraint"}, Load: on(ConstraintObjects)},
	})
}

// InspectDefinition serves one object's canonical text definition on demand via
// SHOW CREATE, so bulk InspectObjects (and every schema snapshot) skips the
// per-object SHOW CREATE TABLE round trip and the routine-body column it used to
// carry. Tables yield a "DDL" descriptor; views and routines yield "Definition".
// Index and constraint DDL are reconstructed from information_schema, since
// MySQL has no SHOW CREATE for them. Unsupported kinds (e.g. triggers), or an
// object that no longer exists, yield a nil descriptor with a nil error. A
// compatible engine (e.g. MariaDB adding a "sequence" case) overrides this
// method, handles its own kinds, and delegates everything else to this default
// via d.Driver.InspectDefinition(ctx, ref).
func (d *Driver) InspectDefinition(ctx context.Context, ref metadata.ObjectRef) (*metadata.Descriptor, error) {
	q, err := d.Querier(ctx, "")
	if err != nil {
		return nil, err
	}
	switch ref.Kind {
	case "index":
		def, err := IndexDefinition(ctx, q, ref, true)
		if err != nil {
			return nil, err
		}
		return SourceDescriptor("DDL", def), nil
	case "constraint":
		def, err := ConstraintDefinition(ctx, q, ref, false)
		if err != nil {
			return nil, err
		}
		return SourceDescriptor("DDL", def), nil
	}
	var stmt, title string
	switch ref.Kind {
	case "table":
		stmt, title = "SHOW CREATE TABLE ", "DDL"
	case "view":
		stmt, title = "SHOW CREATE VIEW ", "Definition"
	case "function":
		stmt, title = "SHOW CREATE FUNCTION ", "Definition"
	case "procedure":
		stmt, title = "SHOW CREATE PROCEDURE ", "Definition"
	case "event":
		stmt, title = "SHOW CREATE EVENT ", "Definition"
	default:
		return nil, nil
	}
	return ShowCreateDefinition(ctx, q, ref, stmt, title)
}
