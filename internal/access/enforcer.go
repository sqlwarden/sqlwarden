package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"time"

	"github.com/sqlwarden/internal/platform/invalidate"
	"github.com/uptrace/bun"
)

const ownerTypeOrg = "org"

// Enforcer evaluates permissions using domain tables (no Casbin).
type Enforcer struct {
	db    *bun.DB
	cache AuthorizationCache
	now   func() time.Time
}

// PolicyEvaluator is the read-only authorization contract exposed to edition
// decorators and application services. Role management remains on Enforcer.
type PolicyEvaluator interface {
	// Can reports whether an account holds a permission on a resource. The
	// arguments are the account id, organization id, owner type, resource type,
	// resource id and permission. A failed lookup denies.
	Can(context.Context, int64, int64, string, string, int64, string) bool
	// EffectivePermissions returns every permission an account holds on a
	// resource. The arguments are those of Can without the permission.
	EffectivePermissions(context.Context, int64, int64, string, string, int64) ([]string, error)
	// Prefetch loads what later Can calls need for many resources of one type,
	// so checking a list does not look up each resource. The arguments are those
	// of Can with a list of resource ids and no permission. The facts live in the
	// operation of the context, and without one Prefetch has no effect.
	//
	// It decides nothing: callers still ask Can about every resource, so a
	// decorator that forwards Prefetch without adding to it, or does not forward
	// it, can make a list slower but cannot be skipped. A failed Prefetch leaves
	// the lookups to Can.
	Prefetch(context.Context, int64, int64, string, string, []int64) error
}

// Option configures an Enforcer built by New.
type Option func(*options)

type options struct {
	memoryCache bool
	invalidator invalidate.Invalidator
	logger      *slog.Logger
}

// WithMemoryCache keeps organization access rules, matching subjects and
// ancestry in a process-local TTL cache. Without it every check reads the application
// database, so a committed access change applies to the next check in every
// process.
func WithMemoryCache() Option {
	return func(o *options) { o.memoryCache = true }
}

// WithInvalidator connects the memory cache to inv on
// invalidate.TopicAuthz: local invalidations are published and published
// invalidations are applied. Without it the memory cache is process-local.
func WithInvalidator(inv invalidate.Invalidator) Option {
	return func(o *options) { o.invalidator = inv }
}

// WithLogger sets the logger for cache invalidation failures. Without it,
// they are not logged.
func WithLogger(logger *slog.Logger) Option {
	return func(o *options) { o.logger = logger }
}

