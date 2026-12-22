package database

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/sqlwarden/internal/pagination"
)

// CountRoleBinding returns the number of accounts bound to roleID at the given resource.
func (db *DB) CountRoleBinding(ctx context.Context, orgID, roleID int64, resourceType string, resourceID int64) (int, error) {
	n, err := db.NewSelect().
		TableExpr("role_bindings").
		Where("org_id = ? AND role_id = ? AND resource_type = ? AND resource_id = ? AND subject_type = 'account'", orgID, roleID, resourceType, resourceID).
		Count(ctx)
	return n, err
}

// CountRoleBindings returns the number of bindings for roleID at the given resource across all subject types.
func (db *DB) CountRoleBindings(ctx context.Context, orgID, roleID int64, resourceType string, resourceID int64) (int, error) {
	n, err := db.NewSelect().
		TableExpr("role_bindings").
		Where("org_id = ? AND role_id = ? AND resource_type = ? AND resource_id = ?", orgID, roleID, resourceType, resourceID).
		Count(ctx)
	return n, err
}

// AccountHasRoleBinding returns true if the account is directly bound to roleID at the given resource.
func (db *DB) AccountHasRoleBinding(ctx context.Context, orgID, roleID, accountID int64, resourceType string, resourceID int64) (bool, error) {
	n, err := db.NewSelect().
		TableExpr("role_bindings").
		Where("org_id = ? AND role_id = ? AND subject_type = 'account' AND subject_id = ? AND resource_type = ? AND resource_id = ?",
			orgID, roleID, accountID, resourceType, resourceID).
		Count(ctx)
	return n > 0, err
}

// RoleBinding grants a role to a subject on a resource. A binding whose
// ExpiresAt has passed grants nothing but stays stored.
type RoleBinding struct {
	ID           int64      `bun:",pk,autoincrement" json:"id"`
	OrgID        int64      `bun:",notnull"          json:"org_id"`
	RoleID       int64      `bun:",notnull"          json:"role_id"`
	SubjectType  string     `bun:",notnull"          json:"subject_type"`
	SubjectID    int64      `bun:",notnull"          json:"subject_id"`
	ResourceType string     `bun:",notnull"          json:"resource_type"`
	ResourceID   int64      `bun:",notnull"          json:"resource_id"`
	ExpiresAt    *time.Time `bun:",nullzero"         json:"expires_at,omitempty"`
	CreatedBy    *int64     `bun:",nullzero"         json:"created_by,omitempty"`
	CreatedAt    time.Time  `bun:",notnull"          json:"created_at"`
}

// ListWorkspacePoliciesParams filters, sorts and pages the role bindings of a
// workspace. Zero values do not filter. Permission keeps the bindings whose
// role contains it.
type ListWorkspacePoliciesParams struct {
	OrgID        int64
	WorkspaceID  int64
	Search       string
	SubjectID    int64
	SubjectType  string
	Permission   string
	ResourceID   int64
	ResourceType string
	Sort         string
	Order        string
	Page         int
	PageSize     int
}

// ListOrgPoliciesParams filters, sorts and pages the organization level role
// bindings. Zero values do not filter. Permission keeps the bindings whose role
// contains it.
type ListOrgPoliciesParams struct {
	OrgID       int64
	Search      string
	SubjectID   int64
	SubjectType string
	Permission  string
	Sort        string
	Order       string
	Page        int
	PageSize    int
}

