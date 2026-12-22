package catalog

import (
	"context"
	"errors"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/pagination"
)

// Environment is a workspace environment as the service returns it.
type Environment = database.Environment

// ListEnvironmentsInput selects a page of the environments the caller can
// discover in a workspace.
type ListEnvironmentsInput struct {
	OrgID       int64
	WorkspaceID int64
	Query       ListQuery
}

// ListEnvironments returns a page of the workspace's environments the
// principal can read.
func (s *Service) ListEnvironments(ctx context.Context, p access.Principal, in ListEnvironmentsInput) (pagination.Page[Environment], error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID
	q := in.Query

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, ""); err != nil {
		return pagination.Page[Environment]{}, err
	}
	envs, err := s.deps.Workspaces.ListAccessibleEnvironments(ctx, p.Subject.ID, orgID, workspaceID, s.deps.Requirer.DiscoveryScope(p))
	if err != nil {
		return pagination.Page[Environment]{}, err
	}
	envs = filterAndSort(envs, q, func(env Environment) (string, time.Time, int64) { return env.Name, env.CreatedAt, env.ID })
	return pagination.PaginateItems(envs, q.Page, q.PageSize), nil
}

// EnvironmentInput holds the editable fields of an environment.
type EnvironmentInput struct {
	Name        string
	Description string
}

// CreateEnvironmentInput describes a new environment of a workspace.
type CreateEnvironmentInput struct {
	OrgID       int64
	WorkspaceID int64
	EnvironmentInput
}

// CreateEnvironment creates an environment in the workspace.
func (s *Service) CreateEnvironment(ctx context.Context, p access.Principal, in CreateEnvironmentInput) (Environment, error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, access.PermEnvCreate); err != nil {
		return Environment{}, err
	}
	if in.Name == "" {
		return Environment{}, validationError("name", "Name is required.")
	}
	env, err := s.deps.Workspaces.InsertEnvironment(ctx, workspaceID, in.Name, in.Description)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return Environment{}, duplicateEnvironmentName()
		}
		return Environment{}, err
	}
	s.emitWorkspaceChange(ctx, p, orgID, workspaceID, ActionEnvironmentCreated, "environment", env.ID, nil)
	return env, nil
}

// GetEnvironmentInput names an environment and the hierarchy it was routed
// through.
type GetEnvironmentInput struct {
	OrgID         int64
	WorkspaceID   int64
	EnvironmentID int64
}

// GetEnvironment returns the workspace's environment when the principal can
// read it. An environment the principal cannot read is reported as
// ErrNotFound.
func (s *Service) GetEnvironment(ctx context.Context, p access.Principal, in GetEnvironmentInput) (Environment, error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID
	environmentID := in.EnvironmentID

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, ""); err != nil {
		return Environment{}, err
	}
	env, err := s.loadEnvironment(ctx, workspaceID, environmentID)
	if err != nil {
		return Environment{}, err
	}
	ok, err := s.environmentReadable(ctx, p, orgID, workspaceID, environmentID)
	if err != nil {
		return Environment{}, err
	}
	if !ok {
		return Environment{}, ErrNotFound
	}
	return env, nil
}

// environmentReadable reports whether GetEnvironment shows the environment to a
// principal that already entered the organization.
func (s *Service) environmentReadable(ctx context.Context, p access.Principal, orgID, workspaceID, environmentID int64) (bool, error) {
	return s.deps.Workspaces.HasAccessibleEnvironment(ctx, p.Subject.ID, orgID, workspaceID, environmentID, s.deps.Requirer.DiscoveryScope(p))
}

// UpdateEnvironmentInput mirrors the update request. The workspace is
// immutable; supplying it is a validation failure.
type UpdateEnvironmentInput struct {
	OrgID            int64
	ScopeWorkspaceID int64
	EnvironmentID    int64
	Name             string
	Description      string
	WorkspaceID      *int64
}