// New creates an Enforcer backed by the given database.
func New(db *bun.DB, opts ...Option) (*Enforcer, error) {
	if db == nil {
		return nil, errors.New("access: database is required")
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	var cache AuthorizationCache = uncachedAuthorization{}
	if o.memoryCache {
		cache = newMemoryAuthorizationCache(o.invalidator, o.logger, time.Now)
	}
	return &Enforcer{db: db, cache: cache, now: time.Now}, nil
}

// Can returns true if accountID holds permission on the given resource within
// orgID. Only org-owned resources carry role bindings, so a resource with any
// other owner type grants nothing.
func (e *Enforcer) Can(ctx context.Context,
	accountID, orgID int64,
	ownerType, resourceType string, resourceID int64,
	permission string,
) bool {
	if ownerType != ownerTypeOrg {
		return false
	}

	principals, err := e.principalsFor(ctx, orgID, accountID)
	if err != nil {
		return false
	}

	ancestors, err := e.ancestryFor(ctx, ownerType, resourceType, resourceID, orgID)
	if err != nil {
		return false
	}

	policy, err := e.orgPolicy(ctx, orgID)
	if err != nil {
		return false
	}

	return e.checkPolicy(policy, accountID, principals, ancestors, permission)
}

// EffectivePermissions returns the sorted set of permissions accountID has for the
// target resource. It evaluates all bindings on the target and its ancestors once,
// then filters permissions to those applicable to the target resource type.
func (e *Enforcer) EffectivePermissions(ctx context.Context,
	accountID, orgID int64,
	ownerType, resourceType string, resourceID int64,
) ([]string, error) {
	if ownerType != ownerTypeOrg {
		return []string{}, nil
	}

	principals, err := e.principalsFor(ctx, orgID, accountID)
	if err != nil {
		return nil, err
	}

	ancestors, err := e.ancestryFor(ctx, ownerType, resourceType, resourceID, orgID)
	if err != nil {
		return nil, err
	}

	policy, err := e.orgPolicy(ctx, orgID)
	if err != nil {
		return nil, err
	}

	permissions := e.effectivePolicyPermissions(policy, accountID, principals, ancestors, resourceType)
	sort.Strings(permissions)
	return permissions, nil
}

// prefetchBatch bounds the resource ids of one ancestry query.
const prefetchBatch = 1000

// Prefetch implements [PolicyEvaluator]. It loads the account's memberships, the
// organization access rules and the ancestry of the resources that the operation does
// not hold yet.
func (e *Enforcer) Prefetch(ctx context.Context,
	accountID, orgID int64,
	ownerType, resourceType string, resourceIDs []int64,
) error {
	op := operationFrom(ctx)
	if op == nil || ownerType != ownerTypeOrg || len(resourceIDs) == 0 {
		return nil
	}
	if _, err := e.principalsFor(ctx, orgID, accountID); err != nil {
		return err
	}
	if _, err := e.orgPolicy(ctx, orgID); err != nil {
		return err
	}
	if resourceType == "org" {
		return nil
	}
	missing := make([]int64, 0, len(resourceIDs))
	for _, id := range resourceIDs {
		key := ancestryFact{e, orgID, resourceType, id}
		if _, ok := op.get(key); ok {
			continue
		}
		if cached, ok := e.cache.GetAncestry(resourceType, id); ok {
			StoreOperationFact(ctx, key, cached)
			continue
		}
		missing = append(missing, id)
	}
	for batch := range slices.Chunk(missing, prefetchBatch) {
		ancestries, err := e.loadAncestries(ctx, resourceType, batch, orgID)
		if err != nil {
			return err
		}
		for id, ancestry := range ancestries {
			StoreOperationFact(ctx, ancestryFact{e, orgID, resourceType, id}, ancestry)
		}
	}
	return nil
}

// principalsFor returns the matching subjects of the account within orgID, loaded
// at most once per operation.
func (e *Enforcer) principalsFor(ctx context.Context, orgID, accountID int64) (Principals, error) {
	return OperationFact(ctx, principalsFact{e, orgID, accountID}, func() (Principals, error) {
		return e.loadPrincipals(ctx, orgID, accountID)
	})
}

func (e *Enforcer) loadPrincipals(ctx context.Context, orgID, accountID int64) (Principals, error) {
	if principals, ok := e.cache.GetPrincipals(orgID, accountID); ok {
		return principals, nil
	}

	var rows []struct{ TeamID int64 }
	err := e.db.NewSelect().
		TableExpr("team_members tm").
		ColumnExpr("tm.team_id").
		Join("JOIN teams t ON t.id = tm.team_id").
		Where("tm.account_id = ? AND t.org_id = ?", accountID, orgID).
		Scan(ctx, &rows)
	if err != nil {
		return Principals{}, err
	}

	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.TeamID
	}

	var workspaceRows []struct{ WorkspaceID int64 }
	err = e.db.NewRaw(`
SELECT DISTINCT workspace_id
FROM (
    SELECT wm.workspace_id
    FROM workspace_members wm
    JOIN workspaces w ON w.id = wm.workspace_id
    JOIN org_members om ON om.org_id = w.owner_id AND om.account_id = wm.account_id
    WHERE wm.account_id = ? AND w.owner_type = 'org' AND w.owner_id = ?
  UNION
    SELECT wt.workspace_id
    FROM workspace_teams wt
    JOIN team_members tm ON tm.team_id = wt.team_id
    JOIN workspaces w ON w.id = wt.workspace_id
    JOIN org_members om ON om.org_id = w.owner_id AND om.account_id = tm.account_id
    WHERE tm.account_id = ? AND w.owner_type = 'org' AND w.owner_id = ?
) workspace_principals`,
		accountID, orgID, accountID, orgID,
	).Scan(ctx, &workspaceRows)
	if err != nil {
		return Principals{}, err
	}

	workspaceIDs := make([]int64, len(workspaceRows))
	for i, r := range workspaceRows {
		workspaceIDs[i] = r.WorkspaceID
	}

	orgMember, err := e.db.NewSelect().
		TableExpr("org_members").
		Where("org_id = ? AND account_id = ?", orgID, accountID).
		Exists(ctx)
	if err != nil {
		return Principals{}, err
	}

	principals := Principals{OrgID: orgID, TeamIDs: ids, WorkspaceMemberIDs: workspaceIDs, OrgMember: orgMember}
	e.cache.SetPrincipals(orgID, accountID, principals)
	return principals, nil
}

