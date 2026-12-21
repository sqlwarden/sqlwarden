package database

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/uptrace/bun"
)

// sqlFragment is a piece of raw SQL with the arguments of its placeholders in
// order, so a query assembled from fragments keeps every argument next to the
// text that binds it.
type sqlFragment struct {
	text string
	args []any
}

func fragment(text string, args ...any) sqlFragment {
	return sqlFragment{text: text, args: args}
}

func concatFragments(parts ...sqlFragment) sqlFragment {
	var text strings.Builder
	var args []any
	for _, part := range parts {
		text.WriteString(part.text)
		args = append(args, part.args...)
	}
	return sqlFragment{text: text.String(), args: args}
}

// permissionMatch selects the permissions a binding must hold: every
// permission starting with one of prefixes, or exactly one of names.
type permissionMatch struct {
	prefixes []string
	names    []string
}

// containerConnectionPermissions make a workspace or environment visible
// through a connection grant: the listable set, plus conn:create so a
// principal can reach the place to create a connection before any exists.
var containerConnectionPermissions = append(slices.Clone(access.ListableConnectionPermissions), access.PermConnCreate)

var (
	workspaceDiscoveryPermissions   = permissionMatch{prefixes: []string{"ws:", "wsfile:", "env:", "policy:"}, names: containerConnectionPermissions}
	environmentDiscoveryPermissions = permissionMatch{prefixes: []string{"env:"}, names: containerConnectionPermissions}
	connectionDiscoveryPermissions  = permissionMatch{names: access.ListableConnectionPermissions}
)

// discovery builds the role binding predicates that decide which resources
// an account can discover in an organization. It applies role binding expiry
// and the access.DiscoveryScope permission limit, so a discovered resource is
// one the Requirer would also admit.
type discovery struct {
	accountID int64
	orgID     int64
	scope     access.DiscoveryScope
}

func newDiscovery(accountID, orgID int64, scope access.DiscoveryScope) discovery {
	if scope.Now.IsZero() {
		scope.Now = time.Now()
	}
	return discovery{accountID: accountID, orgID: orgID, scope: scope}
}

// principals declares the my_teams, my_org_memberships, and
// my_workspace_memberships CTEs that bindingExists matches subjects against.
func (d discovery) principals() sqlFragment {
	return fragment(`
WITH my_teams AS (
    SELECT team_id FROM team_members WHERE account_id = ?
),
my_org_memberships AS (
    SELECT org_id FROM org_members WHERE account_id = ?
),
my_workspace_memberships AS (
    SELECT wm.workspace_id
    FROM workspace_members wm
    JOIN workspaces wm_w ON wm_w.id = wm.workspace_id
    JOIN org_members wm_om ON wm_om.org_id = wm_w.owner_id AND wm_om.account_id = wm.account_id
    WHERE wm.account_id = ? AND wm_w.owner_type = 'org' AND wm_w.owner_id = ?
  UNION
    SELECT wt.workspace_id
    FROM workspace_teams wt
    JOIN team_members tm ON tm.team_id = wt.team_id
    JOIN workspaces wt_w ON wt_w.id = wt.workspace_id
    JOIN org_members wt_om ON wt_om.org_id = wt_w.owner_id AND wt_om.account_id = tm.account_id
    WHERE tm.account_id = ? AND wt_w.owner_type = 'org' AND wt_w.owner_id = ?
)`, d.accountID, d.accountID, d.accountID, d.orgID, d.accountID, d.orgID)
}

