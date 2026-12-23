package rbac

import (
	"context"
	"log/slog"
	"slices"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/revocation"
)

// revokeBindingSessions closes the database sessions the revoked binding may
// have allowed. Whether the subject keeps access through another binding is not
// evaluated: a database session it still may hold reconnects, one it may not is
// gone.
//
// Accounts and team members lose their sessions in the binding's scope: the
// organization for an organization binding, else the binding's workspace.
// Group subjects (organization or workspace members) can cover every account,
// so every session on the connections inside the binding's resource is closed
// instead.
func (s *Service) revokeBindingSessions(ctx context.Context, orgID, workspaceID int64, binding Binding) revocation.Status {
	if s.revoker == nil {
		return revocation.Status{}
	}
	targets, err := s.bindingSessionTargets(ctx, orgID, workspaceID, binding)
	if err != nil {
		s.logger.ErrorContext(ctx, "policy revocation sessions could not be resolved", slog.Int64("org_id", orgID), slog.Int64("binding_id", binding.ID), slog.Any("error", err))
		return revocation.Status{Pending: true}
	}
	return revocation.Revoke(ctx, s.revoker, s.logger, targets...)
}

// revokeRoleSessions closes the database sessions every binding of roleID may
// have allowed, after the role lost permissions.
func (s *Service) revokeRoleSessions(ctx context.Context, orgID, roleID int64) revocation.Status {
	if s.revoker == nil {
		return revocation.Status{}
	}
	ctx = context.WithoutCancel(ctx)
	bindings, err := s.store.ListRoleBindingsForRole(ctx, orgID, roleID)
	if err != nil {
		s.logger.ErrorContext(ctx, "role revocation sessions could not be resolved", slog.Int64("org_id", orgID), slog.Int64("role_id", roleID), slog.Any("error", err))
		return revocation.Status{Pending: true}
	}
	var targets []revocation.Target
	for _, binding := range bindings {
		workspaceID, err := s.bindingWorkspaceID(ctx, binding)
		if err == nil {
			var more []revocation.Target
			more, err = s.bindingSessionTargets(ctx, orgID, workspaceID, binding)
			targets = append(targets, more...)
		}
		if err != nil {
			s.logger.ErrorContext(ctx, "role revocation sessions could not be resolved", slog.Int64("org_id", orgID), slog.Int64("role_id", roleID), slog.Int64("binding_id", binding.ID), slog.Any("error", err))
			return revocation.Revoke(ctx, s.revoker, s.logger, targets...).Merge(revocation.Status{Pending: true})
		}
	}
	return revocation.Revoke(ctx, s.revoker, s.logger, targets...)
}

// bindingWorkspaceID returns the workspace that holds the binding's resource,
// or 0 for an organization binding. A resource that no longer exists has no
// database sessions left to close and also reports 0.
func (s *Service) bindingWorkspaceID(ctx context.Context, binding Binding) (int64, error) {
	switch binding.ResourceType {
	case "workspace":
		return binding.ResourceID, nil
	case "environment":
		env, _, err := s.store.GetEnvironment(ctx, binding.ResourceID)
		return env.WorkspaceID, err
	case "connection":
		conn, _, err := s.store.GetConnection(ctx, binding.ResourceID)
		return conn.WorkspaceID, err
	default:
		return 0, nil
	}
}

// losesPermissions reports whether replacing before with after removes any
// permission.
func losesPermissions(before, after []string) bool {
	for _, permission := range before {
		if !slices.Contains(after, permission) {
			return true
		}
	}
	return false
}

func (s *Service) bindingSessionTargets(ctx context.Context, orgID, workspaceID int64, binding Binding) ([]revocation.Target, error) {
	ctx = context.WithoutCancel(ctx)
	switch binding.SubjectType {
	case access.SubjectTypeAccount:
		return accountTargets(orgID, workspaceID, binding, []int64{binding.SubjectID}), nil
	case access.SubjectTypeTeam:
		members, err := s.store.ListTeamMemberAccountIDs(ctx, binding.SubjectID)
		if err != nil {
			return nil, err
		}
		return accountTargets(orgID, workspaceID, binding, members), nil
	default:
		connections, err := s.bindingConnectionIDs(ctx, orgID, workspaceID, binding)
		if err != nil {
			return nil, err
		}
		targets := make([]revocation.Target, 0, len(connections))
		for _, id := range connections {
			targets = append(targets, revocation.Connection(id))
		}
		return targets, nil
	}
}

func accountTargets(orgID, workspaceID int64, binding Binding, accountIDs []int64) []revocation.Target {
	targets := make([]revocation.Target, 0, len(accountIDs))
	for _, accountID := range accountIDs {
		if binding.ResourceType == "org" {
			targets = append(targets, revocation.OrgAccount(orgID, accountID))
		} else {
			targets = append(targets, revocation.WorkspaceAccount(workspaceID, accountID))
		}
	}
	return targets
}

func (s *Service) bindingConnectionIDs(ctx context.Context, orgID, workspaceID int64, binding Binding) ([]int64, error) {
	switch binding.ResourceType {
	case "org":
		connections, err := s.store.ListOrgConnections(ctx, orgID)
		if err != nil {
			return nil, err
		}
		ids := make([]int64, 0, len(connections))
		for _, conn := range connections {
			ids = append(ids, conn.ID)
		}
		return ids, nil
	case "connection":
		return []int64{binding.ResourceID}, nil
	case "environment":
		environmentID := binding.ResourceID
		return s.store.ListConnectionIDsInWorkspace(ctx, workspaceID, &environmentID)
	default:
		return s.store.ListConnectionIDsInWorkspace(ctx, workspaceID, nil)
	}
}
