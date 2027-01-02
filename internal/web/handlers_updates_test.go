package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
)

// updatesFixture is an organization with one record behind every update route,
// owned by an instance administrator.
type updatesFixture struct {
	app      *application
	revoker  *fakeRevoker
	tok      string
	org      database.Organization
	ws       database.Workspace
	member   database.Account
	memberTk string

	orgPath, wsPath, envPath, connPath, memberPath, teamPath string
}

func newUpdatesFixture(t *testing.T) updatesFixture {
	t.Helper()
	f := updatesFixture{revoker: &fakeRevoker{}}
	f.app = newTestAppWith(t, testAppOptions{revoker: f.revoker})
	updateInstanceSettingsForTest(t, f.app, func(settings *database.InstanceSettings) { settings.QueryFavoritesMode = "backend" })
	owner, tok := seedInstanceAdminAccount(t, f.app, uniqueEmail(t, "updates-owner"), "Owner")
	f.tok = tok
	f.org = seedOrganizationForAccount(t, f.app, owner, "Updates Org")
	f.ws = seedWorkspaceForAccount(t, f.app, f.org, owner, "Updates WS", "")
	f.member, f.memberTk = seedAccountWithToken(t, f.app, uniqueEmail(t, "updates-member"), "Member")
	addOrgMemberDirect(t, f.app, f.org.Slug, f.member.Email)
	if _, err := testDB(f.app).InsertTeam(context.Background(), f.org.ID, "core", "Core"); err != nil {
		t.Fatal(err)
	}

	envID := defaultEnvironmentID(t, f.app, f.ws.ID)
	f.orgPath = "/api/v1/orgs/" + f.org.Slug
	f.wsPath = fmt.Sprintf("%s/workspaces/%d", f.orgPath, f.ws.ID)
	f.envPath = fmt.Sprintf("%s/environments/%d", f.wsPath, envID)
	f.connPath = f.wsPath + "/connections/" + createSQLiteConnection(t, f.app, f.org, f.ws, envID, tok)
	f.memberPath = fmt.Sprintf("%s/members/%d", f.orgPath, f.member.ID)
	f.teamPath = f.orgPath + "/teams/core"
	return f
}

func (f updatesFixture) send(t *testing.T, method, path string, body map[string]any, token string) testResponse {
	t.Helper()
	return send(t, newAuthRequest(t, method, path, body, token), f.app.routes())
}

func (f updatesFixture) create(t *testing.T, path string, body map[string]any) string {
	t.Helper()
	res := f.send(t, http.MethodPost, path, body, f.tok)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create %s = %d %s", path, res.StatusCode, res.BodyBytes)
	}
	return fmt.Sprintf("%s/%v", path, res.BodyFields["id"])
}

// recordUpdate is a request to an update route. The response must equal a read
// of the same path, and carry the changed field.
type recordUpdate struct {
	path  string
	body  map[string]any
	field string
}

func rename(path string) recordUpdate {
	return recordUpdate{path: path, body: map[string]any{"name": "Renamed"}, field: "name"}
}

