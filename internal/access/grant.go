package access

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// MaxGrantLifetimeDays bounds the original lifetime even without a lower organization limit.
const MaxGrantLifetimeDays = 366

// MCPPolicy limits grants in one organization. A missing policy permits no access.
type MCPPolicy struct {
	Enabled         bool
	ReadOnly        bool
	NativeExecution bool
	MaxLifetimeDays int
}

// Refusal returns the stable reason the organization refuses a grant of this
// original lifetime, or an empty string if it can be issued or used.
func (m MCPPolicy) Refusal(created, expires time.Time) string {
	if !m.Enabled {
		return DenyReasonMCPDisabled
	}
	if created.IsZero() || !expires.After(created) || m.MaxLifetimeDays < 1 || m.MaxLifetimeDays > MaxGrantLifetimeDays ||
		expires.Sub(created) > time.Duration(m.MaxLifetimeDays)*24*time.Hour {
		return DenyReasonGrantLifetime
	}
	return ""
}

func (m MCPPolicy) allows(permission string) bool {
	return !m.ReadOnly || permission == PermConnRead || permission == PermConnDQL
}

// Grant is an account's approval for a personal access token or an OAuth client
// to act for it. It only narrows what the account may do now. Operations are connection
// permissions and apply to all ConnectionIDs, which belong to one organization.
type Grant struct {
	ID        string
	AccountID int64
	// Resource is the audience the credential was issued for. ClientID is the
	// verified OAuth client and is empty for a personal access token.
	Resource      string
	ClientID      string
	OrgID         int64
	ConnectionIDs []int64
	Operations    []string
	CreatedAt     time.Time
	Policy        MCPPolicy
	ExpiresAt     time.Time
	RevokedAt     *time.Time
	// Positive limits only lower the limits in effect. Zero adds no limit of its
	// own, and a negative value makes the grant invalid.
	MaxRows     int
	MaxBytes    int64
	MaxDuration time.Duration
}

// AuthorizeGrant checks the account's current access to every connection and
// permission in a validated selection. It hides unlisted connections as missing.
func (r *Requirer) AuthorizeGrant(ctx context.Context, p Principal, orgID int64, connectionIDs []int64, permissions []string) error {
	ctx = BeginOperation(ctx)
	if _, err := r.Org(ctx, p, orgID); err != nil {
		return err
	}
	for _, id := range connectionIDs {
		c, found, err := r.dir.GetConnection(ctx, id)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("connection %d: %w", id, ErrNotFound)
		}
		ref := ConnRef{OrgID: orgID, WorkspaceID: c.WorkspaceID, ConnectionID: id}
		_, ws, err := r.Connection(ctx, p, ref, ListableConnectionPermissions...)
		if err != nil {
			if errors.Is(err, ErrForbidden) {
				err = ErrNotFound
			}
			return fmt.Errorf("connection %d: %w", id, err)
		}
		for _, perm := range permissions {
			if err := r.Authorize(ctx, p, orgID, ws.OwnerType, "connection", id, perm); err != nil {
				return fmt.Errorf("connection %d permission %s: %w", id, perm, err)
			}
		}
	}
	return nil
}

// GrantStore reads the current state of grants.
type GrantStore interface {
	// GetGrant returns the grant, also when it is revoked or expired, or false
	// when it does not exist. The caller does not modify the grant's slices.
	GetGrant(ctx context.Context, id string) (Grant, bool, error)
}

// WithGrants makes the Requirer load the grants of delegated principals from s.
// Without it every delegated principal is refused.
func WithGrants(s GrantStore) RequirerOption {
	return func(r *Requirer) { r.grants = s }
}

// Delegated reports whether credentials of this kind act under a Grant instead
// of with the whole authority of their account.
func (k CredentialKind) Delegated() bool {
	return k == CredentialAPIKey || k == CredentialOAuthToken
}

// Grant returns the grant that Requirer.Delegate admitted the principal under.
// It is false for a principal that Delegate did not narrow.
func (p Principal) Grant() (Grant, bool) {
	if p.grant == nil {
		return Grant{}, false
	}
	return *p.grant, true
}

