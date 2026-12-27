package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/uptrace/bun"
)

// ErrLastOrgOwner reports a write that would leave an organization without
// an account holding its builtin owner role.
var ErrLastOrgOwner = errors.New("organization must keep an owner")

// instanceAdminsLockID identifies the instance administrator set lock. It is
// distinct from setupLockID and migrationLockID.
const instanceAdminsLockID int64 = 7238105124099003

// WriteLock serializes the transactions that change one guarded set, so a
// check made after the change sees every change committed before it.
type WriteLock interface {
	// AccountTokens serializes personal access token creation for one account.
	AccountTokens(ctx context.Context, tx bun.Tx, accountID int64) error
	// OrgOwners blocks until tx holds the lock on orgID's owner set.
	OrgOwners(ctx context.Context, tx bun.Tx, orgID int64) error
	// InstanceAdmins blocks until tx holds the lock on the instance administrator
	// set.
	InstanceAdmins(ctx context.Context, tx bun.Tx) error
	// OrgMember reports whether accountID is a member of orgID and, when it
	// is, keeps the membership from being removed until tx ends.
	OrgMember(ctx context.Context, tx bun.Tx, orgID, accountID int64) (bool, error)
	// InstanceSettings blocks until tx holds the lock on the instance
	// settings row.
	InstanceSettings(ctx context.Context, tx bun.Tx) error
	// OrgSettings blocks until tx holds the lock on orgID's runtime settings,
	// whether or not its settings row exists yet.
	OrgSettings(ctx context.Context, tx bun.Tx, orgID int64) error

	// The methods below back a role grant or revoke: each reports whether its
	// row exists and, when it does, keeps it from being deleted (and, for Role
	// and Workspace, from being updated) until tx ends. A grant that does not
	// need OrgOwners takes OrgReference first, so it queues behind a
	// transaction holding OrgOwners instead of deadlocking with it on the
	// role_bindings foreign key check.

	// OrgReference reports whether orgID exists.
	OrgReference(ctx context.Context, tx bun.Tx, orgID int64) (bool, error)
	// Team reports whether teamID belongs to orgID.
	Team(ctx context.Context, tx bun.Tx, orgID, teamID int64) (bool, error)
	// Workspace reports whether workspaceID is owned by orgID.
	Workspace(ctx context.Context, tx bun.Tx, orgID, workspaceID int64) (bool, error)
	// Environment reports whether environmentID is inside workspaceID.
	Environment(ctx context.Context, tx bun.Tx, workspaceID, environmentID int64) (bool, error)
	// Connection reports whether connectionID is inside workspaceID.
	Connection(ctx context.Context, tx bun.Tx, workspaceID, connectionID int64) (bool, error)
	// RoleBinding returns bindingID of orgID and, when it exists, keeps it from
	// being deleted by another transaction until tx ends.
	RoleBinding(ctx context.Context, tx bun.Tx, orgID, bindingID int64) (RoleBinding, bool, error)
	// Role returns roleID of orgID without its permissions.
	Role(ctx context.Context, tx bun.Tx, orgID, roleID int64) (Role, bool, error)

	// ConnectionRow blocks until tx holds the lock on connectionID's row, so
	// a read of the row and its secrets after it sees every connection write
	// committed before it.
	ConnectionRow(ctx context.Context, tx bun.Tx, connectionID int64) error
}

// postgresWriteLock locks the organization row for its owner set, and takes a
// transaction-scoped advisory lock for the instance administrator set, which
// has no row that is always present. Under READ COMMITTED each statement after
// the lock sees what the previous holder committed.
type postgresWriteLock struct{}

// AccountTokens implements [WriteLock].
func (postgresWriteLock) AccountTokens(ctx context.Context, tx bun.Tx, accountID int64) error {
	_, err := tx.ExecContext(ctx, "SELECT id FROM accounts WHERE id = ? FOR NO KEY UPDATE", accountID)
	return err
}

// OrgOwners implements [WriteLock].
func (postgresWriteLock) OrgOwners(ctx context.Context, tx bun.Tx, orgID int64) error {
	if _, err := tx.ExecContext(ctx, "SELECT id FROM organizations WHERE id = ? FOR UPDATE", orgID); err != nil {
		return fmt.Errorf("lock organization owners: %w", err)
	}
	return nil
}

