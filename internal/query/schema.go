package query

import (
	"context"
	"errors"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/ddl"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/statement"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/schema"
)

// Errors of schema reads for callers to match with errors.Is.
var (
	ErrSchemaNavigatorUnsupported = errors.New("query: schema navigator is not supported by this driver")
	ErrSchemaFolderRequired       = errors.New("query: schema folder is required")
	ErrSchemaUnknownFolder        = errors.New("query: schema folder is not defined for this node")
	// ErrSchemaSessionRequired reports a read the cache cannot answer without
	// a database session.
	ErrSchemaSessionRequired = errors.New("query: schema read requires a live session")
	// ErrSchemaSessionExpired reports a read that named a database session which
	// is not open in the caller's scope.
	ErrSchemaSessionExpired = errors.New("query: schema session has expired or does not exist")
	ErrSchemaObjectNotFound = errors.New("query: schema object was not found")
)

// SchemaReadError reports metadata that could not be loaded from the cache or
// the target.
type SchemaReadError struct {
	Err error
}

func (e *SchemaReadError) Error() string { return e.Err.Error() }
func (e *SchemaReadError) Unwrap() error { return e.Err }

// Schema metadata, DDL, statement, and result set types the service methods
// accept and return. Transports name them through this package so they need not
// depend on the engine packages.
type (
	// ScopePath addresses a database, schema or other scope in a connection.
	ScopePath = metadata.ScopePath
	// ScopeSegment is one level of a ScopePath.
	ScopeSegment = metadata.ScopeSegment
	// ObjectRef names a schema object.
	ObjectRef = metadata.ObjectRef
	// SchemaObject is a schema object with its details.
	SchemaObject = metadata.Object
	// ObjectDescriptor is the definition of a schema object.
	ObjectDescriptor = metadata.Descriptor
	// RelationshipGraph holds the foreign key relationships of a scope.
	RelationshipGraph = metadata.RelationshipGraph
	// Tree is the navigator grammar of an engine.
	Tree = metadata.Tree
	// DDLRequest is a structured schema change.
	DDLRequest = ddl.Request
	// DDLSpec describes the schema changes an engine supports.
	DDLSpec = ddl.Spec
	// StatementOperation selects the kind of statement to generate.
	StatementOperation = statement.Operation
	// StatementSpec describes the statements an engine can generate.
	StatementSpec = statement.Spec
	// ResultSet is the rows and columns a statement returned.
	ResultSet = result.ResultSet
	// ResultColumn describes a column of a ResultSet.
	ResultColumn = result.Column
	// ResultRow is a row of a ResultSet.
	ResultRow = result.Row
)

// SchemaTreeSpec is the navigator tree of an engine together with the editor
// and statement specs that accompany it.
type SchemaTreeSpec struct {
	Tree       metadata.Tree
	Editor     *ddl.Spec
	Statements *statement.Spec
}

// schemaSession is a database session together with what its engine supports.
type schemaSession struct {
	id   execution.SessionID
	caps execution.SessionCapabilities
}

// schemaRequest is an authorized schema read on one connection. session is
// nil when the caller named no database session or one that is not open.
type schemaRequest struct {
	ref       access.ConnRef
	conn      access.Connection
	scope     execution.Scope
	requested execution.SessionID
	session   *schemaSession
	bounds    agentAuthorization
}

// authorizeSchema checks that the principal may use a database session on the
// connection, which is also what reading its schema requires. A delegated
// principal also needs a shared listable permission. A database session belongs to
// the account, so the one that a delegated principal names is not used.
func (s *Service) authorizeSchema(ctx context.Context, p access.Principal, ref access.ConnRef, id execution.SessionID) (*schemaRequest, error) {
	if p.Credential.Kind.Delegated() {
		if err := s.takeSchemaSlot(ctx, p, ref.ConnectionID, false); err != nil {
			return nil, err
		}
		id = ""
	}
	p, err := s.deps.Requirer.DelegateMetadata(ctx, p)
	if err != nil {
		return nil, err
	}
	grant, delegated := p.Grant()
	resolve := delegated && ref.WorkspaceID == 0
	if resolve {
		ref, err = s.deps.Requirer.GrantedConnection(ctx, p, ref.ConnectionID)
		if err != nil {
			return nil, err
		}
	}
	conn, ws, err := s.runtimeConnection(ctx, p, ref)
	if err != nil {
		return nil, err
	}
	req := &schemaRequest{ref: ref, conn: conn, scope: scope(p, ref), requested: id}
	if resolve {
		req.bounds, err = s.agentBounds(ctx, p, ref, conn, ws, grant, true)
	}
	return req, err
}

