package catalog

import (
	"context"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/pagination"
	"github.com/sqlwarden/internal/revocation"
)

// Workspace is an organization workspace as the service returns it.
type Workspace = database.Workspace

// Audit actions of workspace, membership and environment management.
const (
	ActionWorkspaceCreated       = "workspace.created"
	ActionWorkspaceUpdated       = "workspace.updated"
	ActionWorkspaceDeleted       = "workspace.deleted"
	ActionWorkspaceMemberAdded   = "workspace.member_added"
	ActionWorkspaceMemberRemoved = "workspace.member_removed"
	ActionWorkspaceTeamAdded     = "workspace.team_added"
	ActionWorkspaceTeamRemoved   = "workspace.team_removed"
	ActionEnvironmentCreated     = "environment.created"
	ActionEnvironmentUpdated     = "environment.updated"
	ActionEnvironmentDeleted     = "environment.deleted"
)

// WorkspaceStore is the workspace, environment, and workspace membership
// metadata the service reads and writes.
type WorkspaceStore interface {
	// ListAccessibleWorkspaces returns the workspaces the account can discover
	// within scope, including those it sees only through a descendant.
	ListAccessibleWorkspaces(ctx context.Context, accountID, orgID int64, scope access.DiscoveryScope) ([]database.Workspace, error)
	// HasAccessibleWorkspace reports whether ListAccessibleWorkspaces would
	// include the workspace.
	HasAccessibleWorkspace(ctx context.Context, accountID, orgID, workspaceID int64, scope access.DiscoveryScope) (bool, error)
	// PopulateWorkspaceCounts fills in the environment and connection counts of
	// workspaces in place.
	PopulateWorkspaceCounts(ctx context.Context, workspaces []database.Workspace) error
	// CreateOwnedWorkspace inserts the workspace with its hierarchy rows and
	// default environment, and seeds its builtin roles with the creator bound
	// as administrator, in one transaction.
	CreateOwnedWorkspace(ctx context.Context, orgID, creatorAccountID int64, name, description string) (database.Workspace, error)
	// UpdateWorkspace replaces the name and description and returns the workspace
	// as saved, without counts, or false when it does not exist.
	UpdateWorkspace(ctx context.Context, id int64, name, description string) (database.Workspace, bool, error)
	// DeleteWorkspace deletes the workspace and everything in it.
	DeleteWorkspace(ctx context.Context, id int64) error

	// ListAccessibleEnvironments returns the workspace's environments the
	// account can discover within scope, including those it sees only through a
	// connection.
	ListAccessibleEnvironments(ctx context.Context, accountID, orgID, workspaceID int64, scope access.DiscoveryScope) ([]database.Environment, error)
	// HasAccessibleEnvironment reports whether ListAccessibleEnvironments would
	// include the environment.
	HasAccessibleEnvironment(ctx context.Context, accountID, orgID, workspaceID, environmentID int64, scope access.DiscoveryScope) (bool, error)
	// InsertEnvironment inserts the environment with its hierarchy rows.
	InsertEnvironment(ctx context.Context, workspaceID int64, name, description string) (database.Environment, error)
	// UpdateEnvironment replaces the name and description and returns the
	// environment as saved, or false when it does not exist.
	UpdateEnvironment(ctx context.Context, id int64, name, description string) (database.Environment, bool, error)
	// ListConnectionIDsByEnvironment returns the connections of the
	// environment, whose cached ancestry depends on it.
	ListConnectionIDsByEnvironment(ctx context.Context, environmentID int64) ([]int64, error)
	// ListConnectionIDsInWorkspace narrows to one environment when
	// environmentID is set.
	ListConnectionIDsInWorkspace(ctx context.Context, workspaceID int64, environmentID *int64) ([]int64, error)
	// ListAccessibleConnections returns the workspace's connections the account
	// can discover within scope.
	ListAccessibleConnections(ctx context.Context, accountID, orgID, workspaceID int64, scope access.DiscoveryScope) ([]database.Connection, error)
	// ListConnectionLabels returns the labels of the organization's connections
	// in ids. It checks no permission.
	ListConnectionLabels(ctx context.Context, orgID int64, ids []int64) ([]database.ConnectionLabel, error)
	// DeleteEnvironment refuses an environment that still holds connections
	// with database.ErrEnvironmentHasConnections.
	DeleteEnvironment(ctx context.Context, id int64) error

	// ListWorkspaceMembersPage returns a page of direct members.
	ListWorkspaceMembersPage(ctx context.Context, params database.ListWorkspaceMembersParams) (pagination.Page[database.WorkspaceMemberListItem], error)
	// ListWorkspaceEffectiveMembersPage returns a page of direct and team
	// members, one item per account.
	ListWorkspaceEffectiveMembersPage(ctx context.Context, orgID int64, params database.ListWorkspaceMembersParams) (pagination.Page[database.WorkspaceEffectiveMemberListItem], error)
	// AddOrgWorkspaceMember adds a direct member and reports whether it is new.
	// It returns database.ErrNotOrgMember when the account does not belong to
	// the organization.
	AddOrgWorkspaceMember(ctx context.Context, orgID, workspaceID, accountID int64, createdBy *int64) (bool, error)
	// RemoveWorkspaceMember removes a direct member and reports whether one
	// existed.
	RemoveWorkspaceMember(ctx context.Context, workspaceID, accountID int64) (bool, error)
	// ListWorkspaceTeamsPage returns a page of the workspace's teams.
	ListWorkspaceTeamsPage(ctx context.Context, params database.ListWorkspaceTeamsParams) (pagination.Page[database.WorkspaceTeamListItem], error)
	// GetTeamByID returns a team of any organization, or false when it does not
	// exist.
	GetTeamByID(ctx context.Context, id int64) (database.Team, bool, error)
	// AddWorkspaceTeam adds the team and reports whether it is new.
	AddWorkspaceTeam(ctx context.Context, workspaceID, teamID int64, createdBy *int64) (bool, error)
	// RemoveWorkspaceTeam removes the team and reports whether it was attached.
	RemoveWorkspaceTeam(ctx context.Context, workspaceID, teamID int64) (bool, error)
	// ListWorkspaceTeamMemberAccountIDs returns the accounts in the team, whose
	// access changes with the workspace grant.
	ListWorkspaceTeamMemberAccountIDs(ctx context.Context, workspaceID, teamID int64) ([]int64, error)
}

