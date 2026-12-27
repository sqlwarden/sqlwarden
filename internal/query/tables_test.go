package query

import (
	"context"
	"errors"
	"testing"

	"github.com/sqlwarden/internal/engine/metadata"
)

func TestTableSearchBounds(t *testing.T) {
	tree := Tree{Nodes: map[string]metadata.Node{"schema": {Scope: true, Folders: []metadata.Folder{{Kind: "tables", Child: "table"}, {Kind: "views", Child: "view"}, {Kind: "users", Child: "user"}}}}}
	listing := Listing{Items: []metadata.Child{{Kind: "schema", Name: "public"}}}
	for range 3000 {
		listing.Items = append(listing.Items, metadata.Child{Kind: "table", Name: "Invoices"})
	}
	for _, tc := range []struct {
		name, reason string
		count        int
	}{{"invoice", "match_limit", 20}, {"absent", "entry_limit", 0}} {
		search := tableSearch{tree: tree, name: tc.name}
		if err := search.scan(t.Context(), listing); err != nil || len(search.Items) != tc.count || !search.Partial || search.Reason != tc.reason || search.visited > 3000 || len(search.cached) != 2 {
			t.Errorf("unexpected search bounds: %s", tc.reason)
		}
	}
	search := tableSearch{tree: tree}
	for range 1501 {
		search.enqueue("", tree.Nodes["schema"])
	}
	if len(search.cached) != 3000 || search.Reason != "folder_limit" || !search.Partial {
		t.Fatal("folder limit not enforced")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := search.scan(ctx, listing); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}