// ancestryFor returns all ancestor resource levels for the target resource,
// including the resource itself and the org.
func (e *Enforcer) ancestryFor(ctx context.Context, _ /*ownerType*/ string, resourceType string, resourceID, orgID int64) ([]AncestorLevel, error) {
	// The resource itself.
	levels := []AncestorLevel{{ResourceType: resourceType, ResourceID: resourceID}}

	// For org-level resources, no hierarchy lookup needed.
	if resourceType == "org" {
		return levels, nil
	}

	ancestry, err := OperationFact(ctx, ancestryFact{e, orgID, resourceType, resourceID}, func() ([]AncestorLevel, error) {
		return e.loadAncestry(ctx, resourceType, resourceID, orgID)
	})
	if err != nil {
		return nil, err
	}
	return append(levels, ancestry...), nil
}

// loadAncestry returns the levels above the resource. Callers must not modify
// the slice.
func (e *Enforcer) loadAncestry(ctx context.Context, resourceType string, resourceID, orgID int64) ([]AncestorLevel, error) {
	if cached, ok := e.cache.GetAncestry(resourceType, resourceID); ok {
		return cached, nil
	}

	ancestries, err := e.loadAncestries(ctx, resourceType, []int64{resourceID}, orgID)
	if err != nil {
		return nil, err
	}
	return ancestries[resourceID], nil
}

// loadAncestries reads the levels above each resource in one query and caches
// them. The result has an entry for every id, also for a resource without a
// hierarchy row.
func (e *Enforcer) loadAncestries(ctx context.Context, resourceType string, resourceIDs []int64, orgID int64) (map[int64][]AncestorLevel, error) {
	var rows []struct {
		ResourceID int64
		ParentType string
		ParentID   int64
	}
	err := e.db.NewRaw(`
WITH RECURSIVE ancestors(resource_id, parent_type, parent_id) AS (
    SELECT child_id, parent_type, parent_id
    FROM resource_hierarchy
    WHERE child_type = ? AND child_id IN (?)
  UNION
    SELECT a.resource_id, rh.parent_type, rh.parent_id
    FROM resource_hierarchy rh
    JOIN ancestors a
      ON rh.child_type = a.parent_type
     AND rh.child_id = a.parent_id
)
SELECT resource_id, parent_type, parent_id
FROM ancestors`,
		resourceType, bun.List(resourceIDs),
	).Scan(ctx, &rows)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	ancestries := make(map[int64][]AncestorLevel, len(resourceIDs))
	for _, row := range rows {
		ancestries[row.ResourceID] = append(ancestries[row.ResourceID], AncestorLevel{ResourceType: row.ParentType, ResourceID: row.ParentID})
	}
	for _, id := range resourceIDs {
		ancestry := ancestries[id]
		// Always include the org itself at the end of the ancestry chain. Callers
		// admit only org-owned resources, so the org level always applies.
		hasOrg := slices.ContainsFunc(ancestry, func(level AncestorLevel) bool { return level.ResourceType == "org" })
		if !hasOrg && orgID != 0 {
			ancestry = append(ancestry, AncestorLevel{ResourceType: "org", ResourceID: orgID})
		}
		ancestries[id] = ancestry
		e.cache.SetAncestry(resourceType, id, ancestry)
	}
	return ancestries, nil
}

// orgPolicy returns the organization access rules, loaded at most once per operation.
// Callers must not modify it.
func (e *Enforcer) orgPolicy(ctx context.Context, orgID int64) (*OrgPolicy, error) {
	return OperationFact(ctx, policyFact{e, orgID}, func() (*OrgPolicy, error) {
		return e.loadOrgPolicy(ctx, orgID)
	})
}