// AgentActionOrg returns the grant's organization for rate limiting, even on
// revocation or expiry. A missing grant gives zero. It does not authorize access.
func (r *Requirer) AgentActionOrg(ctx context.Context, p Principal) (int64, error) {
	grant, err := r.loadGrant(ctx, p)
	return grant.OrgID, err
}

func (r *Requirer) loadGrant(ctx context.Context, p Principal) (Grant, error) {
	var grant Grant
	if r.grants != nil {
		stored, found, err := r.grants.GetGrant(ctx, p.Credential.GrantID)
		if err != nil {
			return Grant{}, fmt.Errorf("access: load grant: %w", err)
		}
		if found {
			grant = stored
		}
	}
	return grant, nil
}

// DelegatedPermissions lists the grant and token overlap for discovery only.
// It checks no account permissions, records no denials and propagates store errors.
func (r *Requirer) DelegatedPermissions(ctx context.Context, p Principal) ([]string, error) {
	if !p.Credential.Kind.Delegated() {
		return nil, nil
	}
	g, err := r.loadGrant(ctx, p)
	if err != nil {
		return nil, err
	}
	return g.PermissionsFor(p, r.now()), nil
}

// PermissionsFor returns the grant and token overlap before account checks.
func (g Grant) PermissionsFor(p Principal, now time.Time) []string {
	return slices.DeleteFunc(slices.Clone(ListableConnectionPermissions), func(permission string) bool {
		return g.refusal(p, []string{permission}, now) != ""
	})
}

// Delegate limits a delegated principal to one permission on the grant's
// connections for this call. It leaves other principals unchanged. Grant
// refusals are recorded and return ErrForbidden; lookup errors propagate.
// The caller must still authorize the account on the connection.
func (r *Requirer) Delegate(ctx context.Context, p Principal, permission string) (Principal, error) {
	return r.delegate(ctx, p, []string{permission}, false)
}

// DelegateNative requires this credential's grant and token to allow conn:execute
// and the organization's explicit native execution opt-in. The caller must
// still authorize the exact permission on the selected connection.
func (r *Requirer) DelegateNative(ctx context.Context, p Principal) (Principal, error) {
	if !p.Credential.Kind.Delegated() {
		return Principal{}, ErrForbidden
	}
	return r.delegate(ctx, p, []string{PermConnExecute}, true)
}

// DelegateMetadata admits listing and schema reads when the grant and token
// share a listable permission. Use the result only for the account's existing
// metadata checks. Errors and non-delegated principals follow Delegate.
func (r *Requirer) DelegateMetadata(ctx context.Context, p Principal) (Principal, error) {
	return r.delegate(ctx, p, ListableConnectionPermissions, false)
}

// DelegateConnectionList checks the metadata grant and membership in its
// organization. It returns the scoped principal and grant for list filtering.
func (r *Requirer) DelegateConnectionList(ctx context.Context, p Principal) (Principal, Grant, error) {
	p, err := r.DelegateMetadata(ctx, p)
	if err != nil {
		return Principal{}, Grant{}, err
	}
	grant, ok := p.Grant()
	if !ok {
		return Principal{}, Grant{}, ErrForbidden
	}
	if _, err := r.Org(ctx, p, grant.OrgID); err != nil {
		return Principal{}, Grant{}, err
	}
	return p, grant, nil
}

// DiscoverConnectionList applies the same gate as DelegateConnectionList for
// optional tool discovery, without recording a denial for an unrequested action.
func (r *Requirer) DiscoverConnectionList(ctx context.Context, p Principal) (Principal, Grant, error) {
	discovery := *r
	discovery.denials = nil
	return discovery.DelegateConnectionList(ctx, p)
}

