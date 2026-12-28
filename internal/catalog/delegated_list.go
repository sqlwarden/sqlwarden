package catalog

import (
	"context"
	"errors"
	"slices"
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
	p, grant, err := s.deps.Requirer.DelegateConnectionList(ctx, p)
	if err != nil {
		return nil, err
	}
	return s.delegatedLabels(ctx, p, grant)
}

// HasDelegatedConnectionOperation reports whether a visible connection allows
// any requested operation. It is for discovery only and records no denials.
func (s *Service) HasDelegatedConnectionOperation(ctx context.Context, p access.Principal, permissions []string) (bool, error) {
	ctx = access.BeginOperation(ctx)
	p, grant, err := s.deps.Requirer.DiscoverConnectionList(ctx, p)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	labels, err := s.delegatedLabels(ctx, p, grant)
	if err != nil {
		return false, err
	}
	for _, label := range labels {
		for _, permission := range permissions {
			if slices.Contains(label.Operations, permission) {
				return true, nil
			}
		}
	}
	return false, nil
}

func (s *Service) delegatedLabels(ctx context.Context, p access.Principal, grant access.Grant) ([]database.ConnectionLabel, error) {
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