func (e *Enforcer) loadOrgPolicy(ctx context.Context, orgID int64) (*OrgPolicy, error) {
	if p, ok := e.cache.GetOrgPolicy(orgID); ok {
		return p, nil
	}

	policy := &OrgPolicy{
		rolePermissions: make(map[int64]map[string]bool),
		roleScopeTypes:  make(map[int64]string),
		roleBindings:    make(map[resourceKey][]cachedRoleBinding),
	}

	// Load role permissions.
	var rpRows []struct {
		RoleID     int64
		ScopeType  string
		Permission string
	}
	err := e.db.NewSelect().
		TableExpr("role_permissions rp").
		ColumnExpr("rp.role_id, r.scope_type, rp.permission").
		Join("JOIN roles r ON r.id = rp.role_id").
		Where("r.org_id = ?", orgID).
		Scan(ctx, &rpRows)
	if err != nil {
		return nil, fmt.Errorf("load role permissions: %w", err)
	}
	for _, r := range rpRows {
		if policy.rolePermissions[r.RoleID] == nil {
			policy.rolePermissions[r.RoleID] = make(map[string]bool)
		}
		policy.roleScopeTypes[r.RoleID] = r.ScopeType
		policy.rolePermissions[r.RoleID][r.Permission] = true
	}

	// Load role bindings.
	var rbRows []struct {
		RoleID       int64
		SubjectType  string
		SubjectID    int64
		ResourceType string
		ResourceID   int64
		ExpiresAt    *time.Time
	}
	err = e.db.NewSelect().
		TableExpr("role_bindings").
		ColumnExpr("role_id, subject_type, subject_id, resource_type, resource_id, expires_at").
		Where("org_id = ?", orgID).
		Scan(ctx, &rbRows)
	if err != nil {
		return nil, fmt.Errorf("load role bindings: %w", err)
	}
	for _, r := range rbRows {
		key := resourceKey{r.ResourceType, r.ResourceID}
		policy.roleBindings[key] = append(policy.roleBindings[key], cachedRoleBinding{
			roleID:      r.RoleID,
			subjectType: r.SubjectType,
			subjectID:   r.SubjectID,
			expiresAt:   r.ExpiresAt,
		})
	}

	e.cache.SetOrgPolicy(orgID, policy)
	return policy, nil
}

// checkPolicy reports whether a role binding at any ancestor level grants
// permission to the account or one of its matching subjects.
func (e *Enforcer) checkPolicy(policy *OrgPolicy, accountID int64, principals Principals, ancestors []AncestorLevel, permission string) bool {
	for _, level := range ancestors {
		key := resourceKey{level.ResourceType, level.ResourceID}

		// Check role bindings at this level.
		for _, rb := range policy.roleBindings[key] {
			if rb.expiresAt != nil && !e.now().Before(*rb.expiresAt) {
				continue
			}
			if !matchesPrincipal(rb.subjectType, rb.subjectID, accountID, principals) {
				continue
			}
			if perms := policy.rolePermissions[rb.roleID]; perms[permission] {
				return true
			}
		}

	}
	return false
}

func (e *Enforcer) effectivePolicyPermissions(policy *OrgPolicy, accountID int64, principals Principals, ancestors []AncestorLevel, targetResourceType string) []string {
	seen := make(map[string]bool)

	for _, level := range ancestors {
		key := resourceKey{level.ResourceType, level.ResourceID}
		for _, rb := range policy.roleBindings[key] {
			if rb.expiresAt != nil && !e.now().Before(*rb.expiresAt) {
				continue
			}
			if !matchesPrincipal(rb.subjectType, rb.subjectID, accountID, principals) {
				continue
			}
			roleScopeType := policy.roleScopeTypes[rb.roleID]
			for permission := range policy.rolePermissions[rb.roleID] {
				if !ValidForScope(permission, roleScopeType) {
					continue
				}
				if !ValidForResource(permission, targetResourceType) {
					continue
				}
				seen[permission] = true
			}
		}
	}

	permissions := make([]string, 0, len(seen))
	for permission := range seen {
		permissions = append(permissions, permission)
	}
	return permissions
}

var _ PolicyEvaluator = (*Enforcer)(nil)

