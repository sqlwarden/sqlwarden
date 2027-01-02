// Package schema caches the metadata of target databases for the navigator and
// completion.
package schema

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/sqlwarden/internal/database"
	metadata "github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/platform/invalidate"
	"golang.org/x/sync/singleflight"
)

// Errors of a Navigator. ErrSessionRequired reports a read that the cache
// cannot answer without a database session.
var (
	ErrSessionRequired = errors.New("schema: live session required")
	ErrUnknownFolder   = errors.New("schema: unknown folder")
)

// Values of Listing.Source, naming where a listing was read from.
const (
	SourceMemory = "memory"
	SourceStore  = "store"
	SourceLive   = "live"
)

// Connection carries the per-connection settings the navigator applies at
// read time. Persistent gates the store.
type Connection struct {
	ID               int64
	DefaultScope     metadata.ScopePath
	ShowSystem       bool
	ShowAllDatabases bool
	Persistent       bool
}

// Listing is the content of one navigator folder. Items may be shared with the
// cache and must not be modified.
type Listing struct {
	Parent    metadata.ScopePath
	Folder    string
	Items     []metadata.Child
	FetchedAt time.Time
	Source    string
}

// Store persists the navigator cache of each connection.
type Store interface {
	// DeleteSchemaCache removes all stored listings, objects and relationships for connID.
	DeleteSchemaCache(ctx context.Context, connID int64) error
	// SchemaListing returns the stored children of a node, or false when they
	// are not stored.
	SchemaListing(ctx context.Context, connID int64, parentPath, folder string) (database.SchemaListing, bool, error)
	// SchemaListingsWithin returns the listings at root and below it.
	SchemaListingsWithin(ctx context.Context, connID int64, root string) ([]database.SchemaListing, error)
	// UpsertSchemaListings stores rows, replacing listings of the same nodes.
	UpsertSchemaListings(ctx context.Context, rows []database.SchemaListing) error
	// DeleteSchemaListingsWithin deletes the listings at root and below it.
	DeleteSchemaListingsWithin(ctx context.Context, connID int64, root string) error
	// SchemaObjects returns the stored objects among keys. Missing keys are
	// left out.
	SchemaObjects(ctx context.Context, connID int64, keys []database.SchemaObjectKey) ([]database.SchemaObject, error)
	// AllSchemaObjects returns every stored object of the connection.
	AllSchemaObjects(ctx context.Context, connID int64) ([]database.SchemaObject, error)
	// UpsertSchemaObjects stores rows, replacing objects with the same key.
	UpsertSchemaObjects(ctx context.Context, rows []database.SchemaObject) error
	// DeleteSchemaObjects deletes the objects whose scope is within the given
	// one, and those named by exact.
	DeleteSchemaObjects(ctx context.Context, connID int64, within string, exact []database.SchemaObjectKey) error
	// SchemaRelationship returns the stored relationships of a scope, or false
	// when they are not stored.
	SchemaRelationship(ctx context.Context, connID int64, scope string) (database.SchemaRelationship, bool, error)
	// UpsertSchemaRelationship stores row, replacing the relationships of the
	// same scope.
	UpsertSchemaRelationship(ctx context.Context, row database.SchemaRelationship) error
	// DeleteSchemaRelationships deletes the relationships scoped within the
	// given scope, and those of the exact scopes.
	DeleteSchemaRelationships(ctx context.Context, connID int64, within string, exact []string) error
}

type listingKey struct {
	parent metadata.ScopePath
	folder string
}

// memoryEntry is a value held in navigator memory with the time it was
// remembered, which the memory ceiling is measured from.
type memoryEntry[T any] struct {
	value T
	at    time.Time
}

// A connectionMemory is one generation. A load retains its generation across
// target and store reads, so a purge can detach it without waiting for either.
type connectionMemory struct {
	publish sync.Mutex
	group   singleflight.Group
	// The navigator mutex protects inflight and calls to DoChan and Forget,
	// so a key is present exactly when a caller would join that load.
	inflight map[string]struct{}

	listings      map[listingKey]memoryEntry[Listing]
	objects       map[metadata.ObjectRef]memoryEntry[metadata.Object]
	relationships map[metadata.ScopePath]memoryEntry[*metadata.RelationshipGraph]
}

// navigatorMemoryTTL bounds how long a remembered listing, object or
// relationship graph is served without being reloaded, so a lost
// invalidation self-heals.
const navigatorMemoryTTL = 15 * time.Minute

// Navigator serves lazily loaded navigator listings from memory, then the
// persistent store, then the caller's database session. It never opens a
// connection itself.
type Navigator struct {
	store  Store
	logger *slog.Logger
	now    func() time.Time

	bus invalidate.Invalidator
	// origin identifies this instance in published invalidation keys so its
	// own messages, whose local work is already done, are not applied twice.
	origin string

	mu     sync.Mutex
	memory map[int64]*connectionMemory
	// sessionScopes memoizes database session scopes by connection, then by
	// session key.
	sessionScopes map[int64]map[string]sessionScopeMemo

	decoded *decodeMemo
}

