package access_test

import (
	"context"
	"sync"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
)

type operationFixture struct {
	enforcer       *access.Enforcer
	db             *database.DB
	orgID          int64
	member, second int64
}

// newOperationFixture gives member, but not second, org:invite through the
// builtin administrator role.
func newOperationFixture(t *testing.T) operationFixture {
	t.Helper()
	e, db := newTestEnforcer(t)
	orgID, ownerID := seedOrg(t, db, e, "operation")
	f := operationFixture{
		enforcer: e, db: db, orgID: orgID,
		member: newMember(t, db, orgID, "operation-member@example.com"),
		second: newMember(t, db, orgID, "operation-second@example.com"),
	}
	roles, err := db.ListRoles(context.Background(), orgID)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range roles {
		if role.Name == access.BuiltinOrgAdminRole && role.IsBuiltin {
			if err := e.BindRole(context.Background(), orgID, role.ID, access.SubjectTypeAccount, f.member, "org", orgID, ownerID); err != nil {
				t.Fatal(err)
			}
		}
	}
	return f
}

func (f operationFixture) mayInvite(ctx context.Context, accountID int64) bool {
	return f.enforcer.Can(ctx, accountID, f.orgID, "org", "org", f.orgID, access.PermOrgInvite)
}

func (f operationFixture) removeGrant(t *testing.T) {
	t.Helper()
	if _, err := f.db.ExecContext(context.Background(), "DELETE FROM role_bindings WHERE org_id = ? AND subject_type = 'account' AND subject_id = ?", f.orgID, f.member); err != nil {
		t.Fatal(err)
	}
}

func TestRemovedGrantAppliesToTheNextOperation(t *testing.T) {
	f := newOperationFixture(t)
	request := context.Background()
	first := access.BeginOperation(request)
	if !f.mayInvite(first, f.member) {
		t.Fatal("the member lost the permission before the grant was removed")
	}
	f.removeGrant(t)

	if !f.mayInvite(first, f.member) {
		t.Error("a check in the running operation did not reuse the loaded facts")
	}
	for name, ctx := range map[string]context.Context{
		"next operation of the same request": access.BeginOperation(request),
		"operation begun inside another one": access.BeginOperation(first),
		"check outside an operation":         request,
	} {
		if f.mayInvite(ctx, f.member) {
			t.Errorf("%s still used the removed grant", name)
		}
	}
}

func TestOperationKeepsAccountsAndOrganizationsApart(t *testing.T) {
	f := newOperationFixture(t)
	otherOrg, otherOwner := seedOrg(t, f.db, f.enforcer, "operation-other")
	ctx := access.BeginOperation(context.Background())
	if !f.mayInvite(ctx, f.member) {
		t.Fatal("the member lacks the permission")
	}
	if f.mayInvite(ctx, f.second) {
		t.Error("the second member got the first member's access")
	}
	if f.enforcer.Can(ctx, f.member, otherOrg, "org", "org", otherOrg, access.PermOrgInvite) {
		t.Error("the member got access to another organization")
	}
	if !f.enforcer.Can(ctx, otherOwner, otherOrg, "org", "org", otherOrg, access.PermOrgInvite) {
		t.Error("the other organization's owner lost access")
	}
}

func TestOperationDoesNotKeepAFailedLoad(t *testing.T) {
	f := newOperationFixture(t)
	op := access.BeginOperation(context.Background())
	canceled, cancel := context.WithCancel(op)
	cancel()
	if f.mayInvite(canceled, f.member) {
		t.Fatal("a check whose lookup failed was allowed")
	}
	if !f.mayInvite(op, f.member) {
		t.Fatal("a failed lookup was kept as a denial")
	}
}

func TestOperationIsSafeForConcurrentChecks(t *testing.T) {
	f := newOperationFixture(t)
	ctx := access.BeginOperation(context.Background())
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if !f.mayInvite(ctx, f.member) || f.mayInvite(ctx, f.second) {
				t.Error("concurrent checks returned a wrong decision")
			}
		})
	}
	wg.Wait()
}
