package access

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Org is the organization resource fact the Requirer needs.
// Resource facts are access-owned because internal/database imports this
// package, so the Requirer cannot name database row types; callers adapt their
// store to Directory instead.
type Org struct {
	ID   int64
	Slug string
	Name string
}

// Workspace is the workspace resource fact the Requirer needs.
type Workspace struct {
	ID        int64
	OrgID     *int64
	OwnerType string
	OwnerID   int64
	Name      string
}

// Connection is the connection resource fact the Requirer needs.
type Connection struct {
	ID            int64
	WorkspaceID   int64
	EnvironmentID int64
	Name          string
	Driver        string
}

// Directory resolves the resources a Requirer authorizes against.
type Directory interface {
	// GetOrg returns the organization, or false when it does not exist.
	GetOrg(ctx context.Context, id int64) (Org, bool, error)
	// IsOrgMember reports whether the account belongs to the organization.
	IsOrgMember(ctx context.Context, orgID, accountID int64) (bool, error)
	// IsEffectiveWorkspaceMember reports whether the account belongs to the
	// workspace directly or through a team.
	IsEffectiveWorkspaceMember(ctx context.Context, orgID, workspaceID, accountID int64) (bool, error)
	// GetWorkspace returns the workspace, or false when it does not exist.
	GetWorkspace(ctx context.Context, id int64) (Workspace, bool, error)
	// GetConnection returns the connection, or false when it does not exist.
	GetConnection(ctx context.Context, id int64) (Connection, bool, error)
}

// ConnRef identifies a connection and the routed hierarchy used to reach it.
// When EnvironmentID is set, the connection must also sit in that environment.
type ConnRef struct {
	OrgID         int64
	WorkspaceID   int64
	EnvironmentID *int64
	ConnectionID  int64
}

// Requirer resolves a resource from a routed reference and authorizes the
// principal against it. Org membership is always the first gate. A principal
// outside the organization and a resource outside the routed hierarchy are
// both reported as ErrNotFound, so neither the organization nor the resource
// is disclosed through a different error. A member without the permission is
// ErrForbidden.
//
// The effective permission is RBAC intersected with the principal's Ceiling
// and OrgBinding, so a credential never exceeds its subject. A delegated
// principal must enter through Delegate first. Every denial is reported to
// the DenialRecorder.
type Requirer struct {
	dir      Directory
	policy   PolicyEvaluator
	denials  DenialRecorder
	sessions OrgSessions
	grants   GrantStore
	clock    func() time.Time
}

// RequirerOption configures a Requirer built by NewRequirer.
type RequirerOption func(*Requirer)

// WithDenialRecorder reports every denial the Requirer decides to rec.
func WithDenialRecorder(rec DenialRecorder) RequirerOption {
	return func(r *Requirer) { r.denials = rec }
}

