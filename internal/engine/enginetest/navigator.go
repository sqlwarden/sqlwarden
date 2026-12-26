package enginetest

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/transaction"
)

// NavigatorCase names a folder that a navigator test loads for a batch of
// parents.
type NavigatorCase struct {
	NodeKind string
	Folder   string
	Parents  []metadata.ScopePath
}

// RunNavigatorContract asserts that each folder loader, given several parents
// at once, returns only requested parents and the same children it returns for
// each parent alone. Inspection must omit missing relations.
func RunNavigatorContract(t *testing.T, inspector metadata.SchemaInspector, database string, cases []NavigatorCase) {
	t.Helper()
	tree := inspector.Tree()
	if err := tree.Validate(); err != nil {
		t.Fatalf("navigator tree invalid: %v", err)
	}
	ctx := context.Background()
	q, err := inspector.Querier(ctx, database)
	if err != nil {
		t.Fatalf("Querier(%q): %v", database, err)
	}
	for _, c := range cases {
		folder, ok := tree.Folder(c.NodeKind, c.Folder)
		if !ok {
			t.Fatalf("folder %q under %q is not declared", c.Folder, c.NodeKind)
		}
		batch, err := folder.List(ctx, q, c.Parents)
		if err != nil {
			t.Fatalf("%s/%s batch: %v", c.NodeKind, c.Folder, err)
		}
		requested := map[metadata.ScopePath]bool{}
		for _, p := range c.Parents {
			requested[p] = true
		}
		for key := range batch {
			if !requested[key] {
				t.Fatalf("%s/%s returned unrequested parent %q", c.NodeKind, c.Folder, key)
			}
		}
		for _, p := range c.Parents {
			single, err := folder.List(ctx, q, []metadata.ScopePath{p})
			if err != nil {
				t.Fatalf("%s/%s single %q: %v", c.NodeKind, c.Folder, p, err)
			}
			if len(single[p]) == 0 && len(batch[p]) == 0 {
				continue
			}
			if !reflect.DeepEqual(single[p], batch[p]) {
				t.Fatalf("%s/%s parent %q: batch %v != single %v", c.NodeKind, c.Folder, p, batch[p], single[p])
			}
			if (c.Folder == "tables" || c.Folder == "views") && len(batch[p]) > 0 {
				checkRelationDetails(t, inspector, metadata.ObjectRef{Scope: p, Kind: "table", Name: batch[p][0].Name})
			}
			for _, child := range batch[p] {
				if !folder.Contains(child.Kind) {
					t.Fatalf("%s/%s returned kind %q outside the folder", c.NodeKind, c.Folder, child.Kind)
				}
			}
		}
	}
}

func checkRelationDetails(t *testing.T, inspector metadata.ObjectInspector, table metadata.ObjectRef) {
	t.Helper()
	missing := []metadata.ObjectRef{
		{Scope: table.Scope, Kind: "table", Name: "SW_ABSENT_TABLE"},
		{Scope: table.Scope, Kind: "view", Name: "SW_ABSENT_VIEW"},
	}
	objects, err := inspector.InspectObjects(t.Context(), append(missing, table))
	if err != nil || len(objects) != 1 || objects[0].Ref != table || objects[0].Relational == nil {
		t.Fatalf("mixed inspection: got %d objects, %v; want only the listed table", len(objects), err)
	}
	objects, err = inspector.InspectObjects(t.Context(), missing)
	if err != nil || len(objects) != 0 {
		t.Fatalf("repeated inspection: got %d objects, %v; want none", len(objects), err)
	}
}

// PinningDriver runs the statements of one StatementContext on one connection of
// its pool.
type PinningDriver interface {
	metadata.SchemaInspector
	metadata.DefinitionInspector
	metadata.RelationshipInspector
	transaction.Controller
	cancel.StatementCanceler
	// DB returns the connection pool.
	DB() *sql.DB
}

// RunPinnedMetadataContract checks that folders, objects, definitions and
// relationships load on the connection of their StatementContext. The pool
// gets no second connection, so a query beside the pinned one ends with an error.
func RunPinnedMetadataContract(t *testing.T, d PinningDriver, parents []metadata.ScopePath, refs []metadata.ObjectRef) {
	t.Helper()
	if err := d.BeginTx(t.Context()); err != nil {
		t.Fatal(err)
	}
	if q, err := d.Querier(t.Context(), ""); err != nil || q != d.DB() {
		t.Errorf("editor catalog reads must use the pool beside a transaction: %v", err)
	}
	if err := d.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	d.DB().SetMaxOpenConns(1)
	pinned := func(what string, load func(ctx context.Context) error) {
		t.Helper()
		ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
		defer stop()
		stmtCtx, release := d.StatementContext(ctx)
		before := d.DB().Stats().WaitCount
		err := load(stmtCtx)
		if d.DB().Stats().WaitCount != before {
			t.Errorf("%s tried to use a second connection", what)
		}
		if !release() || err != nil {
			t.Errorf("%s on the pinned connection: %v", what, err)
		}
	}
	for _, parent := range parents {
		node, _ := d.Tree().Node(d.Tree().NodeKindOf(parent))
		for _, folder := range node.Folders {
			pinned(folder.Kind, func(ctx context.Context) error {
				q, err := d.Querier(ctx, d.Tree().DatabaseOf(parent))
				if err != nil {
					return err
				}
				_, err = folder.List(ctx, q, []metadata.ScopePath{parent})
				return err
			})
		}
	}
	for _, ref := range refs {
		pinned(ref.Kind+" definition", func(ctx context.Context) error {
			_, err := d.InspectDefinition(ctx, ref)
			return err
		})
	}
	pinned("relationships", func(ctx context.Context) error {
		_, err := d.InspectRelationshipsInScope(ctx, refs[0].Scope)
		return err
	})
	pinned("objects", func(ctx context.Context) error {
		objects, err := d.InspectObjects(ctx, refs)
		if err == nil && len(objects) != len(refs) {
			err = fmt.Errorf("got %d objects, want %d", len(objects), len(refs))
		}
		return err
	})
}