func matchesPrincipal(subjectType string, subjectID, accountID int64, principals Principals) bool {
	if subjectType == SubjectTypeAccount {
		return subjectID == accountID
	}
	if subjectType == SubjectTypeTeam {
		for _, tid := range principals.TeamIDs {
			if tid == subjectID {
				return true
			}
		}
	}
	if subjectType == SubjectTypeOrgMembers {
		return principals.OrgMember && subjectID == principals.OrgID
	}
	if subjectType == SubjectTypeWorkspaceMembers {
		for _, workspaceID := range principals.WorkspaceMemberIDs {
			if workspaceID == subjectID {
				return true
			}
		}
	}
	return false
}

// SeedOrg creates the builtin organization roles for a new org and binds ownerAccountID to
// the Owner role. Call this once when creating a new organization.
func (e *Enforcer) SeedOrg(ctx context.Context, orgID, ownerAccountID int64) error {
	err := e.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return e.SeedOrgWithExecutor(ctx, tx, orgID, ownerAccountID)
	})
	if err != nil {
		return err
	}

	e.cache.InvalidateOrgPolicy(orgID)
	return nil
}

// SeedOrgWithExecutor seeds organization builtin authorization data using exec.
// Callers that pass a transaction are responsible for cache invalidation after commit.
func (e *Enforcer) SeedOrgWithExecutor(ctx context.Context, exec bun.IDB, orgID, ownerAccountID int64) error {
	for roleName, permissions := range OrgBuiltinRoles {
		roleID, err := e.insertRoleWithExecutor(ctx, exec, orgID, nil, roleName, OrgBuiltinRoleDescriptions[roleName], "org", true)
		if err != nil {
			return fmt.Errorf("seed role %s: %w", roleName, err)
		}

		if err = e.insertRolePermissionsWithExecutor(ctx, exec, roleID, permissions, true); err != nil {
			return fmt.Errorf("seed %s permissions: %w", roleName, err)
		}

		if roleName == BuiltinOrgOwnerRole {
			_, err = e.bindRoleByIDWithExecutor(ctx, exec, orgID, roleID, SubjectTypeAccount, ownerAccountID, "org", orgID, ownerAccountID)
			if err != nil {
				return fmt.Errorf("bind owner role: %w", err)
			}
		}
		if roleName == BuiltinOrgMemberRole {
			_, err = e.bindRoleByIDWithExecutor(ctx, exec, orgID, roleID, SubjectTypeOrgMembers, orgID, "org", orgID, ownerAccountID)
			if err != nil {
				return fmt.Errorf("bind org member role: %w", err)
			}
		}
	}

	return nil
}

// SeedWorkspace creates the workspace builtin roles for a new workspace and binds
// creatorAccountID to BuiltinWorkspaceAdminRole. Call this once when creating a new workspace.
func (e *Enforcer) SeedWorkspace(ctx context.Context, orgID, workspaceID, creatorAccountID int64) error {
	err := e.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return e.SeedWorkspaceWithExecutor(ctx, tx, orgID, workspaceID, creatorAccountID)
	})
	if err != nil {
		return err
	}

	e.cache.InvalidateOrgPolicy(orgID)
	e.cache.InvalidatePrincipals(orgID, creatorAccountID)
	return nil
}

// SeedWorkspaceWithExecutor seeds workspace builtin authorization data using exec.
// Callers that pass a transaction are responsible for cache invalidation after commit.
func (e *Enforcer) SeedWorkspaceWithExecutor(ctx context.Context, exec bun.IDB, orgID, workspaceID, creatorAccountID int64) error {
	for roleName, permissions := range WorkspaceBuiltinRoles {
		roleID, err := e.insertRoleWithExecutor(ctx, exec, orgID, &workspaceID, roleName, WorkspaceBuiltinRoleDescriptions[roleName], "workspace", true)
		if err != nil {
			return fmt.Errorf("seed workspace role %s: %w", roleName, err)
		}

		if err = e.insertRolePermissionsWithExecutor(ctx, exec, roleID, permissions, true); err != nil {
			return fmt.Errorf("seed workspace %s permissions: %w", roleName, err)
		}

		if roleName == BuiltinWorkspaceAdminRole {
			_, err = e.bindRoleByIDWithExecutor(ctx, exec, orgID, roleID, SubjectTypeAccount, creatorAccountID, "workspace", workspaceID, creatorAccountID)
			if err != nil {
				return fmt.Errorf("bind %s role: %w", BuiltinWorkspaceAdminRole, err)
			}
		}
		if roleName == BuiltinWorkspaceMemberRole {
			_, err = e.bindRoleByIDWithExecutor(ctx, exec, orgID, roleID, SubjectTypeWorkspaceMembers, workspaceID, "workspace", workspaceID, creatorAccountID)
			if err != nil {
				return fmt.Errorf("bind workspace member role: %w", err)
			}
		}
	}

	wm := map[string]interface{}{
		"workspace_id": workspaceID,
		"account_id":   creatorAccountID,
		"created_by":   creatorAccountID,
	}
	_, err := exec.NewInsert().
		TableExpr("workspace_members").
		Model(&wm).
		Ignore().
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("bind creator workspace membership: %w", err)
	}

	return nil
}