// navigatorLoadTimeout bounds a shared live load so a hung target cannot pin
// its singleflight key and block every later request for the same folder.
const navigatorLoadTimeout = 2 * time.Minute

// NavigatorOption configures a Navigator.
type NavigatorOption func(*Navigator)

// WithInvalidator connects the navigator to an invalidation bus. Refresh,
// Invalidate, Refresh, PurgeConnection and PurgeSnapshots publish on invalidate.TopicSchema and
// invalidate.TopicCompletion, and the navigator drops its memory for
// connections invalidated by other instances.
func WithInvalidator(inv invalidate.Invalidator) NavigatorOption {
	return func(n *Navigator) { n.bus = inv }
}

// WithClock replaces the navigator's time source.
func WithClock(now func() time.Time) NavigatorOption {
	return func(n *Navigator) {
		if now != nil {
			n.now = now
		}
	}
}

// NewNavigator returns a navigator. A nil store keeps the cache in memory only,
// and a nil logger discards logs.
func NewNavigator(store Store, logger *slog.Logger, opts ...NavigatorOption) *Navigator {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	n := &Navigator{
		store:         store,
		logger:        logger,
		now:           time.Now,
		origin:        newOriginID(),
		memory:        map[int64]*connectionMemory{},
		sessionScopes: map[int64]map[string]sessionScopeMemo{},
		decoded:       newDecodeMemo(),
	}
	for _, opt := range opts {
		opt(n)
	}
	// The subscriptions live as long as the bus, which the composition root
	// owns.
	if n.bus != nil {
		n.bus.Subscribe(invalidate.TopicSchema, n.applySchemaInvalidation)
		n.bus.Subscribe(invalidate.TopicCompletion, n.applyCompletionInvalidation)
	}
	return n
}

// memoryFor returns the connection's memory cache; callers must hold n.mu.
func (n *Navigator) memoryFor(connID int64) *connectionMemory {
	mem, ok := n.memory[connID]
	if !ok {
		mem = &connectionMemory{
			inflight:      map[string]struct{}{},
			listings:      map[listingKey]memoryEntry[Listing]{},
			objects:       map[metadata.ObjectRef]memoryEntry[metadata.Object]{},
			relationships: map[metadata.ScopePath]memoryEntry[*metadata.RelationshipGraph]{},
		}
		n.memory[connID] = mem
	}
	return mem
}

// fresh reports whether a memory entry remembered at at is within the memory
// ceiling.
func (n *Navigator) fresh(at time.Time) bool {
	return n.now().Sub(at) < navigatorMemoryTTL
}

// cachedListing returns the connection's remembered listing for key when it
// is within the memory ceiling; callers must hold n.mu.
func (n *Navigator) cachedListing(connID int64, key listingKey) (Listing, bool) {
	entry, ok := n.memoryFor(connID).listings[key]
	if !ok || !n.fresh(entry.at) {
		return Listing{}, false
	}
	return entry.value, true
}

func (n *Navigator) generation(connID int64) *connectionMemory {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.memoryFor(connID)
}

// lockGeneration serializes publication with snapshot deletion for one
// connection. Never hold either lock during a target lookup. On success
// the caller owns mem.publish until the store write finishes.
func (n *Navigator) lockGeneration(connID int64, mem *connectionMemory) bool {
	mem.publish.Lock()
	n.mu.Lock()
	current := n.memory[connID] == mem
	n.mu.Unlock()
	if !current {
		mem.publish.Unlock()
	}
	return current
}

// ForgetConnection drops this instance's in-memory state for a connection.
// It is local: it describes this process (for example its last database session
// closing), not a change to the schema other instances share.
func (n *Navigator) ForgetConnection(connID int64) {
	_ = n.forget(connID, nil)
}

func (n *Navigator) forget(connID int64, remove func() error) error {
	mem := n.generation(connID)
	for !n.lockGeneration(connID, mem) {
		mem = n.generation(connID)
	}
	defer mem.publish.Unlock()
	var err error
	if remove != nil {
		err = remove()
	}
	n.mu.Lock()
	delete(n.memory, connID)
	delete(n.sessionScopes, connID)
	n.decoded.forget(connID)
	n.mu.Unlock()
	return err
}

// PurgeSnapshots removes a connection's stored snapshots, drops its local
// generation and notifies subscribers even if the store returns an error.
func (n *Navigator) PurgeSnapshots(ctx context.Context, connID int64) error {
	err := n.forget(connID, func() error {
		if n.store == nil {
			return nil
		}
		return n.store.DeleteSchemaCache(ctx, connID)
	})
	n.publishInvalidation(connID)
	return err
}