func (r *Requirer) delegate(ctx context.Context, p Principal, permissions []string, native bool) (Principal, error) {
	if !p.Credential.Kind.Delegated() {
		return p, nil
	}
	grant, err := r.loadGrant(ctx, p)
	if err != nil {
		return Principal{}, err
	}
	reason := grant.refusal(p, permissions, r.now())
	if reason == "" && native && !grant.Policy.NativeExecution {
		reason = "mcp_native_execution_disabled"
	}
	if reason != "" {
		return Principal{}, r.deny(ctx, ErrForbidden, Denial{Principal: p, OrgID: grant.OrgID, ResourceType: "org", ResourceID: grant.OrgID, Reason: reason})
	}
	p.grant = &grant
	p.OrgBinding = &grant.OrgID
	p.Ceiling = &ScopeSet{Permissions: slices.DeleteFunc(slices.Clone(permissions), func(permission string) bool {
		return !grant.Policy.allows(permission) || !p.Ceiling.Allows(permission)
	})}
	return p, nil
}

// GrantedConnection returns where a connection that the principal's grant selects
// is. It checks no permission, so authorize the principal on the result. A
// connection that the grant does not select is ErrForbidden, whether it exists or
// not.
func (r *Requirer) GrantedConnection(ctx context.Context, p Principal, connectionID int64) (ConnRef, error) {
	grant, _ := p.Grant()
	if reason := p.grantRefusal("connection", connectionID); reason != "" {
		return ConnRef{}, r.deny(ctx, ErrForbidden, Denial{Principal: p, OrgID: grant.OrgID, ResourceType: "connection", ResourceID: connectionID, Reason: reason})
	}
	conn, found, err := r.dir.GetConnection(ctx, connectionID)
	if err != nil {
		return ConnRef{}, err
	}
	if !found {
		return ConnRef{}, ErrNotFound
	}
	return ConnRef{OrgID: grant.OrgID, WorkspaceID: conn.WorkspaceID, ConnectionID: connectionID}, nil
}

// refusal returns why the grant does not admit p to any of the permissions, or "".
func (g Grant) refusal(p Principal, permissions []string, now time.Time) string {
	c := p.Credential
	switch {
	case !now.Before(c.ExpiresAt):
		return DenyReasonCredentialExpired
	case g.ID == "" || g.ID != c.GrantID || g.AccountID != p.Subject.ID || !g.issuedFor(c) || !g.wellFormed():
		return DenyReasonGrantInvalid
	case p.OrgBinding != nil && *p.OrgBinding != g.OrgID:
		return DenyReasonOrgBinding
	case g.RevokedAt != nil:
		return DenyReasonGrantRevoked
	case !now.Before(g.ExpiresAt):
		return DenyReasonGrantExpired
	}
	if reason := g.Policy.Refusal(g.CreatedAt, g.ExpiresAt); reason != "" {
		return reason
	}
	grant := ScopeSet{Permissions: g.Operations}
	token := ScopeSet{Permissions: c.Operations}
	if !slices.ContainsFunc(permissions, func(permission string) bool {
		return g.Policy.allows(permission) && grant.Allows(permission) && (c.Operations == nil || token.Allows(permission))
	}) {
		return DenyReasonGrantOperation
	}
	return ""
}

func (g Grant) issuedFor(c CredentialInfo) bool {
	return g.Resource != "" && g.Resource == c.Resource && g.ClientID == c.ClientID &&
		(g.ClientID != "") == (c.Kind == CredentialOAuthToken)
}

func (g Grant) wellFormed() bool {
	unknown := func(permission string) bool { return !slices.Contains(ListableConnectionPermissions, permission) }
	return g.OrgID != 0 && len(g.ConnectionIDs) > 0 && len(g.Operations) > 0 && !slices.ContainsFunc(g.Operations, unknown) &&
		g.MaxRows >= 0 && g.MaxBytes >= 0 && g.MaxDuration >= 0
}

// grantRefusal returns why a delegated principal may not use the resource, or
// "" when its grant selects it or the principal is not delegated.
func (p Principal) grantRefusal(resourceType string, resourceID int64) string {
	switch {
	case !p.Credential.Kind.Delegated():
		return ""
	case p.grant == nil:
		return DenyReasonNotDelegated
	case resourceType != "connection" || !slices.Contains(p.grant.ConnectionIDs, resourceID):
		return DenyReasonGrantResource
	}
	return ""
}
