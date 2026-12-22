package build

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/engine/metadata"
)

func TestObjectsByKind(t *testing.T) {
	var calls [][]metadata.ObjectRef
	echo := func(_ context.Context, _ *sql.DB, refs []metadata.ObjectRef) ([]metadata.Object, error) {
		calls = append(calls, refs)
		objects := make([]metadata.Object, 0, len(refs))
		for _, ref := range refs {
			objects = append(objects, metadata.Object{Ref: ref})
		}
		return objects, nil
	}
	trigger := metadata.ObjectRef{Kind: "trigger", Name: "tr"}
	view := metadata.ObjectRef{Kind: "view", Name: "v"}
	table := metadata.ObjectRef{Kind: "table", Name: "t"}
	unknown := metadata.ObjectRef{Kind: "galaxy", Name: "g"}
	refs := []metadata.ObjectRef{trigger, view, unknown, table}

	objects, err := ObjectsByKind(t.Context(), nil, refs, []KindLoader{
		{Kinds: []string{"table", "view"}, Load: echo},
		{Kinds: []string{"event"}, Load: echo},
		{Kinds: []string{"trigger"}, Load: echo},
	})
	assert.Nil(t, err)
	assert.Equal(t, len(calls), 2)
	assert.Equal(t, len(objects), 3)
	for i, want := range []metadata.ObjectRef{view, table, trigger} {
		assert.Equal(t, objects[i].Ref, want)
	}

	failure := errors.New("catalog unavailable")
	objects, err = ObjectsByKind(t.Context(), nil, refs, []KindLoader{
		{Kinds: []string{"table"}, Load: echo},
		{Kinds: []string{"trigger"}, Load: func(context.Context, *sql.DB, []metadata.ObjectRef) ([]metadata.Object, error) {
			return nil, failure
		}},
	})
	assert.True(t, errors.Is(err, failure))
	assert.Equal(t, len(objects), 0)
}