// NewRequirer returns a Requirer that resolves resources through dir and
// evaluates permissions through policy. Without options it records no denials.
func NewRequirer(dir Directory, policy PolicyEvaluator, opts ...RequirerOption) *Requirer {
	r := &Requirer{dir: dir, policy: policy}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

func (r *Requirer) now() time.Time {
	if r.clock != nil {
		return r.clock()
	}
	return time.Now()
}

func (r *Requirer) deny(ctx context.Context, err error, d Denial) error {
	if r.denials != nil {
		r.denials.RecordDenial(ctx, d)
	}
	return err
}

func (r *Requirer) member(ctx context.Context, p Principal, orgID int64) error {
	denial := Denial{Principal: p, OrgID: orgID, ResourceType: "org", ResourceID: orgID}
	if p.Subject.Kind != SubjectAccount {
		denial.Reason = DenyReasonSubjectKind
		return r.deny(ctx, ErrNotFound, denial)
	}
	if p.OrgBinding != nil && *p.OrgBinding != orgID {
		denial.Reason = DenyReasonOrgBinding
		return r.deny(ctx, ErrNotFound, denial)
	}
	ok, err := r.dir.IsOrgMember(ctx, orgID, p.Subject.ID)
	if err != nil {
		return err
	}
	if !ok {
		denial.Reason = DenyReasonNotOrgMember
		return r.deny(ctx, ErrNotFound, denial)
	}
	reason, err := r.orgSession(ctx, p, orgID)
	if err != nil {
		return err
	}
	if reason != "" {
		denial.Reason = reason
		return r.deny(ctx, &OrgSessionRejectedError{Reason: reason}, denial)
	}
	if p.Credential.Kind.Delegated() && p.grant == nil {
		denial.Reason = DenyReasonNotDelegated
		return r.deny(ctx, ErrForbidden, denial)
	}
	return nil
}

// decide reports whether the principal holds permission and, when it does
// not, the reason code for the denial.
func (r *Requirer) decide(ctx context.Context, p Principal, orgID int64, ownerType, resourceType string, resourceID int64, permission string) (bool, string) {
	if p.OrgBinding != nil && *p.OrgBinding != orgID {
		return false, DenyReasonOrgBinding
	}
	if reason := p.grantRefusal(resourceType, resourceID); reason != "" {
		return false, reason
	}
	if !p.Ceiling.Allows(permission) {
		return false, DenyReasonCeiling
	}
	if r.policy == nil || !r.policy.Can(ctx, p.Subject.ID, orgID, ownerType, resourceType, resourceID, permission) {
		return false, DenyReasonMissingPermission
	}
	return true, ""
}

func (r *Requirer) can(ctx context.Context, p Principal, orgID int64, ownerType, resourceType string, resourceID int64, permission string) bool {
	ok, _ := r.decide(ctx, p, orgID, ownerType, resourceType, resourceID, permission)
	return ok
}

// authorize is can that reports a denial and returns ErrForbidden for it.
func (r *Requirer) authorize(ctx context.Context, p Principal, orgID int64, ownerType, resourceType string, resourceID int64, permission string) error {
	ok, reason := r.decide(ctx, p, orgID, ownerType, resourceType, resourceID, permission)
	if ok {
		return nil
	}
	return r.deny(ctx, ErrForbidden, Denial{
		Principal:    p,
		OrgID:        orgID,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Permission:   permission,
		Reason:       reason,
	})
}

// OrgPermission returns the organization when the principal is a member of
// it and holds permission on the organization itself. An empty permission
// requires only org membership.
func (r *Requirer) OrgPermission(ctx context.Context, p Principal, orgID int64, permission string) (Org, error) {
	org, err := r.Org(ctx, p, orgID)
	if err != nil {
		return Org{}, err
	}
	if permission != "" {
		if err := r.authorize(ctx, p, orgID, "org", "org", orgID, permission); err != nil {
			return Org{}, err
		}
	}
	return org, nil
}

// Org returns the organization when the principal is a member of it.
func (r *Requirer) Org(ctx context.Context, p Principal, orgID int64) (Org, error) {
	if err := r.member(ctx, p, orgID); err != nil {
		return Org{}, err
	}
	org, found, err := r.dir.GetOrg(ctx, orgID)
	if err != nil {
		return Org{}, err
	}
	if !found {
		return Org{}, ErrNotFound
	}
	return org, nil
}

func (r *Requirer) orgWorkspace(ctx context.Context, p Principal, orgID, workspaceID int64) (Workspace, error) {
	if err := r.member(ctx, p, orgID); err != nil {
		return Workspace{}, err
	}
	ws, found, err := r.dir.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return Workspace{}, err
	}
	if !found || ws.OwnerType != "org" || ws.OrgID == nil || *ws.OrgID != orgID {
		return Workspace{}, ErrNotFound
	}
	return ws, nil
}

// Workspace returns an org-owned workspace the principal may access. An empty
// permission requires only org membership; otherwise the principal must hold
// the permission on the workspace.
func (r *Requirer) Workspace(ctx context.Context, p Principal, orgID, workspaceID int64, permission string) (Workspace, error) {
	ws, err := r.orgWorkspace(ctx, p, orgID, workspaceID)
	if err != nil {
		return Workspace{}, err
	}
	if permission != "" {
		if err := r.authorize(ctx, p, orgID, ws.OwnerType, "workspace", ws.ID, permission); err != nil {
			return Workspace{}, err
		}
	}
	return ws, nil
}

// WorkspaceMember returns an org-owned workspace the principal belongs to,
// directly or through a workspace team.
func (r *Requirer) WorkspaceMember(ctx context.Context, p Principal, orgID, workspaceID int64) (Workspace, error) {
	ws, err := r.orgWorkspace(ctx, p, orgID, workspaceID)
	if err != nil {
		return Workspace{}, err
	}
	if err := r.workspaceMember(ctx, p, orgID, ws.ID); err != nil {
		return Workspace{}, err
	}
	return ws, nil
}

