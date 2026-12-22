package services

import (
	"context"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
)

// rbacStore adapts the metadata database and the enforcer's role and binding
// writes to the rbac service store.
type rbacStore struct {
	*database.DB
	enforcer *access.Enforcer
}

func (s rbacStore) CreateRole(ctx context.Context, orgID int64, workspaceID *int64, name, description, scopeType string, permissions []string) (int64, error) {
	return s.enforcer.CreateRole(ctx, orgID, workspaceID, name, description, scopeType, permissions)
}

func (s rbacStore) UpdateRole(ctx context.Context, roleID, orgID int64, name, description string, expected, permissions []string) error {
	return s.enforcer.UpdateRole(ctx, roleID, orgID, name, description, expected, permissions)
}

func (s rbacStore) DeleteRole(ctx context.Context, roleID, orgID int64) error {
	return s.enforcer.DeleteRole(ctx, roleID, orgID)
}

func (s rbacStore) GrantRole(ctx context.Context, g database.RoleGrant) (bool, error) {
	created, err := s.GrantRoleChecked(ctx, g)
	if err != nil {
		return false, err
	}
	if created {
		s.enforcer.InvalidateOrgPolicy(g.OrgID)
	}
	return created, nil
}

func (s rbacStore) UnbindRole(ctx context.Context, bindingID, orgID int64) error {
	if err := s.UnbindRoleKeepingOrgOwner(ctx, bindingID, orgID); err != nil {
		return err
	}
	s.enforcer.InvalidateOrgPolicy(orgID)
	return nil
}
