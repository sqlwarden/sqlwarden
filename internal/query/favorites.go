package query

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
)

// FavoriteInput holds the fields of a favorite. A nil ConnectionID saves it
// without a connection.
type FavoriteInput struct {
	Name         string
	SQL          string
	ConnectionID *int64
}

func validateFavorite(name, sql string) error {
	fields := map[string]string{}
	if name == "" {
		fields["name"] = "Name is required."
	}
	if sql == "" {
		fields["sql_text"] = "SQL text is required."
	}
	if len(fields) != 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

func (s *Service) validateFavoriteConnection(ctx context.Context, p access.Principal, orgID, wsID int64, connectionID *int64) error {
	if connectionID == nil {
		return nil
	}
	_, _, err := s.deps.Requirer.ResolveConnection(ctx, p, access.ConnRef{OrgID: orgID, WorkspaceID: wsID, ConnectionID: *connectionID})
	if errors.Is(err, access.ErrNotFound) {
		return &ValidationError{Fields: map[string]string{"connection_id": "Connection was not found in this workspace."}}
	}
	return err
}

func (s *Service) requireBackendFavorites(ctx context.Context, ws access.Workspace) error {
	policy, err := s.deps.Settings.ForWorkspace(ctx, ws)
	if err != nil {
		return err
	}
	if policy.FavoritesMode != modeBackend {
		return &DisabledError{Message: messageFavoritesDisabled}
	}
	return nil
}

// ListFavoritesInput asks for the caller's favorites in a workspace. A
// non-empty Search matches part of the name or SQL.
type ListFavoritesInput struct {
	OrgID       int64
	WorkspaceID int64
	Search      string
}

// ListFavorites returns the caller's own favorites by name.
func (s *Service) ListFavorites(ctx context.Context, p access.Principal, in ListFavoritesInput) ([]database.QueryFavorite, error) {
	orgID := in.OrgID
	wsID := in.WorkspaceID
	search := in.Search

	ws, err := s.deps.Requirer.WorkspaceMember(ctx, p, orgID, wsID)
	if err != nil {
		return nil, err
	}
	return s.deps.Store.ListQueryFavorites(ctx, ws.ID, s.accountID(p), search)
}

// CreateFavoriteInput describes a favorite to save in a workspace.
type CreateFavoriteInput struct {
	OrgID       int64
	WorkspaceID int64
	FavoriteInput
}

// CreateFavorite saves a favorite for the caller. It returns a DisabledError
// when settings do not store favorites on the server.
func (s *Service) CreateFavorite(ctx context.Context, p access.Principal, in CreateFavoriteInput) (database.QueryFavorite, error) {
	orgID := in.OrgID
	wsID := in.WorkspaceID

	ws, err := s.deps.Requirer.WorkspaceMember(ctx, p, orgID, wsID)
	if err != nil {
		return database.QueryFavorite{}, err
	}
	if err := validateFavorite(in.Name, in.SQL); err != nil {
		return database.QueryFavorite{}, err
	}
	if err := s.validateFavoriteConnection(ctx, p, orgID, ws.ID, in.ConnectionID); err != nil {
		return database.QueryFavorite{}, err
	}
	if err := s.requireBackendFavorites(ctx, ws); err != nil {
		return database.QueryFavorite{}, err
	}
	return s.deps.Store.CreateQueryFavorite(ctx, database.QueryFavorite{
		WorkspaceID:  ws.ID,
		AccountID:    s.accountID(p),
		ConnectionID: in.ConnectionID,
		Name:         in.Name,
		SQL:          in.SQL,
	})
}

// UpdateFavoriteInput renames or rewrites a favorite. The connection a
// favorite was saved against is fixed at creation.
type UpdateFavoriteInput struct {
	OrgID       int64
	WorkspaceID int64
	ID          int64
	Name        string
	SQL         string
}

// UpdateFavorite changes one of the principal's own favorites. Another user's
// favorite is reported as ErrNotFound.
func (s *Service) UpdateFavorite(ctx context.Context, p access.Principal, in UpdateFavoriteInput) (database.QueryFavorite, error) {
	orgID := in.OrgID
	wsID := in.WorkspaceID
	id := in.ID

	ws, err := s.deps.Requirer.WorkspaceMember(ctx, p, orgID, wsID)
	if err != nil {
		return database.QueryFavorite{}, err
	}
	if err := validateFavorite(in.Name, in.SQL); err != nil {
		return database.QueryFavorite{}, err
	}
	if err := s.requireBackendFavorites(ctx, ws); err != nil {
		return database.QueryFavorite{}, err
	}
	updated, found, err := s.deps.Store.UpdateQueryFavorite(ctx, id, ws.ID, s.accountID(p), in.Name, in.SQL)
	if err != nil {
		return database.QueryFavorite{}, err
	}
	if !found {
		return database.QueryFavorite{}, ErrNotFound
	}
	return updated, nil
}

// DeleteFavoriteInput names a favorite of the caller.
type DeleteFavoriteInput struct {
	OrgID       int64
	WorkspaceID int64
	ID          int64
}

// DeleteFavorite deletes a favorite of the caller, or returns ErrNotFound for
// any other.
func (s *Service) DeleteFavorite(ctx context.Context, p access.Principal, in DeleteFavoriteInput) error {
	orgID := in.OrgID
	wsID := in.WorkspaceID
	id := in.ID

	ws, err := s.deps.Requirer.WorkspaceMember(ctx, p, orgID, wsID)
	if err != nil {
		return err
	}
	found, err := s.deps.Store.DeleteQueryFavorite(ctx, id, ws.ID, s.accountID(p))
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	return nil
}
