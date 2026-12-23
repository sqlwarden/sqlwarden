package database

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/uptrace/bun"
)

// ErrGrantTargetNotFound reports a role grant whose subject, resource, or
// role no longer exists, or no longer belongs where the grant names it.
var ErrGrantTargetNotFound = errors.New("role grant subject, resource, or role not found")

// PrivilegedPermissions returns the owner-level permissions the role grants.
// Only an actor who already holds each of them may grant or revoke the role,
// or add them to or remove them from a custom role.
func (r Role) PrivilegedPermissions() []string {
	protected := make([]string, 0, 2)
	add := func(permission string) {
		if !slices.Contains(protected, permission) {
			protected = append(protected, permission)
		}
	}
	for _, permission := range r.Permissions {
		switch permission {
		case access.PermOrgDelete, access.PermOrgTransferOwnership:
			add(permission)
		}
	}
	if r.IsBuiltin && r.Name == access.BuiltinOrgOwnerRole && r.ScopeType == "org" && r.WorkspaceID == nil {
		add(access.PermOrgDelete)
		add(access.PermOrgTransferOwnership)
	}
	return protected
}

// RoleGrant names a role binding to create and the checks it must still pass
// when the binding is written.
type RoleGrant struct {
	OrgID int64
	// WorkspaceID is zero for a grant on the organization itself.
	WorkspaceID  int64
	RoleID       int64
	SubjectType  string
	SubjectID    int64
	ResourceType string
	ResourceID   int64
	GrantedBy    int64
	// Privileged is the role's owner-level permission set the grantor was
	// authorized against. When it is not empty, GrantedBy must still hold each
	// of them when the binding is written.
	Privileged []string
}

// GrantRoleChecked binds the role to the subject on the resource and reports
// whether a new binding was created; an identical binding is kept. In the
// same transaction, under the driver's WriteLock, it re-checks that the
// subject still belongs to the organization (or is the workspace's members),
// that the resource is still the organization or inside the workspace, and
// that the role still has the grant's scope. A failed check returns
// ErrGrantTargetNotFound. A role whose owner-level permissions no longer
// equal g.Privileged returns access.ErrRoleChanged. The locks keep a
// concurrent removal of any of them from committing before the binding does,
// so the removal also removes the binding.
//
// A role with owner-level permissions is granted under the owner set lock. The
// grant returns a PrivilegedChangeError when g.GrantedBy no longer holds each of
// them. Other grants do not take that lock.
func (db *DB) GrantRoleChecked(ctx context.Context, g RoleGrant) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	lock, err := db.writeLock()
	if err != nil {
		return false, err
	}
	created := false
	err = db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// Before checkGrantTargets, whose weaker lock on the organization
		// could deadlock when it is raised to this one.
		if len(g.Privileged) > 0 {
			if err := lock.OrgOwners(ctx, tx, g.OrgID); err != nil {
				return err
			}
		}
		if err := checkGrantTargets(ctx, tx, lock, g); err != nil {
			return err
		}
		if err := checkGrantRole(ctx, tx, lock, g); err != nil {
			return err
		}
		if err := db.requirePrivileged(ctx, tx, g.OrgID, AccessActor{AccountID: g.GrantedBy, Privileged: g.Privileged}, g.Privileged); err != nil {
			return err
		}
		binding := RoleBinding{
			OrgID:        g.OrgID,
			RoleID:       g.RoleID,
			SubjectType:  g.SubjectType,
			SubjectID:    g.SubjectID,
			ResourceType: g.ResourceType,
			ResourceID:   g.ResourceID,
			CreatedAt:    time.Now(),
		}
		if g.GrantedBy > 0 {
			binding.CreatedBy = &g.GrantedBy
		}
		res, err := tx.NewInsert().Model(&binding).Ignore().Exec(ctx)
		if err != nil {
			return err
		}
		created, err = rowsChanged(res)
		return err
	})
	return created, err
}

func checkGrantTargets(ctx context.Context, tx bun.Tx, lock WriteLock, g RoleGrant) error {
	ok, err := lock.OrgReference(ctx, tx, g.OrgID)
	if err != nil || !ok {
		return grantCheck(ok, err)
	}
	switch g.SubjectType {
	case access.SubjectTypeAccount:
		ok, err = lock.OrgMember(ctx, tx, g.OrgID, g.SubjectID)
	case access.SubjectTypeTeam:
		ok, err = lock.Team(ctx, tx, g.OrgID, g.SubjectID)
	case access.SubjectTypeOrgMembers:
		ok = g.SubjectID == g.OrgID
	case access.SubjectTypeWorkspaceMembers:
		ok = g.WorkspaceID != 0 && g.SubjectID == g.WorkspaceID
	default:
		ok = false
	}
	if err != nil || !ok {
		return grantCheck(ok, err)
	}

	if g.WorkspaceID == 0 {
		return grantCheck(g.ResourceType == "org" && g.ResourceID == g.OrgID, nil)
	}
	ok, err = lock.Workspace(ctx, tx, g.OrgID, g.WorkspaceID)
	if err != nil || !ok {
		return grantCheck(ok, err)
	}
	switch g.ResourceType {
	case "workspace":
		ok = g.ResourceID == g.WorkspaceID
	case "environment":
		ok, err = lock.Environment(ctx, tx, g.WorkspaceID, g.ResourceID)
	case "connection":
		ok, err = lock.Connection(ctx, tx, g.WorkspaceID, g.ResourceID)
	default:
		ok = false
	}
	return grantCheck(ok, err)
}

func checkGrantRole(ctx context.Context, tx bun.Tx, lock WriteLock, g RoleGrant) error {
	role, found, err := lock.Role(ctx, tx, g.OrgID, g.RoleID)
	if err != nil || !found {
		return grantCheck(found, err)
	}
	if role.ScopeType != g.ResourceType {
		return ErrGrantTargetNotFound
	}
	if role.WorkspaceID != nil && (g.WorkspaceID == 0 || *role.WorkspaceID != g.WorkspaceID) {
		return ErrGrantTargetNotFound
	}
	if err := tx.NewSelect().TableExpr("role_permissions").Column("permission").
		Where("role_id = ?", role.ID).Scan(ctx, &role.Permissions); err != nil {
		return err
	}
	if !samePermissions(role.PrivilegedPermissions(), g.Privileged) {
		return access.ErrRoleChanged
	}
	return nil
}

func grantCheck(ok bool, err error) error {
	if err != nil {
		return err
	}
	if !ok {
		return ErrGrantTargetNotFound
	}
	return nil
}

func samePermissions(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}
