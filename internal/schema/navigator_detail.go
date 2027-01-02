package schema

import (
	"context"
	"fmt"

	"github.com/sqlwarden/internal/database"
	metadata "github.com/sqlwarden/internal/engine/metadata"
)

// Objects returns the objects named by refs in the order of refs and leaves out
// those that do not exist. Objects that are not cached are loaded through live
// and stored; without live they make the call fail with ErrSessionRequired.
func (n *Navigator) Objects(ctx context.Context, conn Connection, live Live, refs []metadata.ObjectRef) ([]metadata.Object, error) {
	found := make(map[metadata.ObjectRef]metadata.Object, len(refs))
	var misses []metadata.ObjectRef
	n.mu.Lock()
	mem := n.memoryFor(conn.ID)
	for _, ref := range refs {
		if entry, ok := mem.objects[ref]; ok && n.fresh(entry.at) {
			found[ref] = entry.value
		} else {
			misses = append(misses, ref)
		}
	}
	n.mu.Unlock()

	if len(misses) > 0 && conn.Persistent && n.store != nil {
		keys := make([]database.SchemaObjectKey, 0, len(misses))
		for _, ref := range misses {
			keys = append(keys, schemaObjectKey(ref))
		}
		rows, err := n.store.SchemaObjects(ctx, conn.ID, keys)
		if err != nil {
			return nil, fmt.Errorf("read cached objects: %w", err)
		}
		var warmed []metadata.Object
		for _, row := range rows {
			var obj metadata.Object
			if err := gunzipJSON(row.ObjectData, &obj); err != nil {
				return nil, fmt.Errorf("decode cached object: %w", err)
			}
			found[obj.Ref] = obj
			warmed = append(warmed, obj)
		}
		n.rememberObjects(mem, warmed)
		misses = remainingRefs(misses, found)
	}

	if len(misses) > 0 {
		if live == nil {
			return nil, ErrSessionRequired
		}
		inspected, err := live.InspectObjects(ctx, misses)
		if err != nil {
			return nil, err
		}
		if n.lockGeneration(conn.ID, mem) {
			err := n.saveObjects(ctx, conn, inspected)
			mem.publish.Unlock()
			if err != nil {
				return nil, err
			}
		}
		for _, obj := range inspected {
			found[obj.Ref] = obj
		}
	}

	out := make([]metadata.Object, 0, len(found))
	for _, ref := range refs {
		if obj, ok := found[ref]; ok {
			out = append(out, obj)
		}
	}
	return out, nil
}

// Relationships returns the relationships of scope from the cache or through
// live, whose result it stores. It returns ErrSessionRequired when live is
// needed but nil. The graph is shared with the cache and must not be modified.
func (n *Navigator) Relationships(ctx context.Context, conn Connection, live Live, scope metadata.ScopePath) (*metadata.RelationshipGraph, error) {
	n.mu.Lock()
	mem := n.memoryFor(conn.ID)
	entry, ok := mem.relationships[scope]
	n.mu.Unlock()
	if ok && n.fresh(entry.at) {
		return entry.value, nil
	}
	if conn.Persistent && n.store != nil {
		row, found, err := n.store.SchemaRelationship(ctx, conn.ID, string(scope))
		if err != nil {
			return nil, fmt.Errorf("read cached relationships: %w", err)
		}
		if found {
			var cached metadata.RelationshipGraph
			if err := gunzipJSON(row.Data, &cached); err != nil {
				return nil, fmt.Errorf("decode cached relationships: %w", err)
			}
			n.rememberRelationships(mem, scope, &cached)
			return &cached, nil
		}
	}
	if live == nil {
		return nil, ErrSessionRequired
	}
	graph, err := live.InspectRelationships(ctx, scope)
	if err != nil {
		return nil, err
	}
	if !n.lockGeneration(conn.ID, mem) {
		return graph, nil
	}
	defer mem.publish.Unlock()
	n.rememberRelationships(mem, scope, graph)
	if conn.Persistent && n.store != nil {
		data, err := gzipJSON(graph)
		if err != nil {
			return nil, fmt.Errorf("encode relationships: %w", err)
		}
		row := database.SchemaRelationship{ConnectionID: conn.ID, Scope: string(scope), Data: data, FetchedAt: n.now().UTC()}
		if err := n.store.UpsertSchemaRelationship(ctx, row); err != nil {
			return nil, fmt.Errorf("store relationships: %w", err)
		}
	}
	return graph, nil
}

// Invalidate drops the cached object details and relationships at root, below
// it and of the scopes that contain it, and tells the other processes. Folder
// listings stay cached.
func (n *Navigator) Invalidate(ctx context.Context, conn Connection, root metadata.ScopePath) error {
	err := n.invalidateDetail(ctx, conn, root)
	n.publishInvalidation(conn.ID)
	return err
}

func (n *Navigator) rememberObjects(mem *connectionMemory, objects []metadata.Object) {
	n.mu.Lock()
	defer n.mu.Unlock()
	at := n.now()
	for _, obj := range objects {
		mem.objects[obj.Ref] = memoryEntry[metadata.Object]{value: obj, at: at}
	}
}

func (n *Navigator) rememberRelationships(mem *connectionMemory, scope metadata.ScopePath, graph *metadata.RelationshipGraph) {
	n.mu.Lock()
	defer n.mu.Unlock()
	mem.relationships[scope] = memoryEntry[*metadata.RelationshipGraph]{value: graph, at: n.now()}
}

func (n *Navigator) saveObjects(ctx context.Context, conn Connection, objects []metadata.Object) error {
	n.rememberObjects(n.generation(conn.ID), objects)
	if !conn.Persistent || n.store == nil || len(objects) == 0 {
		return nil
	}
	fetchedAt := n.now().UTC()
	rows := make([]database.SchemaObject, 0, len(objects))
	for _, obj := range objects {
		data, err := gzipJSON(obj)
		if err != nil {
			return fmt.Errorf("encode object: %w", err)
		}
		key := schemaObjectKey(obj.Ref)
		rows = append(rows, database.SchemaObject{ConnectionID: conn.ID, Scope: key.Scope, Kind: key.Kind, Name: key.Name, ObjectData: data, FetchedAt: fetchedAt})
	}
	if err := n.store.UpsertSchemaObjects(ctx, rows); err != nil {
		return fmt.Errorf("store objects: %w", err)
	}
	return nil
}

func schemaObjectKey(ref metadata.ObjectRef) database.SchemaObjectKey {
	return database.SchemaObjectKey{Scope: string(ref.Scope), Kind: ref.Kind, Name: ref.Name}
}

func remainingRefs(refs []metadata.ObjectRef, found map[metadata.ObjectRef]metadata.Object) []metadata.ObjectRef {
	out := refs[:0:0]
	for _, ref := range refs {
		if _, ok := found[ref]; !ok {
			out = append(out, ref)
		}
	}
	return out
}
