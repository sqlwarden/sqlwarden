package query

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/engine/metadata"
)

func TestBrowseSchemaValidatesBeforeOpening(t *testing.T) {
	schemaLookupTest(t, func(t *testing.T, h *delegatedHarness) {
		ctx, p := t.Context(), delegatedPrincipal("g", "c")
		r := &countedSchemaRuntime{Runtime: h.runtime}
		h.svc.deps.Runtime = r
		in := BrowseInput{ConnectionID: testConn}
		root, err := h.svc.BrowseSchema(ctx, p, in)
		if err != nil || !slices.Equal(root.Folders, []string{"databases"}) {
			t.Fatalf("root=%+v, %v", root, err)
		}
		db := ScopeSegment{Kind: "database", Name: "main"}
		for _, bad := range []BrowseInput{
			{Folder: "tables"}, {Offset: 1}, {Folder: "databases", Offset: -1},
			{Scope: []ScopeSegment{db}, Folder: "databases"},
			{Scope: []ScopeSegment{db, db}},
			{Scope: []ScopeSegment{{Kind: "schema", Name: "main"}, db}},
			{Scope: []ScopeSegment{{Kind: "database"}}},
			{Scope: []ScopeSegment{{Kind: "database", Name: "main\x00"}}},
		} {
			bad.ConnectionID = testConn
			if _, err := h.svc.BrowseSchema(ctx, p, bad); !errors.Is(err, ErrBrowseInput) {
				t.Errorf("%+v: %v", bad, err)
			}
		}
		if r.opens != 0 {
			t.Fatalf("opened %d sessions for grammar or invalid calls", r.opens)
		}
		in.Folder = "databases"
		for range 2 {
			page, err := h.svc.BrowseSchema(ctx, p, in)
			if err != nil || len(page.Items) != 1 || page.Items[0].Name != "main" {
				t.Fatalf("page=%+v, %v", page, err)
			}
		}
		h.svc.deps.Engines = fakeEngines{}
		if _, err := h.svc.BrowseSchema(ctx, p, in); !errors.Is(err, ErrSchemaNavigatorUnsupported) {
			t.Fatalf("unsupported: %v", err)
		}
		if r.opens != 1 || h.target.lookups != 1 || h.target.closes != 1 {
			t.Fatalf("opens=%d lookups=%d closes=%d", r.opens, h.target.lookups, h.target.closes)
		}
	})
}

func TestBrowsePageByteLimit(t *testing.T) {
	scope := metadata.NewScopePath(ScopeSegment{Kind: "database", Name: "A / = %"})
	long := strings.Repeat("<", 6000)
	listing := Listing{Parent: scope, Items: []metadata.Child{{Kind: "table", Name: long}, {Kind: "view", Name: long}, {Kind: "table", Name: long + long}, {Kind: "view", Name: "Last"}}}
	for _, tc := range []struct {
		offset, next int
		reason       string
		names        []string
	}{
		{0, 1, "byte_limit", []string{long}}, {1, 2, "byte_limit", []string{long}}, {2, 3, "item_too_large", nil}, {3, 0, "", []string{"Last"}}, {4, 0, "", nil},
	} {
		page, err := browsePage(t.Context(), listing, tc.offset)
		if err != nil || page.NextOffset != tc.next || page.Reason != tc.reason || page.Partial != (tc.reason != "") || len(page.Items) != len(tc.names) {
			t.Fatalf("offset=%d reason=%s next=%d items=%d err=%v", tc.offset, page.Reason, page.NextOffset, len(page.Items), err)
		}
		data, err := json.Marshal(page)
		if err != nil || len(data) > maxBrowseBytes {
			t.Fatalf("page bytes=%d err=%v", len(data), err)
		}
		for i, name := range tc.names {
			if page.Items[i].Scope != scope || page.Items[i].Name != name {
				t.Fatal("changed reference")
			}
		}
	}
}