// PurgeConnection forgets a connection locally and tells other instances to do
// the same, for changes to the shared snapshot store.
func (n *Navigator) PurgeConnection(connID int64) {
	n.ForgetConnection(connID)
	n.publishInvalidation(connID)
}

// Children lists one folder of parent. It loads through live only what neither
// memory nor the store holds, and returns ErrSessionRequired when live is nil
// then. A folder that tree does not define is ErrUnknownFolder.
func (n *Navigator) Children(ctx context.Context, conn Connection, tree metadata.Tree, live Live, parent metadata.ScopePath, folderKind string) (Listing, error) {
	folder, ok := tree.Folder(tree.NodeKindOf(parent), folderKind)
	if !ok {
		return Listing{}, ErrUnknownFolder
	}
	listing, _, err := n.cachedOrLoad(ctx, conn, tree, live, parent, folder, navigatorLoadTimeout)
	if err != nil {
		return Listing{}, err
	}
	return n.present(conn, tree, listing), nil
}

// LoadChildren loads one folder of parent through live and caches the result for
// every caller. Unlike Children it does not read the cache, and it neither joins the
// load of another caller nor shares its own: the load ends with ctx, and nobody
// else fails with it. A folder that tree does not define is ErrUnknownFolder.
func (n *Navigator) LoadChildren(ctx context.Context, conn Connection, tree metadata.Tree, live Live, parent metadata.ScopePath, folderKind string) (Listing, error) {
	folder, ok := tree.Folder(tree.NodeKindOf(parent), folderKind)
	if !ok {
		return Listing{}, ErrUnknownFolder
	}
	mem := n.generation(conn.ID)
	listings, err := n.load(ctx, live, tree.DatabaseOf(parent), folder, []metadata.ScopePath{parent})
	if err != nil {
		return Listing{}, err
	}
	if err := n.saveLoad(ctx, conn, mem, listings); err != nil {
		return Listing{}, err
	}
	listing := listings[0]
	listing.Source = SourceLive
	return n.present(conn, tree, listing), nil
}

// loadOrigin reports how cachedOrLoad obtained a listing: from the memory or
// store cache, by starting a live load, or by joining one already running.
type loadOrigin int

const (
	originNone loadOrigin = iota
	originCache
	originStarted
	originJoined
)

func flightKeyFor(connID int64, parent metadata.ScopePath, folder string) string {
	return fmt.Sprintf("%d\x00%s\x00%s", connID, parent, folder)
}

// cachedOrLoad serves the listing from memory, then the store, then a shared
// live load bounded by timeout. No live load starts once ctx is done.
func (n *Navigator) cachedOrLoad(ctx context.Context, conn Connection, tree metadata.Tree, live Live, parent metadata.ScopePath, folder metadata.Folder, timeout time.Duration) (Listing, loadOrigin, error) {
	key := listingKey{parent: parent, folder: folder.Kind}
	n.mu.Lock()
	mem := n.memoryFor(conn.ID)
	cached, ok := n.cachedListing(conn.ID, key)
	n.mu.Unlock()
	if ok {
		cached.Source = SourceMemory
		return cached, originCache, nil
	}
	if conn.Persistent && n.store != nil {
		row, found, err := n.store.SchemaListing(ctx, conn.ID, string(parent), folder.Kind)
		if err != nil {
			return Listing{}, originNone, fmt.Errorf("read cached listing: %w", err)
		}
		if found {
			listing, err := decodeListing(row)
			if err != nil {
				return Listing{}, originNone, err
			}
			n.remember(mem, listing)
			listing.Source = SourceStore
			return listing, originCache, nil
		}
	}
	if live == nil {
		return Listing{}, originNone, ErrSessionRequired
	}
	flightKey := flightKeyFor(conn.ID, parent, folder.Kind)
	n.mu.Lock()
	// Re-checked under mu: a load that finished since the first check has
	// already remembered its listing and forgotten its flight.
	if cached, ok := n.cachedListing(conn.ID, key); ok {
		n.mu.Unlock()
		cached.Source = SourceMemory
		return cached, originCache, nil
	}
	if err := ctx.Err(); err != nil {
		n.mu.Unlock()
		return Listing{}, originNone, err
	}
	origin := originStarted
	if _, running := mem.inflight[flightKey]; running {
		origin = originJoined
	} else {
		mem.inflight[flightKey] = struct{}{}
	}
	// The shared load outlives any single waiter's cancellation so coalesced
	// callers are not failed by whichever request happened to start it.
	result := mem.group.DoChan(flightKey, func() (any, error) {
		defer func() {
			n.mu.Lock()
			mem.group.Forget(flightKey)
			delete(mem.inflight, flightKey)
			n.mu.Unlock()
		}()
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()
		listings, err := n.load(flightCtx, live, tree.DatabaseOf(parent), folder, []metadata.ScopePath{parent})
		if err != nil {
			return nil, err
		}
		if err := n.saveLoad(flightCtx, conn, mem, listings); err != nil {
			return nil, err
		}
		return listings[0], nil
	})
	n.mu.Unlock()
	select {
	case <-ctx.Done():
		return Listing{}, origin, ctx.Err()
	case res := <-result:
		if res.Err != nil {
			return Listing{}, origin, res.Err
		}
		listing := res.Val.(Listing)
		listing.Source = SourceLive
		return listing, origin, nil
	}
}