func (r *Requirer) workspaceMember(ctx context.Context, p Principal, orgID, workspaceID int64) error {
	ok, err := r.dir.IsEffectiveWorkspaceMember(ctx, orgID, workspaceID, p.Subject.ID)
	if err != nil {
		return err
	}
	if !ok {
		return r.deny(ctx, ErrForbidden, Denial{
			Principal:    p,
			OrgID:        orgID,
			ResourceType: "workspace",
			ResourceID:   workspaceID,
			Reason:       DenyReasonNotWorkspaceMember,
		})
	}
	return nil
}

func (r *Requirer) resolveConnection(ctx context.Context, p Principal, ref ConnRef) (Connection, Workspace, error) {
	ws, err := r.orgWorkspace(ctx, p, ref.OrgID, ref.WorkspaceID)
	if err != nil {
		return Connection{}, Workspace{}, err
	}
	conn, found, err := r.dir.GetConnection(ctx, ref.ConnectionID)
	if err != nil {
		return Connection{}, Workspace{}, err
	}
	if !found || conn.WorkspaceID != ref.WorkspaceID || (ref.EnvironmentID != nil && conn.EnvironmentID != *ref.EnvironmentID) {
		return Connection{}, Workspace{}, ErrNotFound
	}
	return conn, ws, nil
}

// ResolveConnection returns the connection and its workspace when the
// principal is an org member and the connection sits in the routed hierarchy.
// It checks no permission, for operations whose authorization is owned by the
// execution runtime, such as continuing a cursor bound to the database session
// that opened it or closing one's own database session.
func (r *Requirer) ResolveConnection(ctx context.Context, p Principal, ref ConnRef) (Connection, Workspace, error) {
	return r.resolveConnection(ctx, p, ref)
}

// Can reports whether the principal holds permission on a resource, for
// callers that branch on the answer rather than refuse the operation; it
// records no denial. It does not resolve the resource or check org
// membership, so callers must already have obtained the resource through
// another Requirer method.
func (r *Requirer) Can(ctx context.Context, p Principal, orgID int64, ownerType, resourceType string, resourceID int64, permission string) bool {
	return r.can(ctx, p, orgID, ownerType, resourceType, resourceID, permission)
}

// Authorize returns ErrForbidden, and records the denial, unless the
// principal holds permission on a resource. Like Can it does not resolve the
// resource or check org membership.
func (r *Requirer) Authorize(ctx context.Context, p Principal, orgID int64, ownerType, resourceType string, resourceID int64, permission string) error {
	return r.authorize(ctx, p, orgID, ownerType, resourceType, resourceID, permission)
}

