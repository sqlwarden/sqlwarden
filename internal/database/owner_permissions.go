package database

import (
	"context"
	"slices"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/uptrace/bun"
)

// AccessActor is the account that takes access away from someone. An account
// that takes access from itself is not checked against Privileged.
type AccessActor struct {
	AccountID int64
	// Privileged lists the owner-level permissions the actor was authorized
	// for. The write also requires the actor's role bindings to grant them when
	// it runs, so a list that is out of date allows nothing extra.
	Privileged []string
}

// PrivilegedRemovalError reports a write that would take owner-level
// permissions from someone while the actor does not hold them. The write
// changed nothing.
type PrivilegedRemovalError struct {
	// Missing lists the permissions the actor does not hold.
	Missing []string
}

// Error implements [error].
func (e *PrivilegedRemovalError) Error() string {
	return "taking owner-level permissions requires the actor to hold them"
}

// requirePrivileged returns a PrivilegedRemovalError unless actor holds every
// permission in taken. Call it in the transaction that holds lockOrgOwners.
func (db *DB) requirePrivileged(ctx context.Context, tx bun.Tx, orgID int64, actor AccessActor, taken []string) error {
	if len(taken) == 0 {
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
	for _, permission := range taken {
		if !slices.Contains(held, permission) || !slices.Contains(actor.Privileged, permission) {
			missing = append(missing, permission)
		}
	}
	if len(missing) > 0 {
		return &PrivilegedRemovalError{Missing: missing}
	}
	return nil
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