// InstanceAdmins implements [WriteLock].
func (postgresWriteLock) InstanceAdmins(ctx context.Context, tx bun.Tx) error {
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", instanceAdminsLockID); err != nil {
		return fmt.Errorf("lock instance admins: %w", err)
	}
	return nil
}

// OrgMember implements [WriteLock].
func (postgresWriteLock) OrgMember(ctx context.Context, tx bun.Tx, orgID, accountID int64) (bool, error) {
	return orgMemberExists(ctx, tx, orgID, accountID, " FOR SHARE")
}

// InstanceSettings implements [WriteLock].
func (postgresWriteLock) InstanceSettings(ctx context.Context, tx bun.Tx) error {
	if _, err := tx.ExecContext(ctx, "SELECT id FROM instance_settings WHERE id = 1 FOR UPDATE"); err != nil {
		return fmt.Errorf("lock instance settings: %w", err)
	}
	return nil
}

// OrgSettings locks the organization row, which exists before its settings
// row does. FOR NO KEY UPDATE still lets other transactions insert rows that
// reference the organization.
func (postgresWriteLock) OrgSettings(ctx context.Context, tx bun.Tx, orgID int64) error {
	if _, err := tx.ExecContext(ctx, "SELECT id FROM organizations WHERE id = ? FOR NO KEY UPDATE", orgID); err != nil {
		return fmt.Errorf("lock organization settings: %w", err)
	}
	return nil
}

// OrgReference takes the lock a role_bindings insert takes for its foreign
// key, which waits for OrgOwners but not for OrgSettings.
func (postgresWriteLock) OrgReference(ctx context.Context, tx bun.Tx, orgID int64) (bool, error) {
	return orgExists(ctx, tx, orgID, " FOR KEY SHARE")
}

// Team implements [WriteLock].
func (postgresWriteLock) Team(ctx context.Context, tx bun.Tx, orgID, teamID int64) (bool, error) {
	return teamExists(ctx, tx, orgID, teamID, " FOR SHARE")
}

// Workspace implements [WriteLock].
func (postgresWriteLock) Workspace(ctx context.Context, tx bun.Tx, orgID, workspaceID int64) (bool, error) {
	return orgWorkspaceExists(ctx, tx, orgID, workspaceID, " FOR SHARE")
}

// Environment implements [WriteLock].
func (postgresWriteLock) Environment(ctx context.Context, tx bun.Tx, workspaceID, environmentID int64) (bool, error) {
	return workspaceChildExists(ctx, tx, "environments", workspaceID, environmentID, " FOR SHARE")
}

// Connection implements [WriteLock].
func (postgresWriteLock) Connection(ctx context.Context, tx bun.Tx, workspaceID, connectionID int64) (bool, error) {
	return workspaceChildExists(ctx, tx, "connections", workspaceID, connectionID, " FOR SHARE")
}

// Role implements [WriteLock].
func (postgresWriteLock) Role(ctx context.Context, tx bun.Tx, orgID, roleID int64) (Role, bool, error) {
	return lockedRole(ctx, tx, orgID, roleID, " FOR SHARE")
}

// RoleBinding implements [WriteLock].
func (postgresWriteLock) RoleBinding(ctx context.Context, tx bun.Tx, orgID, bindingID int64) (RoleBinding, bool, error) {
	return lockedRoleBinding(ctx, tx, orgID, bindingID, " FOR UPDATE")
}

// ConnectionRow implements [WriteLock].
func (postgresWriteLock) ConnectionRow(ctx context.Context, tx bun.Tx, connectionID int64) error {
	if _, err := tx.ExecContext(ctx, "SELECT id FROM connections WHERE id = ? FOR UPDATE", connectionID); err != nil {
		return fmt.Errorf("lock connection: %w", err)
	}
	return nil
}

func orgMemberExists(ctx context.Context, tx bun.Tx, orgID, accountID int64, lockClause string) (bool, error) {
	return rowExists(ctx, tx, "SELECT account_id FROM org_members WHERE org_id = ? AND account_id = ?"+lockClause, orgID, accountID)
}

func orgExists(ctx context.Context, tx bun.Tx, orgID int64, lockClause string) (bool, error) {
	return rowExists(ctx, tx, "SELECT id FROM organizations WHERE id = ?"+lockClause, orgID)
}