// UpdateEnvironment renames the environment, replaces its description, and
// returns it as saved. The environment is nil when the principal may update it
// but not read it.
func (s *Service) UpdateEnvironment(ctx context.Context, p access.Principal, in UpdateEnvironmentInput) (*Environment, error) {
	orgID := in.OrgID
	workspaceID := in.ScopeWorkspaceID
	environmentID := in.EnvironmentID

	if _, err := s.requireEnvironment(ctx, p, orgID, workspaceID, environmentID, access.PermEnvWrite); err != nil {
		return nil, err
	}
	fields := map[string]string{}
	if in.Name == "" {
		fields["name"] = "Name is required."
	}
	if in.WorkspaceID != nil {
		fields["workspace_id"] = "Workspace is immutable."
	}
	if len(fields) != 0 {
		return nil, &ValidationError{Fields: fields}
	}
	readable, err := s.environmentReadable(ctx, p, orgID, workspaceID, environmentID)
	if err != nil {
		return nil, err
	}
	updated, found, err := s.deps.Workspaces.UpdateEnvironment(ctx, environmentID, in.Name, in.Description)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return nil, duplicateEnvironmentName()
		}
		return nil, err
	}
	if !found {
		return nil, ErrNotFound
	}
	s.emitWorkspaceChange(ctx, p, orgID, workspaceID, ActionEnvironmentUpdated, "environment", environmentID, nil)
	if !readable {
		return nil, nil
	}
	return &updated, nil
}

// DeleteEnvironmentInput names an environment to delete. An environment with
// connections is refused with ErrEnvironmentHasConnections.
type DeleteEnvironmentInput struct {
	OrgID         int64
	WorkspaceID   int64
	EnvironmentID int64
}

// DeleteEnvironment deletes an environment that holds no connections and
// returns the number of connections whose cached ancestry it invalidated.
// An environment with connections is refused with
// ErrEnvironmentHasConnections.
func (s *Service) DeleteEnvironment(ctx context.Context, p access.Principal, in DeleteEnvironmentInput) (int, error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID
	environmentID := in.EnvironmentID

	if _, err := s.requireEnvironment(ctx, p, orgID, workspaceID, environmentID, access.PermEnvDelete); err != nil {
		return 0, err
	}
	// Connection ancestry rows through this environment go away with it, so
	// the ids are collected before the delete.
	connectionIDs, err := s.deps.Workspaces.ListConnectionIDsByEnvironment(ctx, environmentID)
	if err != nil {
		return 0, err
	}
	if err := s.deps.Workspaces.DeleteEnvironment(ctx, environmentID); err != nil {
		if errors.Is(err, database.ErrEnvironmentHasConnections) {
			return 0, ErrEnvironmentHasConnections
		}
		return 0, err
	}
	if s.deps.Ancestry != nil {
		s.deps.Ancestry.InvalidateAncestry("environment", environmentID)
		for _, id := range connectionIDs {
			s.deps.Ancestry.InvalidateAncestry("connection", id)
		}
	}
	s.emitWorkspaceChange(ctx, p, orgID, workspaceID, ActionEnvironmentDeleted, "environment", environmentID, nil)
	return len(connectionIDs), nil
}

// requireEnvironment resolves the workspace's environment and requires
// permission on it. An environment of another workspace is ErrNotFound.
func (s *Service) requireEnvironment(ctx context.Context, p access.Principal, orgID, workspaceID, environmentID int64, permission string) (Environment, error) {
	requirer := s.deps.Requirer
	ws, err := requirer.Workspace(ctx, p, orgID, workspaceID, "")
	if err != nil {
		return Environment{}, err
	}
	env, err := s.loadEnvironment(ctx, workspaceID, environmentID)
	if err != nil {
		return Environment{}, err
	}
	if err := requirer.Authorize(ctx, p, orgID, ws.OwnerType, "environment", env.ID, permission); err != nil {
		return Environment{}, err
	}
	return env, nil
}

func (s *Service) loadEnvironment(ctx context.Context, workspaceID, environmentID int64) (Environment, error) {
	env, found, err := s.deps.Store.GetEnvironment(ctx, environmentID)
	if err != nil {
		return Environment{}, err
	}
	if !found || env.WorkspaceID != workspaceID {
		return Environment{}, ErrNotFound
	}
	return env, nil
}

func duplicateEnvironmentName() error {
	return validationError("name", "An environment with this name already exists in this workspace.")
}
