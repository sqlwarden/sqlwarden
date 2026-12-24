package database

import (
	"context"
	"slices"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/uptrace/bun"
)

// AccessActor is the account that gives access to someone or takes it away. An
// account that removes itself from the organization or a team, or lowers its own
// role, is not checked against Privileged.
type AccessActor struct {
	AccountID int64
	// Privileged lists the owner-level permissions the actor was authorized
	// for. The write also requires the actor's role bindings to grant them when
	// it runs, so a list that is out of date allows nothing extra.
	Privileged []string
}

// PrivilegedChangeError reports a write that would give owner-level
// permissions to someone, or take them away, while the actor does not hold
// them. The write changed nothing.
type PrivilegedChangeError struct {
	// Missing lists the permissions the actor does not hold.
	Missing []string
}

// Error implements [error].
func (e *PrivilegedChangeError) Error() string {
	return "changing owner-level permissions requires the actor to hold them"
}

// requirePrivileged returns a PrivilegedChangeError unless actor holds every
// permission in changed. Call it in the transaction that holds lockOrgOwners,
// before a write that may take a permission from the actor itself.
func (db *DB) requirePrivileged(ctx context.Context, tx bun.Tx, orgID int64, actor AccessActor, changed []string) error {
	if len(changed) == 0 {
		return nil
	}
	var teamIDs []int64
	if err := tx.NewSelect().TableExpr("team_members AS tm").ColumnExpr("tm.team_id").
		Join("JOIN teams AS t ON t.id = tm.team_id").
		Where("tm.account_id = ? AND t.org_id = ?", actor.AccountID, orgID).
		Scan(ctx, &teamIDs); err != nil {
		return err
	}
	member, err := orgMemberExists(ctx, tx, orgID, actor.AccountID, "")
	if err != nil {
		return err
	}
	held, err := db.accountPrivileged(ctx, tx, orgID, actor.AccountID, teamIDs, member)
	if err != nil {
		return err
	}
	var missing []string
	for _, permission := range changed {
		if !slices.Contains(held, permission) || !slices.Contains(actor.Privileged, permission) {
			missing = append(missing, permission)
		}
	}
	if len(missing) > 0 {
		return &PrivilegedChangeError{Missing: missing}
	}
	return nil
}

// PrivilegedRoleChange returns the owner-level permissions that a custom role
// gains or loses when its permissions change from before to after.
func PrivilegedRoleChange(before, after []string) []string {
	had := Role{Permissions: before}.PrivilegedPermissions()
	has := Role{Permissions: after}.PrivilegedPermissions()
	return append(without(had, has), without(has, had)...)
}

// without returns the permissions that are not in excluded.
func without(permissions, excluded []string) []string {
	var out []string
	for _, permission := range permissions {
		if !slices.Contains(excluded, permission) {
			out = append(out, permission)
		}
	}
	return out
}

// ChangeRolePermissions runs write, which creates or updates a custom role, in
// one transaction. before and after are the permissions of the role; before is
// empty for a new role. When the role gains or loses an owner-level permission,
// the transaction first takes the owner set lock, and a PrivilegedChangeError is
// returned instead of running write unless actor holds each of them. Other role
// changes do not take that lock.
func (db *DB) ChangeRolePermissions(ctx context.Context, orgID int64, actor AccessActor, before, after []string, write func(ctx context.Context, tx bun.Tx) error) error {
	privileged := PrivilegedRoleChange(before, after)
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if len(privileged) > 0 {
			if err := db.lockOrgOwners(ctx, tx, orgID); err != nil {
				return err
			}
			if err := db.requirePrivileged(ctx, tx, orgID, actor, privileged); err != nil {
				return err
			}
		}
		return write(ctx, tx)
	})
}

// LockOrgReference takes the lock on the organization that inserting a row
// that references it needs. Take it before the insert when the row also has a
// unique key: a transaction that inserts first and then waits for a holder of
// the owner set lock deadlocks when that holder writes the same key.
func (db *DB) LockOrgReference(ctx context.Context, tx bun.Tx, orgID int64) error {
	lock, err := db.writeLock()
	if err != nil {
		return err
	}
	_, err = lock.OrgReference(ctx, tx, orgID)
	return err
}

// accountPrivileged returns the owner-level permissions that role bindings on
// the organization give the account directly, through teamIDs, and, for a
// member, through a role bound to all members.
func (db *DB) accountPrivileged(ctx context.Context, tx bun.Tx, orgID, accountID int64, teamIDs []int64, member bool) ([]string, error) {
	return db.boundPrivileged(ctx, tx, orgID, func(q *bun.SelectQuery) *bun.SelectQuery {
		q = q.Where("subject_type = ? AND subject_id = ?", access.SubjectTypeAccount, accountID)
		if len(teamIDs) > 0 {
			q = q.WhereOr("subject_type = ? AND subject_id IN (?)", access.SubjectTypeTeam, bun.List(teamIDs))
		}
		if member {
			q = q.WhereOr("subject_type = ? AND subject_id = ?", access.SubjectTypeOrgMembers, orgID)
		}
		return q
	})
}

func (db *DB) teamPrivileged(ctx context.Context, tx bun.Tx, orgID, teamID int64) ([]string, error) {
	return db.boundPrivileged(ctx, tx, orgID, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("subject_type = ? AND subject_id = ?", access.SubjectTypeTeam, teamID)
	})
}

// boundPrivileged returns the owner-level permissions granted by the unexpired
// role bindings on the organization that subjects selects.
func (db *DB) boundPrivileged(ctx context.Context, tx bun.Tx, orgID int64, subjects func(*bun.SelectQuery) *bun.SelectQuery) ([]string, error) {
	var roleIDs []int64
	if err := tx.NewSelect().TableExpr("role_bindings").ColumnExpr("DISTINCT role_id").
		Where("org_id = ? AND resource_type = 'org' AND resource_id = ?", orgID, orgID).
		Where("(expires_at IS NULL OR expires_at > ?)", time.Now()).
		WhereGroup(" AND ", subjects).
		OrderExpr("role_id").
		Scan(ctx, &roleIDs); err != nil {
		return nil, err
	}
	var privileged []string
	for _, roleID := range roleIDs {
		permissions, err := db.rolePrivileged(ctx, tx, orgID, roleID)
		if err != nil {
			return nil, err
		}
		for _, permission := range permissions {
			if !slices.Contains(privileged, permission) {
				privileged = append(privileged, permission)
			}
		}
	}
	return privileged, nil
}

// rolePrivileged returns the owner-level permissions of the role. It locks the
// role row, so a role update in progress is waited for and a later one waits
// until tx ends.
func (db *DB) rolePrivileged(ctx context.Context, tx bun.Tx, orgID, roleID int64) ([]string, error) {
	lock, err := db.writeLock()
	if err != nil {
		return nil, err
	}
	role, found, err := lock.Role(ctx, tx, orgID, roleID)
	if err != nil || !found {
		return nil, err
	}
	if err := tx.NewSelect().TableExpr("role_permissions").Column("permission").
		Where("role_id = ?", roleID).Scan(ctx, &role.Permissions); err != nil {
		return nil, err
	}
	return role.PrivilegedPermissions(), nil
}