// ListQuery filters, sorts, and pages a workspace or environment list. Sort
// is "name" or "created_at"; Order is "asc" or "desc".
type ListQuery struct {
	Search   string
	Name     string
	Sort     string
	Order    string
	Page     int
	PageSize int
}

// ListWorkspacesInput selects a page of the workspaces the caller can discover
// in an organization.
type ListWorkspacesInput struct {
	OrgID int64
	Query ListQuery
}

// ListWorkspaces returns a page of the organization's workspaces the
// principal can read, with their environment and connection counts.
func (s *Service) ListWorkspaces(ctx context.Context, p access.Principal, in ListWorkspacesInput) (pagination.Page[Workspace], error) {
	orgID := in.OrgID
	q := in.Query

	if _, err := s.deps.Requirer.Org(ctx, p, orgID); err != nil {
		return pagination.Page[Workspace]{}, err
	}
	workspaces, err := s.deps.Workspaces.ListAccessibleWorkspaces(ctx, p.Subject.ID, orgID, s.deps.Requirer.DiscoveryScope(p))
	if err != nil {
		return pagination.Page[Workspace]{}, err
	}
	workspaces = filterAndSort(workspaces, q, func(ws Workspace) (string, time.Time, int64) { return ws.Name, ws.CreatedAt, ws.ID })
	page := pagination.PaginateItems(workspaces, q.Page, q.PageSize)
	if err := s.deps.Workspaces.PopulateWorkspaceCounts(ctx, page.Items); err != nil {
		return pagination.Page[Workspace]{}, err
	}
	return page, nil
}

// CreateWorkspaceInput describes a new workspace of an organization.
type CreateWorkspaceInput struct {
	OrgID       int64
	Name        string
	Description string
}

