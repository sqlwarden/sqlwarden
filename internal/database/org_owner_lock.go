package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/uptrace/bun"
)

// ErrLastOrgOwner reports a write that would leave an organization without
// an account holding its builtin owner role.
var ErrLastOrgOwner = errors.New("organization must keep an owner")

// instanceAdminsLockID identifies the instance admin set lock. It is distinct
// from setupLockID and migrationLockID.
const instanceAdminsLockID int64 = 7238105124099003

// WriteLock serializes the transactions that change one guarded set, so a
// check made after the change sees every change committed before it.
type WriteLock interface {
	// OrgOwners blocks until tx holds the lock on orgID's owner set.
	OrgOwners(ctx context.Context, tx bun.Tx, orgID int64) error
	// InstanceAdmins blocks until tx holds the lock on the instance admin set.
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
}

// postgresWriteLock locks the organization row for its owner set, and takes a
// transaction-scoped advisory lock for the instance admin set, which has no
// row that is always present. Under READ COMMITTED each statement after the
// lock sees what the previous holder committed.
type postgresWriteLock struct{}

func (postgresWriteLock) OrgOwners(ctx context.Context, tx bun.Tx, orgID int64) error {
	if _, err := tx.ExecContext(ctx, "SELECT id FROM organizations WHERE id = ? FOR UPDATE", orgID); err != nil {
		return fmt.Errorf("lock organization owners: %w", err)
	}
	return nil
}

func (postgresWriteLock) InstanceAdmins(ctx context.Context, tx bun.Tx) error {
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", instanceAdminsLockID); err != nil {
		return fmt.Errorf("lock instance admins: %w", err)
	}
	return nil
}

func (postgresWriteLock) OrgMember(ctx context.Context, tx bun.Tx, orgID, accountID int64) (bool, error) {
	return orgMemberExists(ctx, tx, orgID, accountID, " FOR SHARE")
}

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

func orgMemberExists(ctx context.Context, tx bun.Tx, orgID, accountID int64, lockClause string) (bool, error) {
	rows, err := tx.QueryContext(ctx, "SELECT account_id FROM org_members WHERE org_id = ? AND account_id = ?"+lockClause, orgID, accountID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	found := rows.Next()
	return found, rows.Err()
}

// sqliteWriteLock is a no-op for the same reason as sqliteSetupLock: SQLite
// admits one writer per file, and a transaction whose read snapshot is stale
// fails its first write instead of interleaving with another writer.
type sqliteWriteLock struct{}

func (sqliteWriteLock) OrgOwners(context.Context, bun.Tx, int64) error { return nil }
func (sqliteWriteLock) InstanceAdmins(context.Context, bun.Tx) error   { return nil }
func (sqliteWriteLock) InstanceSettings(context.Context, bun.Tx) error { return nil }
func (sqliteWriteLock) OrgSettings(context.Context, bun.Tx, int64) error {
	return nil
}
func (sqliteWriteLock) OrgMember(ctx context.Context, tx bun.Tx, orgID, accountID int64) (bool, error) {
	return orgMemberExists(ctx, tx, orgID, accountID, "")
}

func (db *DB) writeLock() (WriteLock, error) {
	locks, err := driverLocksFor(db.driver)
	if err != nil {
		return nil, err
	}
	return locks.write, nil
}

// LockOrgOwners takes the owner set lock of orgID inside tx. Take it before
// the writes whose result requireOrgOwner checks.
func (db *DB) LockOrgOwners(ctx context.Context, tx bun.Tx, orgID int64) error {
	lock, err := db.writeLock()
	if err != nil {
		return err
	}
	return lock.OrgOwners(ctx, tx, orgID)
}

// RequireOrgOwner returns ErrLastOrgOwner when no account holds an unexpired
// binding of orgID's builtin owner role on the organization. An organization
// without a builtin owner role is not checked. Call it inside the transaction
// that holds LockOrgOwners, after the writes.
func (db *DB) RequireOrgOwner(ctx context.Context, exec bun.IDB, orgID int64) error {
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

// UnbindRoleKeepingOrgOwner deletes a role binding unless that leaves the
// organization without an owner.
func (db *DB) UnbindRoleKeepingOrgOwner(ctx context.Context, bindingID, orgID int64) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := db.LockOrgOwners(ctx, tx, orgID); err != nil {
			return err
		}
		if _, err := tx.NewDelete().TableExpr("role_bindings").Where("id = ? AND org_id = ?", bindingID, orgID).Exec(ctx); err != nil {
			return err
		}
		return db.RequireOrgOwner(ctx, tx, orgID)
	})
}