// resolveSession binds the named session when it is live in the caller's
// scope. A missing, expired, or foreign session is not an error: cached reads
// still succeed and uncached reads report session required or expired.
func (s *Service) resolveSession(ctx context.Context, req *schemaRequest) error {
	if req.requested == "" {
		return nil
	}
	caps, err := s.deps.Runtime.Capabilities(ctx, req.scope, req.requested)
	if err != nil {
		var failure *execution.Failure
		if errors.As(err, &failure) {
			return nil
		}
		return err
	}
	req.session = &schemaSession{id: req.requested, caps: caps}
	return nil
}

// sessionLive binds the session to the navigator. An engine without a
// navigator tree still serves object and relationship reads.
func (s *Service) sessionLive(req *schemaRequest) schema.Live {
	if req.session == nil {
		return nil
	}
	var tree metadata.Tree
	if req.session.caps.Schema != nil {
		tree = *req.session.caps.Schema
	}
	live := execution.NewLive(s.deps.Runtime, req.scope, req.session.id, tree)
	return schema.WithSessionKey(live, req.scope.AccountID+"/"+string(req.session.id))
}

// navigatorLive binds the session only when its engine has a navigator tree.
func (s *Service) navigatorLive(req *schemaRequest) schema.Live {
	if req.session == nil || req.session.caps.Schema == nil {
		return nil
	}
	return s.sessionLive(req)
}

// inspectsSchema rejects a database session whose engine cannot inspect
// objects. Without a session the read falls back to cached metadata.
func (req *schemaRequest) inspectsSchema() error {
	if req.session == nil || req.session.caps.Objects {
		return nil
	}
	return execution.ErrSchemaUnsupported
}

// sessionRequired distinguishes a caller that named a dead session, who must
// drop it, from one that named none.
func (s *Service) sessionRequired(ctx context.Context, req *schemaRequest) error {
	if req.requested != "" {
		if _, err := s.deps.Runtime.Get(ctx, req.scope, req.requested); err != nil {
			return ErrSchemaSessionExpired
		}
	}
	return ErrSchemaSessionRequired
}

func (s *Service) schemaReadError(ctx context.Context, req *schemaRequest, err error) error {
	switch {
	case errors.Is(err, schema.ErrSessionRequired):
		return s.sessionRequired(ctx, req)
	case errors.Is(err, schema.ErrUnknownFolder), errors.Is(err, execution.ErrUnknownFolder):
		return ErrSchemaUnknownFolder
	}
	return &SchemaReadError{Err: err}
}

func (s *Service) navigatorTree(driver string) (metadata.Tree, bool) {
	set, ok := s.deps.Engines.Describe(driver)
	if !ok || set.Tree == nil {
		return metadata.Tree{}, false
	}
	return *set.Tree, true
}

// SchemaTree returns the navigator tree of the connection's engine. It needs no
// database session because the tree is static per engine.
func (s *Service) SchemaTree(ctx context.Context, p access.Principal, ref access.ConnRef) (SchemaTreeSpec, error) {
	req, err := s.authorizeSchema(ctx, p, ref, "")
	if err != nil {
		return SchemaTreeSpec{}, err
	}
	set, ok := s.deps.Engines.Describe(req.conn.Driver)
	if !ok || set.Tree == nil {
		return SchemaTreeSpec{}, ErrSchemaNavigatorUnsupported
	}
	return SchemaTreeSpec{Tree: *set.Tree, Editor: set.DDL, Statements: set.Statements}, nil
}

// SchemaNodeInput names a navigator folder of the node Parent. ID may be empty,
// and an account's read is then served from the cache only.
type SchemaNodeInput struct {
	Ref    access.ConnRef
	ID     execution.SessionID
	Parent metadata.ScopePath
	Folder string
}