// CreateWorkspace creates an organization workspace and makes the calling
// account its administrator.
func (s *Service) CreateWorkspace(ctx context.Context, p access.Principal, in CreateWorkspaceInput) (Workspace, error) {
	orgID := in.OrgID

	if _, err := s.deps.Requirer.OrgPermission(ctx, p, orgID, access.PermWsCreate); err != nil {
		return Workspace{}, err
	}
	if in.Name == "" {
		return Workspace{}, validationError("name", "Name is required.")
	}
	ws, err := s.deps.Workspaces.CreateOwnedWorkspace(ctx, orgID, p.Subject.ID, in.Name, in.Description)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return Workspace{}, validationError("name", "A workspace with this name already exists in this organization.")
		}
		return Workspace{}, err
	}
	if s.deps.Cache != nil {
		s.deps.Cache.InvalidateOrgPolicy(orgID)
		s.deps.Cache.InvalidatePrincipals(orgID, p.Subject.ID)
	}
	s.emitWorkspaceEvent(ctx, p, orgID, ActionWorkspaceCreated, ws.ID)

	workspaces := []Workspace{ws}
	if err := s.deps.Workspaces.PopulateWorkspaceCounts(ctx, workspaces); err != nil {
		return Workspace{}, err
	}
	return workspaces[0], nil
}

// GetWorkspaceInput names a workspace of an organization.
type GetWorkspaceInput struct {
	OrgID       int64
	WorkspaceID int64
}

// GetWorkspace returns the workspace when the principal can read it. A
// workspace the principal cannot read is reported as ErrNotFound.
func (s *Service) GetWorkspace(ctx context.Context, p access.Principal, in GetWorkspaceInput) (Workspace, error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, ""); err != nil {
		return Workspace{}, err
	}
	ok, err := s.workspaceReadable(ctx, p, orgID, workspaceID)
	if err != nil {
		return Workspace{}, err
	}
	if !ok {
		return Workspace{}, ErrNotFound
	}
	ws, found, err := s.deps.Store.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return Workspace{}, err
	}
	if !found {
		return Workspace{}, ErrNotFound
	}
	workspaces := []Workspace{ws}
	if err := s.deps.Workspaces.PopulateWorkspaceCounts(ctx, workspaces); err != nil {
		return Workspace{}, err
	}
	return workspaces[0], nil
}

// workspaceReadable reports whether GetWorkspace shows the workspace to a
// principal that already entered the organization.
func (s *Service) workspaceReadable(ctx context.Context, p access.Principal, orgID, workspaceID int64) (bool, error) {
	return s.deps.Workspaces.HasAccessibleWorkspace(ctx, p.Subject.ID, orgID, workspaceID, s.deps.Requirer.DiscoveryScope(p))
}

// UpdateWorkspaceInput mirrors the update request. The organization and
// owner are immutable; supplying any of them is a validation failure.
type UpdateWorkspaceInput struct {
	ScopeOrgID  int64
	WorkspaceID int64
	Name        string
	Description string
	OrgID       *int64
	OwnerType   *string
	OwnerID     *int64
}

// UpdateWorkspace renames the workspace, replaces its description, and returns
// it as saved. The workspace is nil when the principal may update it but not
// read it.
func (s *Service) UpdateWorkspace(ctx context.Context, p access.Principal, in UpdateWorkspaceInput) (*Workspace, error) {
	orgID := in.ScopeOrgID
	workspaceID := in.WorkspaceID

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, access.PermWsWrite); err != nil {
		return nil, err
	}
	fields := map[string]string{}
	if in.Name == "" {
		fields["name"] = "Name is required."
	}
	if in.OrgID != nil {
		fields["org_id"] = "Organization is immutable."
	}
	if in.OwnerType != nil {
		fields["owner_type"] = "Owner type is immutable."
	}
	if in.OwnerID != nil {
		fields["owner_id"] = "Owner is immutable."
	}
	if len(fields) != 0 {
		return nil, &ValidationError{Fields: fields}
	}
	readable, err := s.workspaceReadable(ctx, p, orgID, workspaceID)
	if err != nil {
		return nil, err
	}
	updated, found, err := s.deps.Workspaces.UpdateWorkspace(ctx, workspaceID, in.Name, in.Description)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNotFound
	}
	s.emitWorkspaceEvent(ctx, p, orgID, ActionWorkspaceUpdated, workspaceID)
	if !readable {
		return nil, nil
	}
	workspaces := []Workspace{updated}
	if err := s.deps.Workspaces.PopulateWorkspaceCounts(ctx, workspaces); err != nil {
		return nil, err
	}
	return &workspaces[0], nil
}

// DeleteWorkspaceInput names a workspace to delete with everything in it.
type DeleteWorkspaceInput struct {
	OrgID       int64
	WorkspaceID int64
}

