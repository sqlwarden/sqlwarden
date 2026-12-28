package query

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/metadata"
)

// ErrBrowseInput means the path, folder or offset does not address a navigator page.
var ErrBrowseInput = errors.New("invalid schema browse request")

// BrowseInput addresses one folder or, without Folder, the static choices at Scope.
type BrowseInput struct {
	ConnectionID int64          `json:"connection_id"`
	Scope        []ScopeSegment `json:"scope,omitempty"`
	Folder       string         `json:"folder,omitempty"`
	Offset       int            `json:"offset,omitempty"`
}

// BrowsePage contains folder choices or exact child references in navigator order.
// NextOffset continues the same listing; a changed listing is not a snapshot.
type BrowsePage struct {
	Folders    []string    `json:"folders,omitempty"`
	Items      []ObjectRef `json:"items"`
	Partial    bool        `json:"partial"`
	Reason     string      `json:"reason,omitempty"`
	NextOffset int         `json:"next_offset,omitempty"`
}

const maxBrowseBytes = 64 << 10

// BrowseSchema authorizes one delegated schema request. Only a cache miss for
// the selected folder may open a short-lived agent session.
func (s *Service) BrowseSchema(ctx context.Context, p access.Principal, in BrowseInput) (BrowsePage, error) {
	start := time.Now()
	req, err := s.tableRequest(ctx, p, in.ConnectionID)
	if err != nil {
		return BrowsePage{}, err
	}
	ctx, cancel := context.WithDeadline(ctx, req.bounds.end(start))
	defer cancel()
	tree, ok := s.navigatorTree(req.conn.Driver)
	if !ok {
		return BrowsePage{}, ErrSchemaNavigatorUnsupported
	}
	kind := ""
	for _, segment := range in.Scope {
		if segment.Name == "" || strings.ContainsRune(segment.Name, 0) || len(tree.FoldersContaining(kind, segment.Kind)) == 0 {
			return BrowsePage{}, ErrBrowseInput
		}
		kind = segment.Kind
	}
	node, ok := tree.Node(kind)
	if !ok || in.Offset < 0 || in.Folder == "" && in.Offset != 0 {
		return BrowsePage{}, ErrBrowseInput
	}
	if in.Folder == "" {
		page := BrowsePage{Items: []ObjectRef{}}
		for _, f := range node.Folders {
			page.Folders = append(page.Folders, f.Kind)
		}
		return page, ctx.Err()
	}
	if _, ok := tree.Folder(kind, in.Folder); !ok {
		return BrowsePage{}, ErrBrowseInput
	}
	nav, err := s.navigatorConnection(ctx, req.conn)
	if err != nil {
		return BrowsePage{}, err
	}
	listing, err := s.schemaFolder(ctx, p, req, start, nav, tree, metadata.NewScopePath(in.Scope...), in.Folder, true)
	if err != nil {
		return BrowsePage{}, err
	}
	return browsePage(ctx, listing, in.Offset)
}

func browsePage(ctx context.Context, listing Listing, offset int) (BrowsePage, error) {
	page := BrowsePage{Items: []ObjectRef{}}
	// Reserve the envelope including the longest reason and a 64-bit offset.
	remaining := maxBrowseBytes - 128
	for i := offset; i < len(listing.Items); i++ {
		if err := ctx.Err(); err != nil {
			return BrowsePage{}, err
		}
		if len(page.Items) == maxLookupObjects {
			page.Partial, page.Reason, page.NextOffset = true, "item_limit", i
			break
		}
		child := listing.Items[i]
		ref := ObjectRef{Scope: listing.Parent, Kind: child.Kind, Name: child.Name}
		data, err := json.Marshal(ref)
		if err != nil {
			return BrowsePage{}, err
		}
		remaining -= len(data) + 1
		if remaining < 0 {
			page.Partial, page.Reason, page.NextOffset = true, "byte_limit", i
			if len(page.Items) == 0 {
				page.Reason, page.NextOffset = "item_too_large", 0
				if i+1 < len(listing.Items) {
					page.NextOffset = i + 1
				}
			}
			break
		}
		page.Items = append(page.Items, ref)
	}
	return page, ctx.Err()
}
