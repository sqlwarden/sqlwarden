package rbac

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
)

// PrivilegedActor returns the principal with the owner-level permissions it is
// authorized for. The store decides under its lock whether a change needs one,
// so nothing is recorded as a denial here.
func PrivilegedActor(ctx context.Context, requirer *access.Requirer, p access.Principal, orgID int64) database.AccessActor {
	actor := database.AccessActor{AccountID: p.Subject.ID}
	for _, permission := range PrivilegedPermissions(Role{Permissions: access.AllPermissions()}) {
		if requirer.Can(ctx, p, orgID, "org", "org", orgID, permission) {
			actor.Privileged = append(actor.Privileged, permission)
		}
	}
	return actor
}

// DenyPrivileged reports whether err is the store's refusal to change
// owner-level permissions, and records that refusal as a denial. The principal
// may have lost the permission a moment ago, so the caller must drop its cached
// access first.
func DenyPrivileged(ctx context.Context, requirer *access.Requirer, p access.Principal, orgID int64, err error) bool {
	var refusal *database.PrivilegedChangeError
	if !errors.As(err, &refusal) {
		return false
	}
	for _, permission := range refusal.Missing {
		if requirer.Authorize(ctx, p, orgID, "org", "org", orgID, permission) != nil {
			break
		}
	}
	return true
}
