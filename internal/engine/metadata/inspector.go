package metadata

import "context"

// DefinitionInspector is the OPTIONAL capability to fetch a single object's
// canonical text definition (a table/view DDL, a routine body) on demand. Engines
// whose bulk InspectObjects already embeds a "DDL"/"Definition" source descriptor
// do not need it; engines that omit the definition from bulk inspection because
// producing it per object is expensive expose it here for lazy retrieval. Callers
// report 501 via the same type-assertion path used for SchemaInspector.
type DefinitionInspector interface {
	// InspectDefinition returns a single "source" descriptor for the object, or
	// nil when no definition is available (unsupported kind, insufficient
	// privilege). A nil error with a nil descriptor is a valid "not available".
	InspectDefinition(ctx context.Context, ref ObjectRef) (*Descriptor, error)
}

// RelationshipInspector is the OPTIONAL capability to report a scope's
// foreign-key edges cheaply (no column detail). Relational engines implement it;
// engines without a foreign-key concept do not, and callers report 501 via the
// same type-assertion path used for SchemaInspector.
type RelationshipInspector interface {
	// InspectRelationshipsInScope returns the foreign keys of the objects in
	// scope.
	InspectRelationshipsInScope(ctx context.Context, scope ScopePath) (*RelationshipGraph, error)
}

// SessionScoper is the OPTIONAL capability to report the database session's
// current scope (for example its current database and schema) as a path
// built from the engine's own tree kinds. It may return a partial path when
// the session has no current scope at some level. Completion uses it to fill
// in levels the configured default scope leaves open; engines without it get
// no fill-in.
type SessionScoper interface {
	// CurrentScope returns the session's current scope, which may be partial.
	CurrentScope(ctx context.Context) (ScopePath, error)
}

// SchemaInspector is the navigator capability: a static grammar whose folder
// loaders run against a database-scoped Querier, plus on-demand object detail.
type SchemaInspector interface {
	// Tree is static and must not touch the target database.
	Tree() Tree
	// Querier returns a handle scoped to database ("" = connection default).
	Querier(ctx context.Context, database string) (Querier, error)
	// InspectObjects returns detail only for requested objects visible to the login.
	InspectObjects(ctx context.Context, refs []ObjectRef) ([]Object, error)
}

// ObjectInspector loads the details of single objects on demand.
type ObjectInspector interface {
	// InspectObjects returns the details of the objects named by refs. Objects
	// that do not exist or are not visible to the login are left out.
	InspectObjects(ctx context.Context, refs []ObjectRef) ([]Object, error)
}

// ScopeDiscovery reports the current scope and its selectable descendants.
type ScopeDiscovery struct {
	Current ScopePath   `json:"current,omitempty"`
	Scopes  []ScopePath `json:"scopes"`
}
