package build

import (
	"context"
	"database/sql"
	"slices"

	"github.com/sqlwarden/internal/engine/metadata"
)

// KindLoader loads the detail of every requested object of its kinds.
type KindLoader struct {
	Kinds []string
	Load  func(ctx context.Context, db *sql.DB, refs []metadata.ObjectRef) ([]metadata.Object, error)
}

// ObjectsByKind calls each loader once with the refs of its kinds and joins the
// results in loader order. It does not call a loader without refs, and it
// ignores a ref whose kind has no loader.
func ObjectsByKind(ctx context.Context, db *sql.DB, refs []metadata.ObjectRef, loaders []KindLoader) ([]metadata.Object, error) {
	var out []metadata.Object
	for _, loader := range loaders {
		var matching []metadata.ObjectRef
		for _, ref := range refs {
			if slices.Contains(loader.Kinds, ref.Kind) {
				matching = append(matching, ref)
			}
		}
		if len(matching) == 0 {
			continue
		}
		objects, err := loader.Load(ctx, db, matching)
		if err != nil {
			return nil, err
		}
		out = append(out, objects...)
	}
	return out, nil
}
