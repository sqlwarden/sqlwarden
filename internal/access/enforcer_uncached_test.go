package access_test

import (
	"context"
	"testing"

	"github.com/sqlwarden/internal/access"
)

func TestCanReadsAccessChangesWithoutInvalidation(t *testing.T) {
	e, db := newTestEnforcer(t)
	orgID, ownerID := seedOrg(t, db, e, "uncached")
	ctx := context.Background()
	memberID := newMember(t, db, orgID, "uncached-member@example.com")

	roles, err := db.ListRoles(ctx, orgID)
	if err != nil {
		t.Fatal(err)
	}
	var adminRoleID int64
	for _, r := range roles {
		if r.Name == access.BuiltinOrgAdminRole && r.IsBuiltin {
			adminRoleID = r.ID
		}
	}
	if err := e.BindRole(ctx, orgID, adminRoleID, access.SubjectTypeAccount, memberID, "org", orgID, ownerID); err != nil {
		t.Fatal(err)
	}
	if !e.Can(ctx, memberID, orgID, "org", "org", orgID, "org:invite") {
		t.Fatal("expected org:invite after binding the admin role")
	}

	if _, err := db.ExecContext(ctx, "DELETE FROM role_bindings WHERE org_id = ? AND subject_type = 'account' AND subject_id = ?", orgID, memberID); err != nil {
		t.Fatal(err)
	}
	if e.Can(ctx, memberID, orgID, "org", "org", orgID, "org:invite") {
		t.Fatal("a removed binding still granted org:invite")
	}
}