// SchemaNode lists one folder under parent, from the cache or the database
// session. A delegated principal uses the cache first, and then an agent session
// that is opened for this one folder within the agent action time and closed again.
func (s *Service) SchemaNode(ctx context.Context, p access.Principal, in SchemaNodeInput) (Listing, error) {
	start := time.Now()
	ref := in.Ref
	id := in.ID
	parent := in.Parent
	folder := in.Folder

	req, err := s.authorizeSchema(ctx, p, ref, id)
	if err != nil {
		return Listing{}, err
	}
	tree, ok := s.navigatorTree(req.conn.Driver)
	if !ok {
		return Listing{}, ErrSchemaNavigatorUnsupported
	}
	if folder == "" {
		return Listing{}, ErrSchemaFolderRequired
	}
	if err := s.resolveSession(ctx, req); err != nil {
		return Listing{}, err
	}
	nav, err := s.navigatorConnection(ctx, req.conn)
	if err != nil {
		return Listing{}, err
	}
	return s.schemaFolder(ctx, p, req, start, nav, tree, parent, folder, true)
}

func (s *Service) schemaFolder(ctx context.Context, p access.Principal, req *schemaRequest, start time.Time, nav schema.Connection, tree metadata.Tree, parent metadata.ScopePath, folder string, load bool) (Listing, error) {
	listing, err := s.deps.Navigator.Children(ctx, nav, tree, s.navigatorLive(req), parent, folder)
	if !load && errors.Is(err, schema.ErrSessionRequired) {
		return Listing{}, ErrSchemaSessionRequired
	}
	if p.Credential.Kind.Delegated() && errors.Is(err, schema.ErrSessionRequired) {
		err = s.runSchemaLookup(ctx, p, req, start, func(ctx context.Context, lookup *schemaRequest) (int, error) {
			var err error
			listing, err = s.deps.Navigator.LoadChildren(ctx, nav, tree, s.sessionLive(lookup), parent, folder)
			return len(listing.Items), err
		})
		if err != nil {
			return Listing{}, err
		}
		return listing, nil
	}
	if err != nil {
		return Listing{}, s.schemaReadError(ctx, req, err)
	}
	return listing, nil
}

// RefreshSchemaInput asks to reload the cached metadata at Root and below it.
type RefreshSchemaInput struct {
	Ref  access.ConnRef
	ID   execution.SessionID
	Root metadata.ScopePath
}

// RefreshSchema reloads every cached listing under root from the database
// session.
func (s *Service) RefreshSchema(ctx context.Context, p access.Principal, in RefreshSchemaInput) ([]Listing, error) {
	ref := in.Ref
	id := in.ID
	root := in.Root

	req, err := s.authorizeSchema(ctx, p, ref, id)
	if err != nil {
		return nil, err
	}
	tree, ok := s.navigatorTree(req.conn.Driver)
	if !ok {
		return nil, ErrSchemaNavigatorUnsupported
	}
	if err := s.resolveSession(ctx, req); err != nil {
		return nil, err
	}
	live := s.navigatorLive(req)
	if live == nil {
		return nil, s.sessionRequired(ctx, req)
	}
	nav, err := s.navigatorConnection(ctx, req.conn)
	if err != nil {
		return nil, err
	}
	listings, err := s.deps.Navigator.Refresh(ctx, nav, tree, live, root)
	if err != nil {
		return nil, s.schemaReadError(ctx, req, err)
	}
	return listings, nil
}

// SchemaObjectsInput asks for the details of several objects. ID may be empty,
// and an account's read is then served from the cache only.
type SchemaObjectsInput struct {
	Ref  access.ConnRef
	ID   execution.SessionID
	Refs []metadata.ObjectRef
}

// SchemaObjects describes the referenced objects, from the cache or the
// database session. A delegated principal gets what the cache lacks as in
// SchemaNode. It can ask for 20 objects at most.
func (s *Service) SchemaObjects(ctx context.Context, p access.Principal, in SchemaObjectsInput) ([]metadata.Object, error) {
	start := time.Now()
	ref := in.Ref
	id := in.ID
	refs := in.Refs

	req, err := s.authorizeSchema(ctx, p, ref, id)
	if err != nil {
		return nil, err
	}
	if !p.Credential.Kind.Delegated() {
		return s.schemaObjects(ctx, req, refs)
	}
	return s.delegatedSchemaObjects(ctx, p, req, refs, start)
}

