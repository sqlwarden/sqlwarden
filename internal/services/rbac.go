package services

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/uptrace/bun"
)

// rbacStore adapts the application database and the enforcer's role and binding
// writes to the rbac service store.
type rbacStore struct {
	*database.DB
	enforcer *access.Enforcer
}

// CreateRole creates the role and drops the cached policy of the organization.
func (s rbacStore) CreateRole(ctx context.Context, orgID int64, workspaceID *int64, name, description, scopeType string, permissions []string, actor database.AccessActor) (int64, error) {
	var roleID int64
	err := s.ChangeRolePermissions(ctx, orgID, actor, nil, permissions, func(ctx context.Context, tx bun.Tx) error {
		// The role name is unique in the organization.
		if err := s.LockOrgReference(ctx, tx, orgID); err != nil {
			return err
		}
		var err error
		roleID, err = s.enforcer.CreateRoleWithExecutor(ctx, tx, orgID, workspaceID, name, description, scopeType, permissions)
		return err
	})
	if err != nil {
		return 0, s.changeRefused(orgID, actor.AccountID, err)
	}
	s.enforcer.InvalidateOrgPolicy(orgID)
	return roleID, nil
}

// UpdateRole updates the role if it still has the expected permissions, and
// drops the cached policy of the organization.
func (s rbacStore) UpdateRole(ctx context.Context, roleID, orgID int64, name, description string, expected, permissions []string, actor database.AccessActor) error {
	err := s.ChangeRolePermissions(ctx, orgID, actor, expected, permissions, func(ctx context.Context, tx bun.Tx) error {
		return s.enforcer.UpdateRoleWithExecutor(ctx, tx, roleID, orgID, name, description, expected, permissions)
	})
	if err != nil {
		return s.changeRefused(orgID, actor.AccountID, err)
	}
	s.enforcer.InvalidateOrgPolicy(orgID)
	return nil
}

// changeRefused returns err. When the actor turned out not to hold an
// owner-level permission, it also drops the cached access that said otherwise.
func (s rbacStore) changeRefused(orgID, actorID int64, err error) error {
	var refusal *database.PrivilegedChangeError
	if errors.As(err, &refusal) {
		s.enforcer.InvalidateOrgPolicy(orgID)
		s.enforcer.InvalidatePrincipals(orgID, actorID)
	}
	return err
}

// DeleteRole deletes the role and drops the cached policy of the organization.
func (s rbacStore) DeleteRole(ctx context.Context, roleID, orgID int64) error {
	return s.enforcer.DeleteRole(ctx, roleID, orgID)
}

// GrantRole binds the role and reports whether the binding is new. A new
// binding drops the cached policy of the organization.
func (s rbacStore) GrantRole(ctx context.Context, g database.RoleGrant) (bool, error) {
	created, err := s.GrantRoleChecked(ctx, g)
	if err != nil {
		return false, s.changeRefused(g.OrgID, g.GrantedBy, err)
	}
	if created {
		s.enforcer.InvalidateOrgPolicy(g.OrgID)
	}
	return created, nil
}

// UnbindRole removes the binding unless it is the last owner's, and drops the
// cached policy of the organization.
func (s rbacStore) UnbindRole(ctx context.Context, bindingID, orgID int64, actor database.AccessActor) error {
	if err := s.UnbindRoleKeepingOrgOwner(ctx, bindingID, orgID, actor); err != nil {
		return s.changeRefused(orgID, actor.AccountID, err)
	}
	s.enforcer.InvalidateOrgPolicy(orgID)
	return nil
}
