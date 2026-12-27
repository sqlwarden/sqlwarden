package catalog

import (
	"context"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
)

// ConnectionLabel identifies a listed connection without its configuration.
type ConnectionLabel = database.ConnectionLabel

// DelegatedPermissions lists the caller's grant and token overlap for discovery,
// not authorization. It propagates grant store errors.
func (s *Service) DelegatedPermissions(ctx context.Context, p access.Principal) ([]string, error) {
	return s.deps.Requirer.DelegatedPermissions(ctx, p)
}

// ListDelegatedConnections returns the connections that a delegated principal's
// grant selects and that its account can still list, across workspaces. The
// organization and the connections come from the grant. A principal without
// a grant or a shared listable permission gets ErrForbidden.
func (s *Service) ListDelegatedConnections(ctx context.Context, p access.Principal) ([]database.ConnectionLabel, error) {
	ctx = access.BeginOperation(ctx)
	p, err := s.deps.Requirer.DelegateMetadata(ctx, p)
	if err != nil {
		return nil, err
	}
	grant, ok := p.Grant()
	if !ok {
		return nil, ErrForbidden
	}
	if _, err := s.deps.Requirer.Org(ctx, p, grant.OrgID); err != nil {
		return nil, err
	}
	labels, err := s.deps.Workspaces.ListConnectionLabels(ctx, grant.OrgID, grant.ConnectionIDs)
	if err != nil {
		return nil, err
	}
	labels = access.FilterDiscovered(ctx, s.deps.Requirer, p, grant.OrgID, "org", "connection", access.ListableConnectionPermissions, labels, func(c database.ConnectionLabel) int64 { return c.ID })
	permissions := grant.PermissionsFor(p, time.Now())
	for i, c := range labels {
		labels[i].Operations = []string{}
		for _, permission := range permissions {
			if s.deps.Requirer.Can(ctx, p, grant.OrgID, "org", "connection", c.ID, permission) {
				labels[i].Operations = append(labels[i].Operations, permission)
			}
		}
	}
	return labels, nil
}