// EffectivePermissions returns the permissions the principal holds on a
// resource: RBAC narrowed by the principal's Ceiling and OrgBinding. Like Can
// it does not resolve the resource or check org membership.
func (r *Requirer) EffectivePermissions(ctx context.Context, p Principal, orgID int64, ownerType, resourceType string, resourceID int64) ([]string, error) {
	if r.policy == nil || (p.OrgBinding != nil && *p.OrgBinding != orgID) || p.grantRefusal(resourceType, resourceID) != "" {
		return []string{}, nil
	}
	permissions, err := r.policy.EffectivePermissions(ctx, p.Subject.ID, orgID, ownerType, resourceType, resourceID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(permissions, func(permission string) bool {
		return !p.Ceiling.Allows(permission)
	}), nil
}

// Restricting is implemented by a PolicyEvaluator that can deny permissions
// the role bindings grant, such as one composed with edition policy
// decorators. Discovery queries reproduce role bindings only, so
// FilterDiscovered rechecks their results through such an evaluator.
type Restricting interface {
	PolicyEvaluator
	// RestrictsRoleBindings marks the implementation; it does nothing.
	RestrictsRoleBindings()
}

// DiscoveryScope bounds a discovery query, which lists resources straight from
// role bindings, to what the Requirer would admit.
type DiscoveryScope struct {
	// Now is the instant role binding expiry is evaluated at.
	Now time.Time
	// Permissions limits the permissions a role binding contributes. Nil
	// imposes no limit; an empty non-nil slice admits nothing.
	Permissions []string
}

// Empty reports whether the scope admits no permission, so a discovery query
// bounded by it finds nothing.
func (s DiscoveryScope) Empty() bool {
	return s.Permissions != nil && len(s.Permissions) == 0
}

// DiscoveryScope returns the bounds for the principal's discovery queries:
// binding expiry evaluated at the Requirer's clock and permissions limited to
// the principal's Ceiling. It does not check org membership or OrgBinding;
// callers must already have entered the organization through another
// Requirer method.
func (r *Requirer) DiscoveryScope(p Principal) DiscoveryScope {
	scope := DiscoveryScope{Now: r.now()}
	if p.Ceiling != nil {
		scope.Permissions = append(make([]string, 0, len(p.Ceiling.Permissions)), p.Ceiling.Permissions...)
	}
	return scope
}

// FilterDiscovered keeps the discovered items whose resource the principal
// holds any of anyOf on, without recording denials. Discovery queries already
// apply role bindings, their expiry, and the principal's DiscoveryScope, so
// unless the Requirer's evaluator is Restricting the items are returned
// unchanged and none is evaluated. Every item is evaluated for a delegated
// principal.
//
// The evaluator prefetches its facts for all items together, and then decides
// every item with Can like any other check, so decorators see each of them.
func FilterDiscovered[T any](ctx context.Context, r *Requirer, p Principal, orgID int64, ownerType, resourceType string, anyOf []string, items []T, resourceID func(T) int64) []T {
	if _, ok := r.policy.(Restricting); !ok && !p.Credential.Kind.Delegated() {
		return items
	}
	ctx = withinOperation(ctx)
	if p.OrgBinding == nil || *p.OrgBinding == orgID {
		ids := make([]int64, len(items))
		for i, item := range items {
			ids[i] = resourceID(item)
		}
		// Can looks up whatever a failed prefetch did not load, and denies when
		// that fails too.
		_ = r.policy.Prefetch(ctx, p.Subject.ID, orgID, ownerType, resourceType, ids)
	}
	kept := make([]T, 0, len(items))
	for _, item := range items {
		id := resourceID(item)
		if slices.ContainsFunc(anyOf, func(permission string) bool {
			return r.can(ctx, p, orgID, ownerType, resourceType, id, permission)
		}) {
			kept = append(kept, item)
		}
	}
	return kept
}

// ConnectionMember returns the connection and its workspace when the principal
// is a member of the workspace, directly or through a workspace team. It
// requires no connection permission, for per-user data attached to a
// connection such as query history.
func (r *Requirer) ConnectionMember(ctx context.Context, p Principal, ref ConnRef) (Connection, Workspace, error) {
	conn, ws, err := r.resolveConnection(ctx, p, ref)
	if err != nil {
		return Connection{}, Workspace{}, err
	}
	if err := r.workspaceMember(ctx, p, ref.OrgID, ws.ID); err != nil {
		return Connection{}, Workspace{}, err
	}
	return conn, ws, nil
}

// Connection returns the connection and its workspace when the principal holds
// at least one of anyOf on the connection. An empty anyOf grants nothing.
func (r *Requirer) Connection(ctx context.Context, p Principal, ref ConnRef, anyOf ...string) (Connection, Workspace, error) {
	conn, ws, err := r.resolveConnection(ctx, p, ref)
	if err != nil {
		return Connection{}, Workspace{}, err
	}
	if len(anyOf) == 0 {
		return Connection{}, Workspace{}, r.deny(ctx, ErrForbidden, Denial{
			Principal:    p,
			OrgID:        ref.OrgID,
			ResourceType: "connection",
			ResourceID:   conn.ID,
			Reason:       DenyReasonMissingPermission,
		})
	}
	var reason string
	checks := withinOperation(ctx)
	for i, permission := range anyOf {
		ok, why := r.decide(checks, p, ref.OrgID, ws.OwnerType, "connection", conn.ID, permission)
		if ok {
			return conn, ws, nil
		}
		if i == 0 {
			reason = why
		}
	}
	return Connection{}, Workspace{}, r.deny(ctx, ErrForbidden, Denial{
		Principal:    p,
		OrgID:        ref.OrgID,
		ResourceType: "connection",
		ResourceID:   conn.ID,
		Permission:   strings.Join(anyOf, ","),
		Reason:       reason,
	})
}
