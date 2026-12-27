package schema

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine/metadata"
)

func TestPurgeSeparatesListingLoads(t *testing.T) {
	for _, path := range []string{"shared", "private", "refresh"} {
		t.Run(path, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			store := newFakeStore()
			n := newTestNavigator(store)
			conn := Connection{ID: 1, Persistent: true, ShowAllDatabases: true}
			old, fresh := newFakeCatalog(), newFakeCatalog()
			old.set("", "databases", metadata.Child{Kind: "database", Name: "old"})
			fresh.set("", "databases", metadata.Child{Kind: "database", Name: "fresh"})
			if path == "refresh" {
				if _, err := n.Children(ctx, conn, old.Tree(), old, "", "databases"); err != nil {
					t.Fatal(err)
				}
			}
			old.entered, old.release = make(chan struct{}, 1), make(chan struct{})
			release := sync.OnceFunc(func() { close(old.release) })
			defer release()
			done := make(chan error, 1)
			go func() {
				var err error
				switch path {
				case "shared":
					_, err = n.Children(ctx, conn, old.Tree(), old, "", "databases")
				case "private":
					_, err = n.LoadChildren(ctx, conn, old.Tree(), old, "", "databases")
				case "refresh":
					_, err = n.Refresh(ctx, conn, old.Tree(), old, "")
				}
				done <- err
			}()
			select {
			case <-old.entered:
			case err := <-done:
				t.Fatalf("load missed gate: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if err := n.PurgeSnapshots(ctx, conn.ID); err != nil {
				t.Fatal(err)
			}
			check := func(reader *Navigator, live Live) {
				t.Helper()
				got, err := reader.Children(ctx, conn, fresh.Tree(), live, "", "databases")
				if err != nil || len(got.Items) != 1 || got.Items[0].Name != "fresh" {
					t.Fatalf("listing %+v, %v", got, err)
				}
			}
			check(n, fresh)
			release()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			check(n, nil)
			check(newTestNavigator(store), nil)
		})
	}
}

type pausedObjectLoader struct {
	Live
	started, release chan struct{}
}

func (l pausedObjectLoader) InspectObjects(ctx context.Context, refs []metadata.ObjectRef) ([]metadata.Object, error) {
	close(l.started)
	select {
	case <-l.release:
		return []metadata.Object{{Ref: refs[0]}}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l pausedObjectLoader) InspectRelationships(ctx context.Context, scope metadata.ScopePath) (*metadata.RelationshipGraph, error) {
	close(l.started)
	select {
	case <-l.release:
		return &metadata.RelationshipGraph{Scope: scope}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestPurgeDoesNotRestoreRelationships(t *testing.T) {
	ctx, store := t.Context(), newFakeStore()
	n := newTestNavigator(store)
	conn := Connection{ID: 1, Persistent: true}
	scope := schemaPathOf("app", "public")
	live := pausedObjectLoader{started: make(chan struct{}), release: make(chan struct{})}
	done := make(chan error, 1)
	go func() { _, err := n.Relationships(ctx, conn, live, scope); done <- err }()
	<-live.started
	n.PurgeConnection(conn.ID)
	close(live.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, reader := range []*Navigator{n, newTestNavigator(store)} {
		if _, err := reader.Relationships(ctx, conn, nil, scope); !errors.Is(err, ErrSessionRequired) {
			t.Fatalf("stale relationships: %v", err)
		}
	}
}

type pausedObjectWrite struct {
	*fakeStore
	started, release chan struct{}
}

func (s *pausedObjectWrite) UpsertSchemaObjects(ctx context.Context, rows []database.SchemaObject) error {
	close(s.started)
	<-s.release
	return s.fakeStore.UpsertSchemaObjects(ctx, rows)
}

func TestPurgeOrdersStoredWritesPerConnection(t *testing.T) {
	ctx := t.Context()
	store := &pausedObjectWrite{fakeStore: newFakeStore(), started: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(store.release) })
	defer release()
	n := newTestNavigator(store)
	conn := Connection{ID: 1, Persistent: true}
	ref := metadata.ObjectRef{Kind: "table", Name: "old"}
	live := newFakeCatalog()
	live.objects[ref] = metadata.Object{Ref: ref}
	written := make(chan error, 1)
	go func() { _, err := n.Objects(ctx, conn, live, []metadata.ObjectRef{ref}); written <- err }()
	<-store.started
	purged := make(chan error, 1)
	go func() { purged <- n.PurgeSnapshots(ctx, conn.ID) }()
	other := Connection{ID: 2}
	if _, err := n.Objects(ctx, other, live, []metadata.ObjectRef{ref}); err != nil {
		t.Fatal(err)
	}
	release()
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if err := <-purged; err != nil {
		t.Fatal(err)
	}
	if _, err := n.Objects(ctx, conn, nil, []metadata.ObjectRef{ref}); !errors.Is(err, ErrSessionRequired) {
		t.Fatalf("stale object after write: %v", err)
	}
	if _, err := n.Objects(ctx, other, nil, []metadata.ObjectRef{ref}); err != nil {
		t.Fatalf("unrelated connection lost its cache: %v", err)
	}
}

type pausedStoredObjects struct {
	*fakeStore
	read, release chan struct{}
}

func (s *pausedStoredObjects) SchemaObjects(ctx context.Context, id int64, keys []database.SchemaObjectKey) ([]database.SchemaObject, error) {
	rows, err := s.fakeStore.SchemaObjects(ctx, id, keys)
	close(s.read)
	<-s.release
	return rows, err
}

func TestPurgeDiscardsInFlightStoredRead(t *testing.T) {
	ctx := t.Context()
	store := &pausedStoredObjects{fakeStore: newFakeStore(), read: make(chan struct{}), release: make(chan struct{})}
	n := newTestNavigator(store)
	conn := Connection{ID: 1, Persistent: true}
	ref := metadata.ObjectRef{Kind: "table", Name: "old"}
	if err := n.saveObjects(ctx, conn, []metadata.Object{{Ref: ref}}); err != nil {
		t.Fatal(err)
	}
	n.ForgetConnection(conn.ID)
	done := make(chan error, 1)
	go func() { _, err := n.Objects(ctx, conn, nil, []metadata.ObjectRef{ref}); done <- err }()
	<-store.read
	if err := n.PurgeSnapshots(ctx, conn.ID); err != nil {
		t.Fatal(err)
	}
	close(store.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	conn.Persistent = false
	if _, err := n.Objects(ctx, conn, nil, []metadata.ObjectRef{ref}); !errors.Is(err, ErrSessionRequired) {
		t.Fatalf("purged row warmed memory: %v", err)
	}
}

func TestPurgeDoesNotRestorePreviousObject(t *testing.T) {
	store := newFakeStore()
	n := NewNavigator(store, nil)
	conn := Connection{ID: 1, Persistent: true}
	refs := []metadata.ObjectRef{{Kind: "table", Name: "before"}}
	live := pausedObjectLoader{started: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(live.release) })
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := n.Objects(t.Context(), conn, live, refs)
		done <- err
	}()
	<-live.started
	n.PurgeConnection(conn.ID)
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, reader := range []*Navigator{n, NewNavigator(store, nil)} {
		if _, err := reader.Objects(t.Context(), conn, nil, refs); !errors.Is(err, ErrSessionRequired) {
			t.Fatal("a lookup started after purge can still read the previous object")
		}
	}
}
