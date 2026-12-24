package catalog

import (
	"context"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
)

// ListDelegatedConnections returns the connections that a delegated principal's
// grant selects and that its account can still list, across workspaces. The
// organization and the connections come from the grant. It needs
// access.OperationConnectionsRead, and a principal without a grant is
// ErrForbidden.
func (s *Service) ListDelegatedConnections(ctx context.Context, p access.Principal) ([]database.ConnectionLabel, error) {
	ctx = access.BeginOperation(ctx)
	p, err := s.deps.Requirer.Delegate(ctx, p, access.OperationConnectionsRead)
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
	return access.FilterDiscovered(ctx, s.deps.Requirer, p, grant.OrgID, "org", "connection", access.ListableConnectionPermissions, labels, func(c database.ConnectionLabel) int64 { return c.ID }), nil
}