// DeleteWorkspace deletes the workspace and everything it owns, and closes
// every database session on its connections. The returned status reports that
// revocation.
func (s *Service) DeleteWorkspace(ctx context.Context, p access.Principal, in DeleteWorkspaceInput) (revocation.Status, error) {
	orgID := in.OrgID
	workspaceID := in.WorkspaceID

	if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, workspaceID, access.PermWsDelete); err != nil {
		return revocation.Status{}, err
	}
	connections, err := s.deps.Workspaces.ListConnectionIDsInWorkspace(ctx, workspaceID, nil)
	if err != nil {
		return revocation.Status{}, err
	}
	if err := s.deps.Workspaces.DeleteWorkspace(ctx, workspaceID); err != nil {
		return revocation.Status{}, err
	}
	if s.deps.Ancestry != nil {
		s.deps.Ancestry.InvalidateAncestry("workspace", workspaceID)
	}
	targets := make([]revocation.Target, 0, len(connections))
	for _, id := range connections {
		targets = append(targets, revocation.Connection(id))
	}
	status := revocation.Revoke(ctx, s.deps.Revoker, s.deps.Logger, targets...)
	s.emitWorkspaceEvent(ctx, p, orgID, ActionWorkspaceDeleted, workspaceID)
	return status, nil
}

// emitWorkspaceEvent records a success event on a best-effort basis; a failed
// audit write must not undo or fail a change that already committed.
func (s *Service) emitWorkspaceEvent(ctx context.Context, p access.Principal, orgID int64, action string, workspaceID int64) {
	s.emitCatalogEvent(ctx, p, orgID, action, "workspace", workspaceID, nil)
}

// emitWorkspaceChange records a change inside the workspace, such as a
// membership or environment change, with the workspace id in its metadata.
func (s *Service) emitWorkspaceChange(ctx context.Context, p access.Principal, orgID, workspaceID int64, action, resource string, resourceID int64, metadata map[string]string) {
	meta := map[string]string{"workspace_id": strconv.FormatInt(workspaceID, 10)}
	for k, v := range metadata {
		meta[k] = v
	}
	s.emitCatalogEvent(ctx, p, orgID, action, resource, resourceID, meta)
}

func (s *Service) emitCatalogEvent(ctx context.Context, p access.Principal, orgID int64, action, resource string, resourceID int64, metadata map[string]string) {
	if s.deps.Audit == nil {
		return
	}
	err := audit.Emit(ctx, s.deps.Audit, audit.Event{
		OrgID:      &orgID,
		Actor:      audit.ActorFromPrincipal(p),
		Action:     action,
		Resource:   resource,
		ResourceID: strconv.FormatInt(resourceID, 10),
		Outcome:    audit.OutcomeSuccess,
		Metadata:   audit.WithRequestMetadata(p, metadata),
	})
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "catalog audit failed", slog.String("action", action), slog.Int64("org_id", orgID), slog.String("resource", resource), slog.Int64("resource_id", resourceID), slog.Any("error", err))
	}
}

// filterAndSort keeps the items whose name contains q.Search (case
// insensitive) and equals q.Name, then orders them by name or creation time
// with the id as tiebreaker.
func filterAndSort[T any](items []T, q ListQuery, key func(T) (string, time.Time, int64)) []T {
	search := strings.ToLower(strings.TrimSpace(q.Search))
	name := strings.TrimSpace(q.Name)
	filtered := make([]T, 0, len(items))
	for _, item := range items {
		itemName, _, _ := key(item)
		if search != "" && !strings.Contains(strings.ToLower(itemName), search) {
			continue
		}
		if name != "" && itemName != name {
			continue
		}
		filtered = append(filtered, item)
	}
	sort.Slice(filtered, func(i, j int) bool {
		cmp := compareListItems(q.Sort, filtered[i], filtered[j], key)
		if q.Order == "desc" {
			return cmp > 0
		}
		return cmp < 0
	})
	return filtered
}

func compareListItems[T any](sortBy string, left, right T, key func(T) (string, time.Time, int64)) int {
	leftName, leftCreated, leftID := key(left)
	rightName, rightCreated, rightID := key(right)
	switch sortBy {
	case "name":
		if leftName != rightName {
			return strings.Compare(leftName, rightName)
		}
	default:
		if !leftCreated.Equal(rightCreated) {
			if leftCreated.Before(rightCreated) {
				return -1
			}
			return 1
		}
	}
	switch {
	case leftID < rightID:
		return -1
	case leftID > rightID:
		return 1
	default:
		return 0
	}
}