func teamExists(ctx context.Context, tx bun.Tx, orgID, teamID int64, lockClause string) (bool, error) {
	return rowExists(ctx, tx, "SELECT id FROM teams WHERE id = ? AND org_id = ?"+lockClause, teamID, orgID)
}

func orgWorkspaceExists(ctx context.Context, tx bun.Tx, orgID, workspaceID int64, lockClause string) (bool, error) {
	return rowExists(ctx, tx, "SELECT id FROM workspaces WHERE id = ? AND owner_type = 'org' AND owner_id = ?"+lockClause, workspaceID, orgID)
}

// workspaceChildExists reads table, which is a constant table name, never
// caller input.
func workspaceChildExists(ctx context.Context, tx bun.Tx, table string, workspaceID, id int64, lockClause string) (bool, error) {
	return rowExists(ctx, tx, "SELECT id FROM "+table+" WHERE id = ? AND workspace_id = ?"+lockClause, id, workspaceID)
}

func lockedRole(ctx context.Context, tx bun.Tx, orgID, roleID int64, lockClause string) (Role, bool, error) {
	var role Role
	err := tx.NewRaw("SELECT id, org_id, workspace_id, name, scope_type, is_builtin FROM roles WHERE id = ? AND org_id = ?"+lockClause, roleID, orgID).Scan(ctx, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return Role{}, false, nil
	}
	if err != nil {
		return Role{}, false, err
	}
	return role, true, nil
}

func lockedRoleBinding(ctx context.Context, tx bun.Tx, orgID, bindingID int64, lockClause string) (RoleBinding, bool, error) {
	var binding RoleBinding
	err := tx.NewRaw("SELECT id, org_id, role_id FROM role_bindings WHERE id = ? AND org_id = ?"+lockClause, bindingID, orgID).Scan(ctx, &binding)
	if errors.Is(err, sql.ErrNoRows) {
		return RoleBinding{}, false, nil
	}
	if err != nil {
		return RoleBinding{}, false, err
	}
	return binding, true, nil
}

func rowExists(ctx context.Context, tx bun.Tx, query string, args ...any) (bool, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	found := rows.Next()
	return found, rows.Err()
}

// sqliteWriteLock normally takes no locks, and its existence checks are plain reads,
// for the same reason as sqliteSetupLock: SQLite admits one writer per file,
// and a transaction whose read snapshot is stale fails its first write
// instead of interleaving with another writer.
type sqliteWriteLock struct{}

// AccountTokens implements [WriteLock].
func (sqliteWriteLock) AccountTokens(ctx context.Context, tx bun.Tx, _ int64) error {
	// Reserve the writer before counting so the losing creator sees the cap
	// rather than trying to upgrade a stale read snapshot.
	_, err := tx.ExecContext(ctx, "UPDATE accounts SET id = id WHERE 0")
	return err
}

// OrgOwners implements [WriteLock].
func (sqliteWriteLock) OrgOwners(context.Context, bun.Tx, int64) error { return nil }

// InstanceAdmins implements [WriteLock].
func (sqliteWriteLock) InstanceAdmins(context.Context, bun.Tx) error { return nil }

// InstanceSettings implements [WriteLock].
func (sqliteWriteLock) InstanceSettings(context.Context, bun.Tx) error { return nil }

// ConnectionRow implements [WriteLock].
func (sqliteWriteLock) ConnectionRow(context.Context, bun.Tx, int64) error {
	return nil
}

// OrgSettings implements [WriteLock].
func (sqliteWriteLock) OrgSettings(ctx context.Context, tx bun.Tx, _ int64) error {
	// Reserve the writer before reading overrides, even when no settings row exists.
	_, err := tx.ExecContext(ctx, "UPDATE organizations SET id = id WHERE 0")
	return err
}

// OrgMember implements [WriteLock].
func (sqliteWriteLock) OrgMember(ctx context.Context, tx bun.Tx, orgID, accountID int64) (bool, error) {
	return orgMemberExists(ctx, tx, orgID, accountID, "")
}

// OrgReference implements [WriteLock].
func (sqliteWriteLock) OrgReference(ctx context.Context, tx bun.Tx, orgID int64) (bool, error) {
	return orgExists(ctx, tx, orgID, "")
}