// recordUpdates has one entry for every PATCH route that updates a record. Add
// an entry with each new route.
var recordUpdates = map[string]func(*testing.T, updatesFixture) recordUpdate{
	"/account": func(*testing.T, updatesFixture) recordUpdate { return rename("/api/v1/account") },
	"/instance/settings": func(*testing.T, updatesFixture) recordUpdate {
		return recordUpdate{path: "/api/v1/instance/settings", body: map[string]any{"query_max_result_rows": 123}, field: "query_max_result_rows"}
	},
	"/orgs/{org_slug}": func(_ *testing.T, f updatesFixture) recordUpdate { return rename(f.orgPath) },
	"/orgs/{org_slug}/mcp-settings": func(_ *testing.T, f updatesFixture) recordUpdate {
		return recordUpdate{path: f.orgPath + "/mcp-settings", body: map[string]any{"enabled": true}, field: "enabled"}
	},
	"/orgs/{org_slug}/runtime-settings": func(_ *testing.T, f updatesFixture) recordUpdate {
		return recordUpdate{path: f.orgPath + "/runtime-settings", body: map[string]any{"query_max_result_rows": 100}}
	},
	"/orgs/{org_slug}/members/{account_id}": func(_ *testing.T, f updatesFixture) recordUpdate {
		return recordUpdate{path: f.memberPath, body: map[string]any{"role": access.BuiltinOrgAdminRole}, field: "role"}
	},
	"/orgs/{org_slug}/teams/{team_slug}": func(_ *testing.T, f updatesFixture) recordUpdate { return rename(f.teamPath) },
	"/orgs/{org_slug}/roles/{role_id}": func(t *testing.T, f updatesFixture) recordUpdate {
		update := rename(f.create(t, f.orgPath+"/roles", map[string]any{"name": "custom", "scope_type": "org", "permissions": []string{"org:read"}}))
		update.body["permissions"] = []string{"org:read"}
		return update
	},
	"/orgs/{org_slug}/workspaces/{ws_id}": func(_ *testing.T, f updatesFixture) recordUpdate { return rename(f.wsPath) },
	"/orgs/{org_slug}/workspaces/{ws_id}/roles/{role_id}": func(t *testing.T, f updatesFixture) recordUpdate {
		update := rename(f.create(t, f.wsPath+"/roles", map[string]any{"name": "custom", "scope_type": "workspace", "permissions": []string{"ws:read"}}))
		update.body["permissions"] = []string{"ws:read"}
		return update
	},
	"/orgs/{org_slug}/workspaces/{ws_id}/query-favorites/{favorite_id}": func(t *testing.T, f updatesFixture) recordUpdate {
		update := rename(f.create(t, f.wsPath+"/query-favorites", map[string]any{"name": "Top", "sql_text": "SELECT 1"}))
		update.body["sql_text"] = "SELECT 2"
		return update
	},
	"/orgs/{org_slug}/workspaces/{ws_id}/environments/{env_id}": func(_ *testing.T, f updatesFixture) recordUpdate { return rename(f.envPath) },
	"/orgs/{org_slug}/workspaces/{ws_id}/connections/{conn_id}": func(_ *testing.T, f updatesFixture) recordUpdate { return rename(f.connPath) },
	"/orgs/{org_slug}/workspaces/{ws_id}/files/private/{file_id}": func(t *testing.T, f updatesFixture) recordUpdate {
		return rename(updatesFile(t, f, database.FileVisibilityPrivate))
	},
	"/orgs/{org_slug}/workspaces/{ws_id}/files/shared/{file_id}": func(t *testing.T, f updatesFixture) recordUpdate {
		return rename(updatesFile(t, f, database.FileVisibilityShared))
	},
}

func updatesFile(t *testing.T, f updatesFixture, visibility string) string {
	t.Helper()
	id, _ := createCharacterizationFile(t, f.app, f.org, f.ws, f.tok, visibility, "query.sql")
	return fmt.Sprintf("%s/files/%s/%d", f.wsPath, visibility, id)
}

// emptyUpdates are the PATCH routes that perform an action without a record.
var emptyUpdates = map[string]bool{"/account/password": true}