// CreateRole creates a custom (non-builtin) role. Pass workspaceID=nil for an org-level role or
// a non-nil pointer for a workspace-scoped custom role. Returns the new role ID.
func (e *Enforcer) CreateRole(ctx context.Context, orgID int64, workspaceID *int64, name, description, scopeType string, permissions []string) (int64, error) {
	var roleID int64
	err := e.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var err error
		roleID, err = e.CreateRoleWithExecutor(ctx, tx, orgID, workspaceID, name, description, scopeType, permissions)
		return err
	})
	if err != nil {
		return 0, err
	}

	e.cache.InvalidateOrgPolicy(orgID)
	return roleID, nil
}

// CreateRoleWithExecutor is CreateRole inside the caller's transaction. The
// caller drops the cached access rules after commit.
func (e *Enforcer) CreateRoleWithExecutor(ctx context.Context, exec bun.IDB, orgID int64, workspaceID *int64, name, description, scopeType string, permissions []string) (int64, error) {
	for _, p := range permissions {
		if !ValidForScope(p, scopeType) {
			return 0, fmt.Errorf("%w: permission %q is not valid for scope %q", ErrInvalidScopePermission, p, scopeType)
		}
	}

	roleID, err := e.insertRoleWithExecutor(ctx, exec, orgID, workspaceID, name, description, scopeType, false)
	if err != nil {
		return 0, err
	}
	if err := e.insertRolePermissionsWithExecutor(ctx, exec, roleID, permissions, false); err != nil {
		return 0, fmt.Errorf("insert permissions: %w", err)
	}
	return roleID, nil
}

type rolePermissionInsert struct {
	bun.BaseModel `bun:"table:role_permissions"`
	RoleID        int64  `bun:"role_id"`
	Permission    string `bun:"permission"`
}

func (e *Enforcer) insertRolePermissionsWithExecutor(ctx context.Context, exec bun.IDB, roleID int64, permissions []string, ignoreConflicts bool) error {
	if len(permissions) == 0 {
		return nil
	}
	rows := make([]rolePermissionInsert, 0, len(permissions))
	for _, permission := range permissions {
		rows = append(rows, rolePermissionInsert{RoleID: roleID, Permission: permission})
	}
	query := exec.NewInsert().Model(&rows)
	if ignoreConflicts {
		query = query.Ignore()
	}
	_, err := query.Exec(ctx)
	return err
}

// UpdateRole renames, redescribes, and/or replaces the permission set of a custom
// role. Scope type and workspace assignment are fixed at creation and cannot be
// changed here, so permissions are validated against the role's existing scope.
func (e *Enforcer) UpdateRole(ctx context.Context, roleID, orgID int64, name, description string, expected, permissions []string) error {
	err := e.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return e.UpdateRoleWithExecutor(ctx, tx, roleID, orgID, name, description, expected, permissions)
	})
	if err != nil {
		return err
	}

	e.cache.InvalidateOrgPolicy(orgID)
	return nil
}