// Team implements [WriteLock].
func (sqliteWriteLock) Team(ctx context.Context, tx bun.Tx, orgID, teamID int64) (bool, error) {
	return teamExists(ctx, tx, orgID, teamID, "")
}

// Workspace implements [WriteLock].
func (sqliteWriteLock) Workspace(ctx context.Context, tx bun.Tx, orgID, workspaceID int64) (bool, error) {
	return orgWorkspaceExists(ctx, tx, orgID, workspaceID, "")
}

// Environment implements [WriteLock].
func (sqliteWriteLock) Environment(ctx context.Context, tx bun.Tx, workspaceID, environmentID int64) (bool, error) {
	return workspaceChildExists(ctx, tx, "environments", workspaceID, environmentID, "")
}

// Connection implements [WriteLock].
func (sqliteWriteLock) Connection(ctx context.Context, tx bun.Tx, workspaceID, connectionID int64) (bool, error) {
	return workspaceChildExists(ctx, tx, "connections", workspaceID, connectionID, "")
}

// Role implements [WriteLock].
func (sqliteWriteLock) Role(ctx context.Context, tx bun.Tx, orgID, roleID int64) (Role, bool, error) {
	return lockedRole(ctx, tx, orgID, roleID, "")
}

// RoleBinding implements [WriteLock].
func (sqliteWriteLock) RoleBinding(ctx context.Context, tx bun.Tx, orgID, bindingID int64) (RoleBinding, bool, error) {
	return lockedRoleBinding(ctx, tx, orgID, bindingID, "")
}

func (db *DB) writeLock() (WriteLock, error) {
	locks, err := driverLocksFor(db.driver)
	if err != nil {
		return nil, err
	}
	return locks.write, nil
}

// lockOrgOwners takes the owner set lock of orgID inside tx. Take it before
// the writes whose result requireOrgOwner checks.
func (db *DB) lockOrgOwners(ctx context.Context, tx bun.Tx, orgID int64) error {
	lock, err := db.writeLock()
	if err != nil {
		return err
	}
	return lock.OrgOwners(ctx, tx, orgID)
}

// requireOrgOwner returns ErrLastOrgOwner when no account holds an unexpired
// binding of orgID's builtin owner role on the organization. An organization
// without a builtin owner role is not checked. Call it inside the transaction
// that holds lockOrgOwners, after the writes.
func (db *DB) requireOrgOwner(ctx context.Context, exec bun.IDB, orgID int64) error {
	var ownerRoleIDs []int64
	if err := exec.NewSelect().TableExpr("roles").Column("id").
		Where("org_id = ? AND workspace_id IS NULL AND name = ? AND is_builtin = ?", orgID, access.BuiltinOrgOwnerRole, true).
		Scan(ctx, &ownerRoleIDs); err != nil {
		return err
	}
	if len(ownerRoleIDs) == 0 {
		return nil
	}
	n, err := exec.NewSelect().TableExpr("role_bindings").
		Where("org_id = ? AND role_id IN (?) AND subject_type = 'account' AND resource_type = 'org' AND resource_id = ?", orgID, bun.List(ownerRoleIDs), orgID).
		Where("(expires_at IS NULL OR expires_at > ?)", time.Now()).
		Count(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrLastOrgOwner
	}
	return nil
}

// UnbindRoleKeepingOrgOwner deletes a role binding. It changes nothing and
// returns ErrLastOrgOwner when that would leave the organization without an
// owner, or a PrivilegedChangeError when the role grants owner-level permissions
// that actor does not hold. Unlike a removal, this also covers the actor's own
// binding, which counts as held, and an expired one. A binding that is already
// gone is not an error.
func (db *DB) UnbindRoleKeepingOrgOwner(ctx context.Context, bindingID, orgID int64, actor AccessActor) error {
	lock, err := db.writeLock()
	if err != nil {
		return err
	}
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lock.OrgOwners(ctx, tx, orgID); err != nil {
			return err
		}
		// The binding before its role, in the order DeleteWorkspace deletes
		// them.
		binding, found, err := lock.RoleBinding(ctx, tx, orgID, bindingID)
		if err != nil {
			return err
		}
		if found {
			privileged, err := db.rolePrivileged(ctx, tx, orgID, binding.RoleID)
			if err != nil {
				return err
			}
			if err := db.requirePrivileged(ctx, tx, orgID, actor, privileged); err != nil {
				return err
			}
		}
		if _, err := tx.NewDelete().TableExpr("role_bindings").Where("id = ? AND org_id = ?", bindingID, orgID).Exec(ctx); err != nil {
			return err
		}
		return db.requireOrgOwner(ctx, tx, orgID)
	})
}

