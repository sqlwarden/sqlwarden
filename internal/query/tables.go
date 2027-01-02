package query

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/execution"
)

// ErrTableInput reports an invalid table reference or batch size.
var ErrTableInput = errors.New("invalid table request")

// ErrSchemaUnsupported identifies a missing metadata capability.
var ErrSchemaUnsupported = execution.ErrSchemaUnsupported

// ErrRelationshipsUnsupported means the engine cannot load relationship graphs.
var ErrRelationshipsUnsupported = execution.ErrRelationshipsUnsupported

// ErrDefinitionUnsupported means the engine cannot load an object's source.
var ErrDefinitionUnsupported = execution.ErrDefinitionUnsupported

// TableMatches contains exact object references. Partial results name the limit reached.
type TableMatches struct {
	Items      []ObjectRef `json:"items"`
	Partial    bool        `json:"partial"`
	Reason     string      `json:"reason,omitempty"`
	RetryAfter int         `json:"retry_after_seconds,omitempty"`
}

const (
	maxSearchFolders = 3000
	maxSearchEntries = 3000
)

type tableFolder struct {
	parent ScopePath
	kind   string
}

type tableSearch struct {
	TableMatches
	tree            Tree
	name            string
	cached, missing []tableFolder
	queued, visited int
}

func (search *tableSearch) enqueue(parent ScopePath, node metadata.Node) {
	for _, folder := range node.Folders {
		if !search.tree.Nodes[folder.Child].Scope && !folder.Contains("table") && !folder.Contains("view") {
			continue
		}
		if search.queued == maxSearchFolders {
			search.Partial, search.Reason = true, "folder_limit"
			return
		}
		search.cached = append(search.cached, tableFolder{parent, folder.Kind})
		search.queued++
	}
}

func (search *tableSearch) scan(ctx context.Context, listing Listing) error {
	for _, item := range listing.Items {
		if err := ctx.Err(); err != nil {
			return err
		}
		if search.full() {
			return nil
		}
		search.visited++
		ref := ObjectRef{Scope: listing.Parent, Kind: item.Kind, Name: item.Name}
		if node := search.tree.Nodes[item.Kind]; node.Scope {
			search.enqueue(ref.Path(), node)
		} else if (item.Kind == "table" || item.Kind == "view") && strings.Contains(strings.ToLower(item.Name), search.name) {
			search.Items = append(search.Items, ref)
		}
	}
	return nil
}

// Check only when work remains: a full final page can still be complete.
func (search *tableSearch) full() bool {
	if len(search.Items) == maxLookupObjects {
		search.Reason = "match_limit"
	} else if search.visited == maxSearchEntries {
		search.Reason = "entry_limit"
	}
	search.Partial = search.Reason != ""
	return search.Partial
}

func (s *Service) tableRequest(ctx context.Context, p access.Principal, id int64) (*schemaRequest, error) {
	if !p.Credential.Kind.Delegated() {
		return nil, ErrForbidden
	}
	return s.authorizeSchema(access.BeginOperation(ctx), p, access.ConnRef{ConnectionID: id}, "")
}

// FindTables searches visible tables and views under a grant, visiting cached folders before opening agent sessions.
func (s *Service) FindTables(ctx context.Context, p access.Principal, id int64, name string) (TableMatches, error) {
	start := time.Now()
	req, err := s.tableRequest(ctx, p, id)
	if err != nil {
		return TableMatches{}, err
	}
	ctx, cancel := context.WithDeadline(ctx, req.bounds.end(start))
	defer cancel()
	tree, ok := s.navigatorTree(req.conn.Driver)
	if !ok {
		return TableMatches{}, ErrSchemaNavigatorUnsupported
	}
	nav, err := s.navigatorConnection(ctx, req.conn)
	if err != nil {
		return TableMatches{}, err
	}
	search := tableSearch{tree: tree, name: strings.ToLower(name), TableMatches: TableMatches{Items: []ObjectRef{}}}
	search.enqueue("", tree.Root)
	loads := 0
	for len(search.cached)+len(search.missing) > 0 && !search.full() {
		if err := ctx.Err(); err != nil {
			return TableMatches{}, err
		}
		var folder tableFolder
		live := len(search.cached) == 0
		if live {
			if loads >= s.deps.SearchLiveLoads {
				search.Partial, search.Reason = true, "load_limit"
				break
			}
			folder, search.missing = search.missing[0], search.missing[1:]
			loads++
		} else {
			folder, search.cached = search.cached[0], search.cached[1:]
		}
		listing, err := s.schemaFolder(ctx, p, req, start, nav, tree, folder.parent, folder.kind, live)
		var rate *AgentSchemaRateError
		switch {
		case !live && errors.Is(err, ErrSchemaSessionRequired):
			search.missing = append(search.missing, folder)
		case errors.As(err, &rate):
			search.Partial, search.Reason, search.RetryAfter = true, "schema_live_rate", int(math.Ceil(rate.RetryAfter.Seconds()))
		case err != nil:
			return TableMatches{}, err
		default:
			if err := search.scan(ctx, listing); err != nil {
				return TableMatches{}, err
			}
		}
	}
	return search.TableMatches, ctx.Err()
}