// bindingExists is an EXISTS predicate for a live role binding of the account
// on resourceType/resourceID whose role holds a permission starting with one
// of match. alias must be unique within the query.
func (d discovery) bindingExists(alias, resourceType string, resourceID sqlFragment, match permissionMatch) sqlFragment {
	role, permission := alias+"_role", alias+"_perm"
	matches := make([]string, 0, len(match.prefixes)+len(match.names))
	for _, prefix := range match.prefixes {
		matches = append(matches, fmt.Sprintf("%s.permission LIKE '%s%%'", permission, prefix))
	}
	for _, name := range match.names {
		matches = append(matches, fmt.Sprintf("%s.permission = '%s'", permission, name))
	}
	ceiling := fragment("")
	if d.scope.Permissions != nil {
		ceiling = fragment(fmt.Sprintf("\n      AND %s.permission IN (?)", permission), bun.List(d.scope.Permissions))
	}
	return concatFragments(
		fragment(fmt.Sprintf(`EXISTS (
    SELECT 1
    FROM role_bindings %[1]s
    JOIN roles %[2]s ON %[2]s.id = %[1]s.role_id
    JOIN role_permissions %[3]s ON %[3]s.role_id = %[1]s.role_id
    WHERE %[1]s.org_id = ?
      AND %[1]s.resource_type = '%[4]s' AND %[1]s.resource_id = `, alias, role, permission, resourceType), d.orgID),
		resourceID,
		fragment(fmt.Sprintf(`
      AND (%[1]s.expires_at IS NULL OR %[1]s.expires_at > ?)
      AND (%[2]s)`, alias, strings.Join(matches, " OR ")), d.scope.Now),
		ceiling,
		fragment(fmt.Sprintf(`
      AND (
        (%[1]s.subject_type = 'account' AND %[1]s.subject_id = ?)
        OR (%[1]s.subject_type = 'team' AND %[1]s.subject_id IN (SELECT team_id FROM my_teams))
        OR (%[1]s.subject_type = 'org_members' AND %[1]s.subject_id IN (SELECT org_id FROM my_org_memberships))
        OR (%[1]s.subject_type = 'workspace_members' AND %[1]s.subject_id IN (SELECT workspace_id FROM my_workspace_memberships))
      )
)`, alias), d.accountID),
	)
}

// workspaceVisible reports whether the workspace w is discoverable: through
// access to it or its organization, or propagated up from an accessible
// environment or connection inside it.
func (d discovery) workspaceVisible() sqlFragment {
	return concatFragments(
		fragment("(\n    "),
		d.bindingExists("org_rb", "org", fragment("?", d.orgID), workspaceDiscoveryPermissions),
		fragment("\n    OR "),
		d.bindingExists("ws_rb", "workspace", fragment("w.id"), workspaceDiscoveryPermissions),
		fragment(`
    OR EXISTS (
        SELECT 1
        FROM environments e
        WHERE e.workspace_id = w.id
          AND `),
		d.bindingExists("env_rb", "environment", fragment("e.id"), environmentDiscoveryPermissions),
		fragment(`
    )
    OR EXISTS (
        SELECT 1
        FROM connections c
        WHERE c.workspace_id = w.id
          AND `),
		d.bindingExists("conn_rb", "connection", fragment("c.id"), connectionDiscoveryPermissions),
		fragment("\n    )\n)"),
	)
}

// environmentVisible reports whether the environment e of workspaceID is
// discoverable: through access to it or an ancestor, or propagated up from an
// accessible connection inside it.
func (d discovery) environmentVisible(workspaceID int64) sqlFragment {
	return concatFragments(
		fragment("(\n    "),
		d.bindingExists("org_rb", "org", fragment("?", d.orgID), environmentDiscoveryPermissions),
		fragment("\n    OR "),
		d.bindingExists("ws_rb", "workspace", fragment("?", workspaceID), environmentDiscoveryPermissions),
		fragment("\n    OR "),
		d.bindingExists("env_rb", "environment", fragment("e.id"), environmentDiscoveryPermissions),
		fragment(`
    OR EXISTS (
        SELECT 1
        FROM connections c
        WHERE c.environment_id = e.id
          AND `),
		d.bindingExists("conn_rb", "connection", fragment("c.id"), connectionDiscoveryPermissions),
		fragment("\n    )\n)"),
	)
}

// connectionVisible reports whether the connection c of workspaceID is
// discoverable through access to it or an ancestor.
func (d discovery) connectionVisible(workspaceID int64) sqlFragment {
	return concatFragments(
		fragment("(\n    "),
		d.bindingExists("org_rb", "org", fragment("?", d.orgID), connectionDiscoveryPermissions),
		fragment("\n    OR "),
		d.bindingExists("ws_rb", "workspace", fragment("?", workspaceID), connectionDiscoveryPermissions),
		fragment("\n    OR "),
		d.bindingExists("env_rb", "environment", fragment("c.environment_id"), connectionDiscoveryPermissions),
		fragment("\n    OR "),
		d.bindingExists("conn_rb", "connection", fragment("c.id"), connectionDiscoveryPermissions),
		fragment("\n)"),
	)
}