// load runs folder's loader once for all parents, which must share database.
// Every parent gets a listing, empty when the loader returned nothing for it.
func (n *Navigator) load(ctx context.Context, live Live, database string, folder metadata.Folder, parents []metadata.ScopePath) ([]Listing, error) {
	children, err := live.LoadChildren(ctx, database, folder, parents)
	if err != nil {
		return nil, err
	}
	fetchedAt := n.now().UTC()
	out := make([]Listing, 0, len(parents))
	for _, parent := range parents {
		items := children[parent]
		if items == nil {
			items = []metadata.Child{}
		}
		out = append(out, Listing{Parent: parent, Folder: folder.Kind, Items: items, FetchedAt: fetchedAt})
	}
	return out, nil
}

func (n *Navigator) remember(mem *connectionMemory, listings ...Listing) {
	n.mu.Lock()
	defer n.mu.Unlock()
	at := n.now()
	for _, listing := range listings {
		listing.Source = ""
		mem.listings[listingKey{parent: listing.Parent, folder: listing.Folder}] = memoryEntry[Listing]{value: listing, at: at}
	}
}

func (n *Navigator) saveLoad(ctx context.Context, conn Connection, mem *connectionMemory, listings []Listing) error {
	if !n.lockGeneration(conn.ID, mem) {
		return nil
	}
	defer mem.publish.Unlock()
	return n.save(ctx, conn, mem, listings)
}

func (n *Navigator) save(ctx context.Context, conn Connection, mem *connectionMemory, listings []Listing) error {
	n.remember(mem, listings...)
	if !conn.Persistent || n.store == nil || len(listings) == 0 {
		return nil
	}
	rows := make([]database.SchemaListing, 0, len(listings))
	for _, listing := range listings {
		row, err := encodeListing(conn.ID, listing)
		if err != nil {
			return err
		}
		rows = append(rows, row)
	}
	if err := n.store.UpsertSchemaListings(ctx, rows); err != nil {
		return fmt.Errorf("store listings: %w", err)
	}
	return nil
}

// present applies read-time connection settings: system-object hiding, the
// show-all-databases filter, and marking the default database current. It
// never mutates cached data.
func (n *Navigator) present(conn Connection, tree metadata.Tree, listing Listing) Listing {
	items := make([]metadata.Child, 0, len(listing.Items))
	for _, item := range listing.Items {
		if item.System && !conn.ShowSystem {
			continue
		}
		items = append(items, item)
	}
	databaseKind := tree.DatabaseKind()
	folder, _ := tree.Folder(tree.NodeKindOf(listing.Parent), listing.Folder)
	defaultDatabase := ""
	if databaseKind != "" {
		defaultDatabase = conn.DefaultScope.Name(databaseKind)
	}
	if databaseKind != "" && folder.Child == databaseKind && defaultDatabase != "" {
		found := false
		filtered := items[:0]
		for _, item := range items {
			item.Current = item.Name == defaultDatabase
			found = found || item.Current
			if conn.ShowAllDatabases || item.Current {
				filtered = append(filtered, item)
			}
		}
		items = filtered
		if !found {
			items = append([]metadata.Child{{Kind: databaseKind, Name: defaultDatabase, Current: true}}, items...)
		}
	}
	listing.Items = items
	return listing
}

func encodeListing(connID int64, listing Listing) (database.SchemaListing, error) {
	data, err := gzipJSON(listing.Items)
	if err != nil {
		return database.SchemaListing{}, fmt.Errorf("encode listing: %w", err)
	}
	return database.SchemaListing{
		ConnectionID: connID,
		ParentPath:   string(listing.Parent),
		Folder:       listing.Folder,
		ChildrenData: data,
		FetchedAt:    listing.FetchedAt,
	}, nil
}

func decodeListing(row database.SchemaListing) (Listing, error) {
	var items []metadata.Child
	if err := gunzipJSON(row.ChildrenData, &items); err != nil {
		return Listing{}, fmt.Errorf("decode listing: %w", err)
	}
	if items == nil {
		items = []metadata.Child{}
	}
	return Listing{Parent: metadata.ScopePath(row.ParentPath), Folder: row.Folder, Items: items, FetchedAt: row.FetchedAt.UTC()}, nil
}