// TestEveryRecordUpdateReturnsTheRecord fails when an update route answers
// without the record it changed, and when a new PATCH route is not listed.
func TestEveryRecordUpdateReturnsTheRecord(t *testing.T) {
	t.Parallel()
	f := newUpdatesFixture(t)
	router, ok := f.app.routes().(chi.Routes)
	if !ok {
		t.Fatal("application router does not expose chi routes")
	}
	registered := map[string]bool{}
	err := chi.Walk(router, func(method, pattern string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == http.MethodPatch {
			registered[strings.TrimSuffix(strings.TrimPrefix(pattern, "/api/v1"), "/")] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for route := range registered {
		if recordUpdates[route] == nil && !emptyUpdates[route] {
			t.Errorf("PATCH %s is in neither recordUpdates nor emptyUpdates", route)
		}
	}

	for route, prepare := range recordUpdates {
		t.Run(route, func(t *testing.T) {
			if !registered[route] {
				t.Fatal("the route is not registered")
			}
			update := prepare(t, f)
			res := f.send(t, http.MethodPatch, update.path, update.body, f.tok)
			if res.StatusCode != http.StatusOK || len(res.BodyFields) == 0 {
				t.Fatalf("status = %d body = %s, want 200 with the record", res.StatusCode, res.BodyBytes)
			}
			if update.field != "" && fmt.Sprint(res.BodyFields[update.field]) != fmt.Sprint(update.body[update.field]) {
				t.Errorf("%s = %v, want %v", update.field, res.BodyFields[update.field], update.body[update.field])
			}
			if read := f.read(t, update.path); !reflect.DeepEqual(res.BodyFields, read) {
				t.Errorf("update returned %v\nread returns %v", res.BodyFields, read)
			}
		})
	}
}

// read returns the record at path. A favorite has no route of its own, so it is
// taken from the list.
func (f updatesFixture) read(t *testing.T, path string) map[string]any {
	t.Helper()
	list, id, favorite := strings.Cut(path, "/query-favorites/")
	if favorite {
		path = list + "/query-favorites"
	}
	res := f.send(t, http.MethodGet, path, nil, f.tok)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("read %s = %d", path, res.StatusCode)
	}
	if !favorite {
		return res.BodyFields
	}
	for _, item := range res.BodyFields["items"].([]any) {
		if record := item.(map[string]any); fmt.Sprint(record["id"]) == id {
			return record
		}
	}
	t.Fatalf("favorite %s is not listed", id)
	return nil
}

func TestUpdatePendingRevocationKeepsTheRecord(t *testing.T) {
	t.Parallel()
	f := newUpdatesFixture(t)
	if res := f.send(t, http.MethodPatch, f.memberPath, map[string]any{"role": access.BuiltinOrgAdminRole}, f.tok); res.StatusCode != http.StatusOK {
		t.Fatalf("promote = %d", res.StatusCode)
	}
	f.revoker.err = errors.New("boom")
	for path, body := range map[string]map[string]any{
		f.memberPath: {"role": access.BuiltinOrgMemberRole},
		f.connPath:   {"access_mode": "restricted"},
	} {
		res := f.send(t, http.MethodPatch, path, body, f.tok)
		if res.StatusCode != http.StatusAccepted {
			t.Errorf("PATCH %s = %d, want 202", path, res.StatusCode)
		}
		if read := f.read(t, path); !reflect.DeepEqual(res.BodyFields, read) {
			t.Errorf("PATCH %s returned %v\nread returns %v", path, res.BodyFields, read)
		}
	}
}

// grantOnly leaves the member with permissions on the organization and nothing
// else, so it does not hold the organization read access every member has.
func (f updatesFixture) grantOnly(t *testing.T, permissions ...string) {
	t.Helper()
	ctx := context.Background()
	if _, err := testDB(f.app).ExecContext(ctx, "DELETE FROM role_bindings WHERE org_id = ? AND subject_type <> 'account'", f.org.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := testDB(f.app).ExecContext(ctx, "DELETE FROM role_bindings WHERE org_id = ? AND subject_id = ? AND subject_type = 'account'", f.org.ID, f.member.ID); err != nil {
		t.Fatal(err)
	}
	roleID, err := testEnforcer(f.app).CreateRole(ctx, f.org.ID, nil, uniqueEmail(t, "only"), "", "org", permissions)
	if err != nil {
		t.Fatal(err)
	}
	if err := testEnforcer(f.app).BindRole(ctx, f.org.ID, roleID, access.SubjectTypeAccount, f.member.ID, "org", f.org.ID, f.member.ID); err != nil {
		t.Fatal(err)
	}
	testEnforcer(f.app).InvalidateOrgPolicy(f.org.ID)
}

// TestUpdateWithoutReadPermission covers a caller who may update a record. The
// update returns the record exactly when the caller can also read it.
func TestUpdateWithoutReadPermission(t *testing.T) {
	t.Parallel()
	f := newUpdatesFixture(t)
	other, _ := seedAccountWithToken(t, f.app, uniqueEmail(t, "updates-other"), "Other")
	addOrgMemberDirect(t, f.app, f.org.Slug, other.Email)
	otherPath := f.orgPath + "/members/" + strconv.FormatInt(other.ID, 10)

	for _, tc := range []struct {
		name, permission, path string
		body                   map[string]any
		readable               bool
		wantRead               int
	}{
		{name: "team", permission: access.PermOrgWrite, path: f.teamPath, body: map[string]any{"name": "Hidden"}, wantRead: http.StatusForbidden},
		{name: "member role", permission: access.PermOrgTransferOwnership, path: otherPath, body: map[string]any{"role": access.BuiltinOrgAdminRole}, wantRead: http.StatusForbidden},
		{name: "connection", permission: access.PermConnUpdate, path: f.connPath, body: map[string]any{"name": "Hidden"}, wantRead: http.StatusNotFound},
		// Permission to update a workspace or environment also makes it visible.
		{name: "workspace", permission: access.PermWsWrite, path: f.wsPath, body: map[string]any{"name": "Visible"}, readable: true, wantRead: http.StatusOK},
		{name: "environment", permission: access.PermEnvWrite, path: f.envPath, body: map[string]any{"name": "Visible"}, readable: true, wantRead: http.StatusOK},
	} {
		f.grantOnly(t, tc.permission)
		read := f.send(t, http.MethodGet, tc.path, nil, f.memberTk)
		if read.StatusCode != tc.wantRead {
			t.Errorf("%s: read = %d, want %d", tc.name, read.StatusCode, tc.wantRead)
		}
		res := f.send(t, http.MethodPatch, tc.path, tc.body, f.memberTk)
		if tc.readable {
			read = f.send(t, http.MethodGet, tc.path, nil, f.memberTk)
			if res.StatusCode != http.StatusOK || !reflect.DeepEqual(res.BodyFields, read.BodyFields) {
				t.Errorf("%s: update = %d %s, want 200 with what a read returns", tc.name, res.StatusCode, res.BodyBytes)
			}
			continue
		}
		if res.StatusCode != http.StatusNoContent || len(res.BodyBytes) != 0 {
			t.Errorf("%s: update = %d %s, want an empty 204", tc.name, res.StatusCode, res.BodyBytes)
		}
	}

	f.revoker.err = errors.New("boom")
	for permission, update := range map[string]recordUpdate{
		access.PermOrgTransferOwnership: {path: otherPath, body: map[string]any{"role": access.BuiltinOrgMemberRole}},
		access.PermConnUpdate:           {path: f.connPath, body: map[string]any{"access_mode": "restricted"}},
	} {
		f.grantOnly(t, permission)
		res := f.send(t, http.MethodPatch, update.path, update.body, f.memberTk)
		assertRevocationPending(t, res)
		if len(res.BodyFields) != 1 {
			t.Errorf("%s: body = %s, want only the pending revocation", permission, res.BodyBytes)
		}
	}
}

// TestUpdateOwnMemberRoleUsesTheNewRole covers a caller whose own access changes
// with the update: the new role grants the read permission the old one lacked.
func TestUpdateOwnMemberRoleUsesTheNewRole(t *testing.T) {
	t.Parallel()
	f := newUpdatesFixture(t)
	f.grantOnly(t, access.PermOrgTransferOwnership)
	if res := f.send(t, http.MethodGet, f.memberPath, nil, f.memberTk); res.StatusCode != http.StatusForbidden {
		t.Fatalf("read before the change = %d, want 403", res.StatusCode)
	}
	res := f.send(t, http.MethodPatch, f.memberPath, map[string]any{"role": access.BuiltinOrgMemberRole}, f.memberTk)
	if res.StatusCode != http.StatusOK || res.BodyFields["role"] != access.BuiltinOrgMemberRole {
		t.Fatalf("update = %d %s, want 200 with the member", res.StatusCode, res.BodyBytes)
	}
}
