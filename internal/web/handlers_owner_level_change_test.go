package web

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/audit"
)

// sendWhile sends a request while a transaction that ran change holds the
// owner set of the organization. It commits that transaction when the request
// waits for a lock, or finished without waiting. It runs last just before the
// commit, unless last is empty.
func (f *ownerRemovalFixture) sendWhile(t *testing.T, change, last, method, path string, body map[string]any, token string) testResponse {
	t.Helper()
	ctx := context.Background()
	db := testDB(f.app)
	db.SetMaxOpenConns(4)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SELECT id FROM organizations WHERE id = ? FOR UPDATE", f.org.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, change); err != nil {
		t.Fatal(err)
	}

	req := newAuthRequest(t, method, "/api/v1/orgs/"+f.org.Slug+path, body, token)
	done := make(chan testResponse, 1)
	go func() { done <- send(t, req, f.app.routes()) }()
	for deadline := time.Now().Add(10 * time.Second); len(done) == 0; time.Sleep(5 * time.Millisecond) {
		if f.count(t, "SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'") > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the request neither waited for a lock nor finished")
		}
	}
	if last != "" {
		if _, err := tx.ExecContext(ctx, last); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return <-done
}

// Ana (owner) takes the Owner role from Sam (target) while Sam's own change
// has already passed the permission check that runs before the transaction.
func TestOwnerLevelChangeIsRefusedWhenTheCallerLosesOwnerAtTheSameMoment(t *testing.T) {
	t.Parallel()
	const (
		policyMessage = "Only members who already have organization deletion or ownership transfer permission can manage role assignments that grant those permissions."
		roleMessage   = "Only members who already have organization deletion or ownership transfer permission can create or edit roles that include those permissions."
	)
	type request struct {
		method, path string
		body         map[string]any
	}
	cases := map[string]struct {
		request func(t *testing.T, f *ownerRemovalFixture) request
		message string
		// byOwner is the answer Ana, still an owner, gets for the same request afterwards.
		byOwner int
	}{
		"revoke": {func(t *testing.T, f *ownerRemovalFixture) request {
			// A third owner, so that the last-owner rule does not refuse it.
			f.grant(t, f.role(t, access.BuiltinOrgOwnerRole), access.SubjectTypeAccount, f.admin.ID)
			id := f.count(t, "SELECT id FROM role_bindings WHERE org_id = ? AND role_id = ? AND subject_id = ?", f.org.ID, f.role(t, access.BuiltinOrgOwnerRole), f.owner.ID)
			return request{http.MethodDelete, "/policies/" + strconv.Itoa(id), nil}
		}, policyMessage, http.StatusNoContent},
		"grant": {func(t *testing.T, f *ownerRemovalFixture) request {
			return request{http.MethodPost, "/policies", map[string]any{"role_id": f.role(t, access.BuiltinOrgOwnerRole), "subject_type": "account", "subject_id": f.admin.ID}}
		}, policyMessage, http.StatusNoContent},
		"create a role": {func(*testing.T, *ownerRemovalFixture) request {
			return request{http.MethodPost, "/roles", map[string]any{"name": "Deleter", "permissions": []string{access.PermOrgDelete}}}
		}, roleMessage, http.StatusCreated},
		"add the permission to a role": {func(t *testing.T, f *ownerRemovalFixture) request {
			id := createRoleForTest(t, f.app, f.org.ID, nil, "org", access.PermOrgRead)
			return request{http.MethodPatch, "/roles/" + strconv.FormatInt(id, 10), map[string]any{"name": "Changed", "permissions": []string{access.PermOrgRead, access.PermOrgDelete}}}
		}, roleMessage, http.StatusOK},
		"remove the permission from a role": {func(t *testing.T, f *ownerRemovalFixture) request {
			id := createRoleForTest(t, f.app, f.org.ID, nil, "org", access.PermOrgRead, access.PermOrgDelete)
			return request{http.MethodPatch, "/roles/" + strconv.FormatInt(id, 10), map[string]any{"name": "Changed", "permissions": []string{access.PermOrgRead}}}
		}, roleMessage, http.StatusOK},
		// Refused with the same answer as when the caller never held it.
		"make a member an owner": {func(_ *testing.T, f *ownerRemovalFixture) request {
			return request{http.MethodPatch, "/members/" + strconv.FormatInt(f.admin.ID, 10), map[string]any{"role": access.BuiltinOrgOwnerRole}}
		}, "You do not have permission to perform this action.", http.StatusOK},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newOwnerRemovalFixture(t)
			owner := f.role(t, access.BuiltinOrgOwnerRole)
			f.grant(t, owner, access.SubjectTypeAccount, f.target.ID)
			// Through the team, Sam keeps every other permission that the
			// requests need, so that only org:delete is missing.
			f.grant(t, createRoleForTest(t, f.app, f.org.ID, nil, "org", access.PermPolicyModify, access.PermOrgTransferOwnership), access.SubjectTypeTeam, f.team.ID)
			req := tc.request(t, f)
			state := func() [3]int {
				return [3]int{
					f.count(t, "SELECT COUNT(*) FROM role_bindings WHERE org_id = ?", f.org.ID),
					f.count(t, "SELECT COUNT(*) FROM roles WHERE org_id = ?", f.org.ID),
					f.count(t, "SELECT COUNT(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id WHERE r.org_id = ?", f.org.ID),
				}
			}
			before := state()
			before[0]-- // Sam's own role assignment, which Ana revokes.

			// The first request opens Sam's organization access session. It
			// would wait for the lock too, before the permission check.
			assert.Equal(t, f.send(t, http.MethodGet, "/policies", nil, f.targetToken).StatusCode, http.StatusOK)
			res := f.sendWhile(t, "DELETE FROM role_bindings WHERE role_id = "+strconv.FormatInt(owner, 10)+" AND subject_type = 'account' AND subject_id = "+strconv.FormatInt(f.target.ID, 10),
				"", req.method, req.path, req.body, f.targetToken)
			assert.Equal(t, res.StatusCode, http.StatusForbidden)
			assert.Equal(t, res.errorField("message"), tc.message)
			assert.Equal(t, state(), before)
			assert.Equal(t, f.count(t, "SELECT COUNT(*) FROM audit_events WHERE action = ? AND subject_id = ?", audit.ActionAccessDenied, f.target.ID), 1)
			assert.Equal(t, f.send(t, req.method, req.path, req.body, f.ownerToken).StatusCode, tc.byOwner)
		})
	}
}

// An ordinary role create waits for an owner-level change that is open, and
// takes the role name only afterwards. The other order is a deadlock when both
// use the same name.
func TestOrdinaryRoleCreateDoesNotDeadlockWithAnOwnerLevelChange(t *testing.T) {
	t.Parallel()
	f := newOwnerRemovalFixture(t)
	assert.Equal(t, f.send(t, http.MethodGet, "/policies", nil, f.adminToken).StatusCode, http.StatusOK)
	insert := "INSERT INTO roles (org_id, name, scope_type) VALUES (" + strconv.FormatInt(f.org.ID, 10) + ", 'Same', 'org')"
	res := f.sendWhile(t, "SELECT 1", insert, http.MethodPost, "/roles", map[string]any{"name": "Same", "permissions": []string{access.PermOrgRead}}, f.adminToken)
	if res.StatusCode >= http.StatusInternalServerError {
		t.Fatalf("create = %d %s", res.StatusCode, res.BodyBytes)
	}
}