// ReplaceOrgMemberBuiltinRole deletes the account's organization bindings to
// replacedRoleIDs and binds roleID on the organization, granted by actor.
// It returns the member as saved. It changes nothing and returns
// ErrLastOrgOwner when the replacement would leave the organization without an
// owner, ErrNotOrgMember when the account does not belong to it, or a
// PrivilegedChangeError when the replacement would give owner-level permissions
// that actor does not hold, or take them from someone else. The caller drops
// cached policy.
func (db *DB) ReplaceOrgMemberBuiltinRole(ctx context.Context, orgID, accountID, roleID int64, replacedRoleIDs []int64, actor AccessActor) (OrgMemberListItem, error) {
	var member OrgMemberListItem
	err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := db.lockOrgOwners(ctx, tx, orgID); err != nil {
			return err
		}
		if err := db.replaceOrgBindings(ctx, tx, orgID, accountID, roleID, replacedRoleIDs, actor); err != nil {
			return err
		}
		binding := RoleBinding{
			OrgID:        orgID,
			RoleID:       roleID,
			SubjectType:  "account",
			SubjectID:    accountID,
			ResourceType: "org",
			ResourceID:   orgID,
			CreatedBy:    &actor.AccountID,
			CreatedAt:    time.Now(),
		}
		if _, err := tx.NewInsert().Model(&binding).Ignore().Exec(ctx); err != nil {
			return err
		}
		if err := db.requireOrgOwner(ctx, tx, orgID); err != nil {
			return err
		}
		saved, found, err := getOrgMember(ctx, tx, orgID, accountID)
		if err != nil {
			return err
		}
		if !found {
			return ErrNotOrgMember
		}
		member = saved
		return nil
	})
	if err != nil {
		return OrgMemberListItem{}, err
	}
	return member, nil
}

// replaceOrgBindings deletes the account's organization bindings to
// replacedRoleIDs, which roleID takes the place of. It returns a
// PrivilegedChangeError when actor does not hold an owner-level permission that
// the account gains, or that someone else loses.
func (db *DB) replaceOrgBindings(ctx context.Context, tx bun.Tx, orgID, accountID, roleID int64, replacedRoleIDs []int64, actor AccessActor) error {
	granted, err := db.rolePrivileged(ctx, tx, orgID, roleID)
	if err != nil {
		return err
	}
	var replaced []RoleBinding
	if len(replacedRoleIDs) > 0 {
		if err := tx.NewSelect().Model(&replaced).
			Where("org_id = ? AND subject_type = ? AND subject_id = ? AND resource_type = ? AND resource_id = ? AND role_id IN (?)",
				orgID, "account", accountID, "org", orgID, bun.List(replacedRoleIDs)).
			Scan(ctx); err != nil {
			return err
		}
	}
	// Replacing a binding that expires with one that does not is a gain, so kept
	// lists only what the account holds without an end.
	var kept, taken []string
	for _, binding := range replaced {
		if binding.ExpiresAt != nil && !time.Now().Before(*binding.ExpiresAt) {
			continue
		}
		permissions, err := db.rolePrivileged(ctx, tx, orgID, binding.RoleID)
		if err != nil {
			return err
		}
		if binding.ExpiresAt == nil {
			kept = append(kept, permissions...)
		}
		if actor.AccountID != accountID {
			taken = append(taken, without(permissions, granted)...)
		}
	}
	changed := append(without(granted, kept), taken...)
	slices.Sort(changed)
	if err := db.requirePrivileged(ctx, tx, orgID, actor, slices.Compact(changed)); err != nil {
		return err
	}
	if len(replaced) == 0 {
		return nil
	}
	_, err = tx.NewDelete().Model(&replaced).WherePK().Exec(ctx)
	return err
}