// WorkspacePolicyListItem is a role binding with the names of its subject,
// resource and role. It describes both organization and workspace bindings.
type WorkspacePolicyListItem struct {
	BindingKind  string    `json:"binding_kind"`
	BindingID    int64     `json:"binding_id"`
	SubjectID    int64     `json:"subject_id"`
	SubjectType  string    `json:"subject_type"`
	SubjectName  string    `json:"subject_name"`
	ResourceID   int64     `json:"resource_id"`
	ResourceType string    `json:"resource_type"`
	ResourceName string    `json:"resource_name"`
	RoleID       int64     `json:"role_id,omitempty"`
	RoleName     string    `json:"role_name,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type workspacePolicyListRow struct {
	item            WorkspacePolicyListItem
	rolePermissions []string
}

// GetRoleBinding returns the binding if it belongs to the organization, or
// false.
func (db *DB) GetRoleBinding(ctx context.Context, id, orgID int64) (RoleBinding, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var rb RoleBinding
	err := db.NewSelect().Model(&rb).Where("id = ? AND org_id = ?", id, orgID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return RoleBinding{}, false, nil
	}
	if err != nil {
		return RoleBinding{}, false, err
	}
	return rb, true, nil
}

// ListRoleBindingsForRole returns every binding of the role in the org.
func (db *DB) ListRoleBindingsForRole(ctx context.Context, orgID, roleID int64) ([]RoleBinding, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var rbs []RoleBinding
	if err := db.NewSelect().Model(&rbs).Where("org_id = ? AND role_id = ?", orgID, roleID).Scan(ctx); err != nil {
		return nil, err
	}
	return rbs, nil
}

func (db *DB) listOrgPolicies(ctx context.Context, orgID int64) ([]RoleBinding, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var rbs []RoleBinding
	if err := db.NewSelect().Model(&rbs).
		Where("org_id = ? AND resource_type = 'org' AND resource_id = ?", orgID, orgID).
		Scan(ctx); err != nil {
		return nil, err
	}
	return rbs, nil
}

// ListWorkspacePolicies returns all role bindings for resources owned
// by the workspace: the workspace itself, its environments, and its connections.
func (db *DB) listWorkspacePolicies(ctx context.Context, orgID, wsID int64) ([]RoleBinding, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	const where = `org_id = ? AND (
		(resource_type = 'workspace'   AND resource_id = ?) OR
		(resource_type = 'environment' AND resource_id IN (SELECT id FROM environments WHERE workspace_id = ?)) OR
		(resource_type = 'connection'  AND resource_id IN (SELECT id FROM connections  WHERE workspace_id = ?))
	)`

	var rbs []RoleBinding
	if err := db.NewSelect().Model(&rbs).Where(where, orgID, wsID, wsID, wsID).Scan(ctx); err != nil {
		return nil, err
	}
	return rbs, nil
}

// ListWorkspacePoliciesPage returns one page of the workspace's role bindings
// that match params.
func (db *DB) ListWorkspacePoliciesPage(ctx context.Context, params ListWorkspacePoliciesParams) (pagination.Page[WorkspacePolicyListItem], error) {
	params = normalizeWorkspacePolicyParams(params)

	roleBindings, err := db.listWorkspacePolicies(ctx, params.OrgID, params.WorkspaceID)
	if err != nil {
		return pagination.Page[WorkspacePolicyListItem]{}, err
	}

	rows, err := db.policyListItems(ctx, params.OrgID, roleBindings)
	if err != nil {
		return pagination.Page[WorkspacePolicyListItem]{}, err
	}

	filtered := make([]workspacePolicyListRow, 0, len(rows))
	search := strings.ToLower(strings.TrimSpace(params.Search))
	for _, row := range rows {
		if !row.matches(params, search) {
			continue
		}
		filtered = append(filtered, row)
	}

	sort.Slice(filtered, func(i, j int) bool {
		cmp := compareWorkspacePolicyItem(filtered[i].item, filtered[j].item, params.Sort)
		if params.Order == "asc" {
			return cmp < 0
		}
		return cmp > 0
	})

	total := len(filtered)
	start := (params.Page - 1) * params.PageSize
	if start > total {
		start = total
	}
	end := start + params.PageSize
	if end > total {
		end = total
	}

	items := make([]WorkspacePolicyListItem, 0, end-start)
	for _, row := range filtered[start:end] {
		items = append(items, row.item)
	}

	return pagination.Page[WorkspacePolicyListItem]{
		Items:    items,
		Page:     params.Page,
		PageSize: params.PageSize,
		Total:    total,
	}, nil
}

// matches applies the list filters. search is the trimmed, lowercase search
// text.
func (row workspacePolicyListRow) matches(params ListWorkspacePoliciesParams, search string) bool {
	item := row.item
	if params.SubjectID > 0 && item.SubjectID != params.SubjectID {
		return false
	}
	if params.SubjectType != "" && item.SubjectType != params.SubjectType {
		return false
	}
	if params.Permission != "" && !slices.Contains(row.rolePermissions, params.Permission) {
		return false
	}
	if params.ResourceID > 0 && item.ResourceID != params.ResourceID {
		return false
	}
	if params.ResourceType != "" && item.ResourceType != params.ResourceType {
		return false
	}
	if search != "" {
		haystack := strings.ToLower(strings.Join([]string{
			item.SubjectName,
			item.ResourceName,
			item.RoleName,
			strings.Join(row.rolePermissions, " "),
		}, " "))
		if !strings.Contains(haystack, search) {
			return false
		}
	}
	return true
}

// ListOrgPoliciesPage returns one page of the organization level role bindings
// that match params.
func (db *DB) ListOrgPoliciesPage(ctx context.Context, params ListOrgPoliciesParams) (pagination.Page[WorkspacePolicyListItem], error) {
	params = normalizeOrgPolicyParams(params)

	roleBindings, err := db.listOrgPolicies(ctx, params.OrgID)
	if err != nil {
		return pagination.Page[WorkspacePolicyListItem]{}, err
	}

	rows, err := db.policyListItems(ctx, params.OrgID, roleBindings)
	if err != nil {
		return pagination.Page[WorkspacePolicyListItem]{}, err
	}

	filtered := make([]workspacePolicyListRow, 0, len(rows))
	search := strings.ToLower(strings.TrimSpace(params.Search))
	for _, row := range rows {
		item := row.item
		if params.SubjectID > 0 && item.SubjectID != params.SubjectID {
			continue
		}
		if params.SubjectType != "" && item.SubjectType != params.SubjectType {
			continue
		}
		if params.Permission != "" {
			matched := false
			for _, permission := range row.rolePermissions {
				if permission == params.Permission {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if search != "" {
			haystack := strings.ToLower(strings.Join([]string{
				item.SubjectName,
				item.ResourceName,
				item.RoleName,
				strings.Join(row.rolePermissions, " "),
			}, " "))
			if !strings.Contains(haystack, search) {
				continue
			}
		}
		filtered = append(filtered, row)
	}

	sort.Slice(filtered, func(i, j int) bool {
		cmp := compareWorkspacePolicyItem(filtered[i].item, filtered[j].item, params.Sort)
		if params.Order == "asc" {
			return cmp < 0
		}
		return cmp > 0
	})

	total := len(filtered)
	start := (params.Page - 1) * params.PageSize
	if start > total {
		start = total
	}
	end := start + params.PageSize
	if end > total {
		end = total
	}

	items := make([]WorkspacePolicyListItem, 0, end-start)
	for _, row := range filtered[start:end] {
		items = append(items, row.item)
	}

	return pagination.Page[WorkspacePolicyListItem]{
		Items:    items,
		Page:     params.Page,
		PageSize: params.PageSize,
		Total:    total,
	}, nil
}

func (db *DB) policyListItems(ctx context.Context, orgID int64, roleBindings []RoleBinding) ([]workspacePolicyListRow, error) {
	items := make([]workspacePolicyListRow, 0, len(roleBindings))
	for _, rb := range roleBindings {
		item, rolePermissions, err := db.roleBindingListItem(ctx, orgID, rb)
		if err != nil {
			return nil, err
		}
		items = append(items, workspacePolicyListRow{item: item, rolePermissions: rolePermissions})
	}
	return items, nil
}

// GetPolicyBindingItem builds the list-item representation for a single role binding.
func (db *DB) GetPolicyBindingItem(ctx context.Context, orgID int64, binding RoleBinding) (WorkspacePolicyListItem, error) {
	item, _, err := db.roleBindingListItem(ctx, orgID, binding)
	return item, err
}

func (db *DB) roleBindingListItem(ctx context.Context, orgID int64, binding RoleBinding) (WorkspacePolicyListItem, []string, error) {
	item := WorkspacePolicyListItem{
		BindingKind:  "role",
		BindingID:    binding.ID,
		SubjectID:    binding.SubjectID,
		SubjectType:  binding.SubjectType,
		ResourceID:   binding.ResourceID,
		ResourceType: binding.ResourceType,
		RoleID:       binding.RoleID,
		CreatedAt:    binding.CreatedAt,
	}

	role, found, err := db.GetRole(ctx, binding.RoleID, orgID)
	if err != nil {
		return WorkspacePolicyListItem{}, nil, err
	}
	var rolePermissions []string
	if found {
		item.RoleName = role.Name
		rolePermissions = append(rolePermissions, role.Permissions...)
	}

	if err := db.populatePolicyNames(ctx, &item); err != nil {
		return WorkspacePolicyListItem{}, nil, err
	}
	return item, rolePermissions, nil
}

func (db *DB) populatePolicyNames(ctx context.Context, item *WorkspacePolicyListItem) error {
	switch item.SubjectType {
	case "account":
		account, found, err := db.GetAccount(ctx, item.SubjectID)
		if err != nil {
			return err
		}
		if found {
			item.SubjectName = account.Name
		}
	case "team":
		team, found, err := db.GetTeamByID(ctx, item.SubjectID)
		if err != nil {
			return err
		}
		if found {
			item.SubjectName = team.Name
		}
	case "org_members":
		item.SubjectName = "All organization members"
	case "workspace_members":
		item.SubjectName = "All workspace members"
	}

	switch item.ResourceType {
	case "org":
		org, found, err := db.GetOrg(ctx, item.ResourceID)
		if err != nil {
			return err
		}
		if found {
			item.ResourceName = org.Name
		}
	case "workspace":
		ws, found, err := db.GetWorkspace(ctx, item.ResourceID)
		if err != nil {
			return err
		}
		if found {
			item.ResourceName = ws.Name
		}
	case "environment":
		env, found, err := db.GetEnvironment(ctx, item.ResourceID)
		if err != nil {
			return err
		}
		if found {
			item.ResourceName = env.Name
		}
	case "connection":
		conn, found, err := db.GetConnection(ctx, item.ResourceID)
		if err != nil {
			return err
		}
		if found {
			item.ResourceName = conn.Name
		}
	}

	return nil
}

func normalizeOrgPolicyParams(params ListOrgPoliciesParams) ListOrgPoliciesParams {
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize < 1 {
		params.PageSize = 25
	}
	if params.Sort == "" {
		params.Sort = "created_at"
	}
	switch params.Sort {
	case "subject_name", "resource_name", "created_at":
	default:
		params.Sort = "created_at"
	}
	switch params.Order {
	case "asc", "desc":
	default:
		params.Order = "desc"
	}
	params.Search = strings.TrimSpace(params.Search)
	if params.SubjectID < 0 {
		params.SubjectID = 0
	}
	params.SubjectType = strings.TrimSpace(params.SubjectType)
	params.Permission = strings.TrimSpace(params.Permission)
	return params
}

func normalizeWorkspacePolicyParams(params ListWorkspacePoliciesParams) ListWorkspacePoliciesParams {
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize < 1 {
		params.PageSize = 25
	}
	if params.Sort == "" {
		params.Sort = "created_at"
	}
	switch params.Sort {
	case "subject_name", "resource_name", "created_at":
	default:
		params.Sort = "created_at"
	}
	switch params.Order {
	case "asc", "desc":
	default:
		params.Order = "desc"
	}
	params.Search = strings.TrimSpace(params.Search)
	if params.SubjectID < 0 {
		params.SubjectID = 0
	}
	params.SubjectType = strings.TrimSpace(params.SubjectType)
	params.Permission = strings.TrimSpace(params.Permission)
	if params.ResourceID < 0 {
		params.ResourceID = 0
	}
	params.ResourceType = strings.TrimSpace(params.ResourceType)
	return params
}

func compareWorkspacePolicyItem(left, right WorkspacePolicyListItem, sortBy string) int {
	switch sortBy {
	case "subject_name":
		if left.SubjectName != right.SubjectName {
			return strings.Compare(left.SubjectName, right.SubjectName)
		}
	case "resource_name":
		if left.ResourceName != right.ResourceName {
			return strings.Compare(left.ResourceName, right.ResourceName)
		}
	default:
		if !left.CreatedAt.Equal(right.CreatedAt) {
			if left.CreatedAt.Before(right.CreatedAt) {
				return -1
			}
			return 1
		}
	}
	if left.BindingID < right.BindingID {
		return -1
	}
	if left.BindingID > right.BindingID {
		return 1
	}
	return 0
}
