package schema

import (
	"context"

	metadata "github.com/sqlwarden/internal/engine/metadata"
)

// Live is the caller's live session as the navigator sees it. The navigator
// never opens connections or holds driver handles; every read of the target
// goes through this interface. A nil Live means there is no live session.
type Live interface {
	LoadChildren(ctx context.Context, database string, folder metadata.Folder, parents []metadata.ScopePath) (map[metadata.ScopePath][]metadata.Child, error)
	InspectObjects(ctx context.Context, refs []metadata.ObjectRef) ([]metadata.Object, error)
	InspectRelationships(ctx context.Context, scope metadata.ScopePath) (*metadata.RelationshipGraph, error)
	CurrentScope(ctx context.Context) (metadata.ScopePath, error)
}

// SessionKeyed is implemented by a Live that can name whose session it is.
// The key must differ between sessions and between the accounts using them,
// because state memoized under it, such as the session's current scope, is
// served back only to the same key.
type SessionKeyed interface {
	SessionKey() string
}

// WithSessionKey names live's session as key. A nil live stays nil.
func WithSessionKey(live Live, key string) Live {
	if live == nil {
		return nil
	}
	return keyedLive{Live: live, key: key}
}

type keyedLive struct {
	Live
	key string
}

func (l keyedLive) SessionKey() string { return l.key }

// sessionKeyOf returns live's session key, or "" when it names none.
func sessionKeyOf(live Live) string {
	if keyed, ok := live.(SessionKeyed); ok {
		return keyed.SessionKey()
	}
	return ""
}