// TableDetails includes only relationships touching the returned objects.
type TableDetails struct {
	Items         []SchemaObject          `json:"items"`
	Relationships []metadata.Relationship `json:"relationships"`
}

// TableRef exposes the segment array used by ObjectRef on the wire to schema inference.
type TableRef struct {
	Scope []ScopeSegment `json:"scope"`
	Kind  string         `json:"kind"`
	Name  string         `json:"name"`
}

func (table TableRef) object(tree Tree) (ObjectRef, error) {
	parent := ""
	for _, segment := range table.Scope {
		if !tree.Nodes[segment.Kind].Scope || segment.Name == "" || len(tree.FoldersContaining(parent, segment.Kind)) == 0 {
			return ObjectRef{}, ErrTableInput
		}
		parent = segment.Kind
	}
	if table.Name == "" || table.Kind != "table" && table.Kind != "view" || len(tree.FoldersContaining(parent, table.Kind)) == 0 {
		return ObjectRef{}, ErrTableInput
	}
	return ObjectRef{Scope: metadata.NewScopePath(table.Scope...), Name: table.Name, Kind: table.Kind}, nil
}

// DescribeTables loads up to twenty exact references under one grant and deadline.
func (s *Service) DescribeTables(ctx context.Context, p access.Principal, id int64, tables []TableRef, source bool) (TableDetails, error) {
	start := time.Now()
	req, err := s.tableRequest(ctx, p, id)
	if err != nil {
		return TableDetails{}, err
	}
	ctx, cancel := context.WithDeadline(ctx, req.bounds.end(start))
	defer cancel()
	if len(tables) == 0 || len(tables) > maxLookupObjects {
		return TableDetails{}, ErrTableInput
	}
	tree, ok := s.navigatorTree(req.conn.Driver)
	if !ok {
		return TableDetails{}, ErrSchemaNavigatorUnsupported
	}
	refs := make([]ObjectRef, len(tables))
	for i, table := range tables {
		refs[i], err = table.object(tree)
		if err != nil {
			return TableDetails{}, err
		}
	}
	objects, err := s.delegatedSchemaObjects(ctx, p, req, refs, start)
	if err != nil {
		return TableDetails{}, err
	}
	details := TableDetails{Items: objects, Relationships: []metadata.Relationship{}}
	seen := map[ScopePath]bool{}
	for i, obj := range objects {
		if !source {
			objects[i].Descriptors = nil
		} else if !slices.ContainsFunc(obj.Descriptors, func(d metadata.Descriptor) bool { return d.Source != nil }) {
			d, err := s.delegatedDefinition(ctx, p, req, start, obj.Ref)
			if err != nil {
				return TableDetails{}, err
			}
			if d != nil {
				objects[i].Descriptors = append(slices.Clip(obj.Descriptors), *d)
			}
		}
		scope := obj.Ref.Scope
		if seen[scope] {
			continue
		}
		seen[scope] = true
		graph, err := s.schemaRelationships(ctx, p, req, start, scope)
		if err != nil {
			return TableDetails{}, err
		}
		for _, edge := range graph.Relationships {
			if slices.ContainsFunc(objects, func(o SchemaObject) bool { return o.Ref == edge.Source || o.Ref == edge.References }) {
				details.Relationships = append(details.Relationships, edge)
			}
		}
	}
	return details, ctx.Err()
}