func (s *Service) schemaObjects(ctx context.Context, req *schemaRequest, refs []metadata.ObjectRef) ([]metadata.Object, error) {
	if err := s.resolveSession(ctx, req); err != nil {
		return nil, err
	}
	if err := req.inspectsSchema(); err != nil {
		return nil, err
	}
	nav, err := s.navigatorConnection(ctx, req.conn)
	if err != nil {
		return nil, err
	}
	objects, err := s.deps.Navigator.Objects(ctx, nav, s.sessionLive(req), refs)
	if err != nil {
		return nil, s.schemaReadError(ctx, req, err)
	}
	return objects, nil
}

// ObjectDefinitionInput asks a database session for the definition of an
// object.
type ObjectDefinitionInput struct {
	Ref    access.ConnRef
	ID     execution.SessionID
	Object metadata.ObjectRef
}

// ObjectDefinition loads an object's definition from the database session.
// An account needs an open database session. Definitions are never cached, so
// each delegated read opens its own agent session.
func (s *Service) ObjectDefinition(ctx context.Context, p access.Principal, in ObjectDefinitionInput) (*metadata.Descriptor, error) {
	start := time.Now()
	ref := in.Ref
	id := in.ID
	object := in.Object

	req, err := s.authorizeSchema(ctx, p, ref, id)
	if err != nil {
		return nil, err
	}
	if p.Credential.Kind.Delegated() {
		return s.delegatedDefinition(ctx, p, req, start, object)
	}
	if err := s.resolveSession(ctx, req); err != nil {
		return nil, err
	}
	if req.session == nil {
		return nil, s.sessionRequired(ctx, req)
	}
	if !req.session.caps.Definitions {
		return nil, execution.ErrDefinitionUnsupported
	}
	descriptor, err := s.deps.Runtime.InspectDefinition(ctx, req.scope, req.session.id, object)
	if err != nil {
		return nil, s.schemaReadError(ctx, req, err)
	}
	return descriptor, nil
}

func (s *Service) delegatedDefinition(ctx context.Context, p access.Principal, req *schemaRequest, start time.Time, object metadata.ObjectRef) (*metadata.Descriptor, error) {
	var descriptor *metadata.Descriptor
	err := s.runSchemaLookup(ctx, p, req, start, func(ctx context.Context, lookup *schemaRequest) (int, error) {
		var err error
		descriptor, err = s.deps.Runtime.InspectDefinition(ctx, lookup.scope, lookup.session.id, object)
		if descriptor == nil || err != nil {
			return 0, err
		}
		return 1, nil
	})
	if err != nil {
		return nil, err
	}
	return descriptor, nil
}

// SchemaRelationshipsInput asks for the relationships in the scope Path. ID may
// be empty, and an account's read is then served from the cache only.
type SchemaRelationshipsInput struct {
	Ref  access.ConnRef
	ID   execution.SessionID
	Path metadata.ScopePath
}

// SchemaRelationships returns the relationship graph of one scope, from the
// cache or the database session.
func (s *Service) SchemaRelationships(ctx context.Context, p access.Principal, in SchemaRelationshipsInput) (*metadata.RelationshipGraph, error) {
	start := time.Now()
	ref := in.Ref
	id := in.ID
	path := in.Path

	req, err := s.authorizeSchema(ctx, p, ref, id)
	if err != nil {
		return nil, err
	}
	if err := s.resolveSession(ctx, req); err != nil {
		return nil, err
	}
	return s.schemaRelationships(ctx, p, req, start, path)
}

func (s *Service) schemaRelationships(ctx context.Context, p access.Principal, req *schemaRequest, start time.Time, path metadata.ScopePath) (*metadata.RelationshipGraph, error) {
	if req.session != nil && !req.session.caps.Relationships {
		return nil, execution.ErrRelationshipsUnsupported
	}
	nav, err := s.navigatorConnection(ctx, req.conn)
	if err != nil {
		return nil, err
	}
	graph, err := s.deps.Navigator.Relationships(ctx, nav, s.sessionLive(req), path)
	if p.Credential.Kind.Delegated() && errors.Is(err, schema.ErrSessionRequired) {
		err = s.runSchemaLookup(ctx, p, req, start, func(ctx context.Context, lookup *schemaRequest) (int, error) {
			var err error
			graph, err = s.deps.Navigator.Relationships(ctx, nav, s.sessionLive(lookup), path)
			if err != nil {
				return 0, err
			}
			return len(graph.Relationships), nil
		})
		if err != nil {
			return nil, err
		}
		return graph, nil
	}
	if err != nil {
		return nil, s.schemaReadError(ctx, req, err)
	}
	return graph, nil
}