// UpdateRoleWithExecutor is UpdateRole inside the caller's transaction, which
// the caller must roll back when it fails. The caller drops the cached access
// rules after commit.
func (e *Enforcer) UpdateRoleWithExecutor(ctx context.Context, exec bun.IDB, roleID, orgID int64, name, description string, expected, permissions []string) error {
	// Writing the role row first takes its row lock, so the permission
	// read below sees any update that committed before this one and a
	// concurrent update waits for this one. Do not write the row a second
	// time: PostgreSQL then checks its foreign keys again, which waits for the
	// organization's owner set lock, and a holder of that lock can be waiting
	// for this role.
	if _, err := exec.NewUpdate().
		TableExpr("roles").
		Set("name = ?", name).
		Set("description = ?", description).
		Set("updated_at = ?", time.Now()).
		Where("id = ? AND org_id = ?", roleID, orgID).
		Exec(ctx); err != nil {
		return err
	}
	var role struct {
		ScopeType string `bun:"scope_type"`
		IsBuiltin bool   `bun:"is_builtin"`
	}
	err := exec.NewSelect().
		TableExpr("roles").
		ColumnExpr("scope_type, is_builtin").
		Where("id = ? AND org_id = ?", roleID, orgID).
		Scan(ctx, &role)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRoleNotFound
		}
		return err
	}
	if role.IsBuiltin {
		return ErrBuiltinRole
	}

	for _, p := range permissions {
		if !ValidForScope(p, role.ScopeType) {
			return fmt.Errorf("%w: permission %q is not valid for scope %q", ErrInvalidScopePermission, p, role.ScopeType)
		}
	}

	var stored []string
	if err := exec.NewSelect().TableExpr("role_permissions").Column("permission").
		Where("role_id = ?", roleID).Scan(ctx, &stored); err != nil {
		return err
	}
	if !samePermissionSet(stored, expected) {
		return ErrRoleChanged
	}

	if _, err = exec.NewDelete().TableExpr("role_permissions").Where("role_id = ?", roleID).Exec(ctx); err != nil {
		return fmt.Errorf("clear permissions: %w", err)
	}
	if err = e.insertRolePermissionsWithExecutor(ctx, exec, roleID, permissions, false); err != nil {
		return fmt.Errorf("insert permissions: %w", err)
	}
	return nil
}

func samePermissionSet(a, b []string) bool {
	set := make(map[string]bool, len(a))
	for _, p := range a {
		set[p] = true
	}
	other := make(map[string]bool, len(b))
	for _, p := range b {
		if !set[p] {
			return false
		}
		other[p] = true
	}
	return len(other) == len(set)
}

// DeleteRole deletes an unbound custom role. Role bindings must be explicitly
// revoked first so deleting a role cannot silently revoke access assignments.
func (e *Enforcer) DeleteRole(ctx context.Context, roleID, orgID int64) error {
	err := e.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// Writing the role row first takes its row lock, so a grant that
		// holds the role commits before the binding count below and a later
		// grant sees the role gone.
		if _, err := tx.NewUpdate().
			TableExpr("roles").
			Set("updated_at = ?", time.Now()).
			Where("id = ? AND org_id = ?", roleID, orgID).
			Exec(ctx); err != nil {
			return err
		}
		var isBuiltin bool
		err := tx.NewSelect().
			TableExpr("roles").
			ColumnExpr("is_builtin").
			Where("id = ? AND org_id = ?", roleID, orgID).
			Scan(ctx, &isBuiltin)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrRoleNotFound
			}
			return err
		}
		if isBuiltin {
			return ErrBuiltinRole
		}

		var bindingCount int
		err = tx.NewSelect().
			TableExpr("role_bindings").
			ColumnExpr("COUNT(*)").
			Where("role_id = ? AND org_id = ?", roleID, orgID).
			Scan(ctx, &bindingCount)
		if err != nil {
			return err
		}
		if bindingCount > 0 {
			return RoleInUseError{BindingCount: bindingCount}
		}

		_, err = tx.NewDelete().TableExpr("roles").Where("id = ?", roleID).Exec(ctx)
		return err
	})
	if err != nil {
		return err
	}

	e.cache.InvalidateOrgPolicy(orgID)
	return nil
}

// BindRole assigns a role to a subject at a specific resource.
func (e *Enforcer) BindRole(ctx context.Context, orgID, roleID int64, subjectType string, subjectID int64, resourceType string, resourceID int64, grantedBy int64) error {
	_, err := e.GrantRole(ctx, orgID, roleID, subjectType, subjectID, resourceType, resourceID, grantedBy)
	return err
}

// GrantRole assigns a role to a subject at a specific resource and reports
// whether a new binding was created; an existing identical binding is kept.
func (e *Enforcer) GrantRole(ctx context.Context, orgID, roleID int64, subjectType string, subjectID int64, resourceType string, resourceID int64, grantedBy int64) (bool, error) {
	created, err := e.bindRoleByIDWithExecutor(ctx, e.db, orgID, roleID, subjectType, subjectID, resourceType, resourceID, grantedBy)
	if err != nil {
		return false, err
	}
	if created {
		e.cache.InvalidateOrgPolicy(orgID)
	}
	return created, nil
}

// UnbindRole removes a role binding by binding ID.
func (e *Enforcer) UnbindRole(ctx context.Context, bindingID, orgID int64) error {
	_, err := e.db.NewDelete().TableExpr("role_bindings").Where("id = ? AND org_id = ?", bindingID, orgID).Exec(ctx)
	if err != nil {
		return err
	}
	e.cache.InvalidateOrgPolicy(orgID)
	return nil
}

// insertRoleWithExecutor inserts a role row and returns its ID. workspaceID=nil creates an org-level role;
// non-nil creates a workspace-scoped role. Only built-in role seeding reuses an existing ID.
func (e *Enforcer) insertRoleWithExecutor(ctx context.Context, exec bun.IDB, orgID int64, workspaceID *int64, name, description, scopeType string, isBuiltin bool) (int64, error) {
	rm := map[string]interface{}{
		"org_id":       orgID,
		"workspace_id": workspaceID,
		"name":         name,
		"description":  description,
		"scope_type":   scopeType,
		"is_builtin":   isBuiltin,
	}
	var id int64
	insert := exec.NewInsert().TableExpr("roles").Model(&rm).Returning("id")
	if !isBuiltin {
		err := insert.Scan(ctx, &id)
		return id, err
	}
	err := insert.On("CONFLICT DO NOTHING").Scan(ctx, &id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	// id=0 means the row already existed (conflict, nothing inserted). Look it up.
	if id == 0 {
		q := exec.NewSelect().TableExpr("roles").ColumnExpr("id").
			Where("org_id = ? AND name = ?", orgID, name)
		if workspaceID == nil {
			q = q.Where("workspace_id IS NULL")
		} else {
			q = q.Where("workspace_id = ?", *workspaceID)
		}
		if err = q.Scan(ctx, &id); err != nil {
			return 0, err
		}
		if description != "" {
			_, err = exec.NewUpdate().
				TableExpr("roles").
				Set("description = ?", description).
				Where("id = ?", id).
				Exec(ctx)
			if err != nil {
				return 0, err
			}
		}
	}
	return id, nil
}

// bindRoleByIDWithExecutor inserts a role_bindings row and reports whether
// it was new.
func (e *Enforcer) bindRoleByIDWithExecutor(ctx context.Context, exec bun.IDB, orgID, roleID int64, subjectType string, subjectID int64, resourceType string, resourceID int64, grantedBy int64) (bool, error) {
	rbm := map[string]interface{}{
		"org_id":        orgID,
		"role_id":       roleID,
		"subject_type":  subjectType,
		"subject_id":    subjectID,
		"resource_type": resourceType,
		"resource_id":   resourceID,
		"created_by":    grantedBy,
	}
	result, err := exec.NewInsert().
		TableExpr("role_bindings").
		Model(&rbm).
		Ignore().
		Exec(ctx)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// InvalidatePrincipals invalidates the principal cache for an account.
func (e *Enforcer) InvalidatePrincipals(orgID, accountID int64) {
	e.cache.InvalidatePrincipals(orgID, accountID)
}

// InvalidateOrgPolicy drops the cached access rules of an organization.
func (e *Enforcer) InvalidateOrgPolicy(orgID int64) {
	e.cache.InvalidateOrgPolicy(orgID)
}

// InvalidateAncestry invalidates the ancestry cache for a resource.
func (e *Enforcer) InvalidateAncestry(resourceType string, resourceID int64) {
	e.cache.InvalidateAncestry(resourceType, resourceID)
}
