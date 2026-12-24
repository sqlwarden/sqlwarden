package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/jobs"
)

type fakeRevoker struct {
	mu    sync.Mutex
	err   error
	count int
	calls []string
	ctxs  []context.Context
	// ctxErrs holds ctx.Err() as observed during each call.
	ctxErrs []error
}

func (f *fakeRevoker) record(ctx context.Context, call string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	f.ctxs = append(f.ctxs, ctx)
	f.ctxErrs = append(f.ctxErrs, ctx.Err())
	return 1, f.err
}

func (f *fakeRevoker) CountForConnection(ctx context.Context, connID string) (int, error) {
	_, _ = f.record(ctx, "count:"+connID)
	return f.count, nil
}

func (f *fakeRevoker) RevokeConnection(ctx context.Context, connID string) (int, error) {
	return f.record(ctx, "connection:"+connID)
}

func (f *fakeRevoker) RevokeWorkspaceAccount(ctx context.Context, wsID, accountID string) (int, error) {
	return f.record(ctx, "workspace_account:"+wsID+":"+accountID)
}

func (f *fakeRevoker) RevokeOrgAccount(ctx context.Context, orgID, accountID string) (int, error) {
	return f.record(ctx, "org_account:"+orgID+":"+accountID)
}

func (f *fakeRevoker) RevokeGrant(ctx context.Context, grantID string) (int, error) {
	return f.record(ctx, "grant:"+grantID)
}

func sessionRevokeJobs(t *testing.T, app *application) []jobs.Record {
	t.Helper()
	var records []jobs.Record
	err := testDB(app).NewSelect().Model(&records).Where("type = ?", jobs.TypeSessionRevoke).Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func TestSessionRevokeOrgMemberRemovalFailureEnqueuesJob(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	fake := &fakeRevoker{err: errors.New("boom")}
	app := newTestAppWith(t, testAppOptions{revoker: fake, logger: slog.New(slog.NewTextHandler(&logs, nil))})

	_, ownerTok, slug := registerAndLogin(t, app, "owner-revoke@example.com", "Owner", "securepass99")
	memberID, _, _ := registerAndLogin(t, app, "member-revoke@example.com", "Member", "securepass99")
	addOrgMemberDirect(t, app, slug, "member-revoke@example.com")

	req := newTestRequest(t, http.MethodDelete, "/api/v1/orgs/"+slug+"/members/"+memberID, nil)
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	res := send(t, req, app.routes())
	assertRevocationPending(t, res)

	records := sessionRevokeJobs(t, app)
	if len(records) != 1 {
		t.Fatalf("session_revoke jobs = %d, want 1", len(records))
	}
	if records[0].Visibility != jobs.VisibilityInternal || records[0].Status != jobs.StatusQueued {
		t.Fatalf("unexpected job state %+v", records[0])
	}
	org, found, err := testDB(app).GetOrgBySlug(context.Background(), slug)
	if err != nil || !found {
		t.Fatalf("lookup org: found=%v err=%v", found, err)
	}
	orgID := strconv.FormatInt(org.ID, 10)
	wantInput := `{"kind":"org_account","org_id":"` + orgID + `","account_id":"` + memberID + `"}`
	if records[0].InputJSON != wantInput {
		t.Fatalf("input = %s, want %s", records[0].InputJSON, wantInput)
	}
	if records[0].SingletonKey != "session_revoke:org_account:"+orgID+":"+memberID {
		t.Fatalf("singleton key = %q", records[0].SingletonKey)
	}
	if !bytes.Contains(logs.Bytes(), []byte("session revocation failed")) {
		t.Fatalf("expected warning log, got %s", logs.String())
	}
}

func TestSessionRevokeOrgMemberRemovalSuccessEnqueuesNothing(t *testing.T) {
	t.Parallel()
	fake := &fakeRevoker{}
	app := newTestAppWith(t, testAppOptions{revoker: fake})

	_, ownerTok, slug := registerAndLogin(t, app, "owner-revoke-ok@example.com", "Owner", "securepass99")
	memberID, _, _ := registerAndLogin(t, app, "member-revoke-ok@example.com", "Member", "securepass99")
	addOrgMemberDirect(t, app, slug, "member-revoke-ok@example.com")

	req := newTestRequest(t, http.MethodDelete, "/api/v1/orgs/"+slug+"/members/"+memberID, nil)
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	if res := send(t, req, app.routes()); res.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", res.StatusCode)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("revoker calls = %v, want 1", fake.calls)
	}
	if got := sessionRevokeJobs(t, app); len(got) != 0 {
		t.Fatalf("session_revoke jobs = %d, want 0", len(got))
	}
}

func TestSessionRevokeHandlersEnqueueRetryOnFailure(t *testing.T) { //nolint:funlen // one table row per revoking route, with the request inline
	t.Parallel()

	setup := func(t *testing.T) (*application, database.Organization, database.Workspace, string, database.Account, string) {
		app, org, ws, tok := setupWorkspaceOwnerWith(t, testAppOptions{revoker: &fakeRevoker{err: errors.New("boom"), count: 1}})
		member, _ := addWorkspaceMemberForFiles(t, app, org, ws, uniqueEmail(t, "revoke-member"))
		return app, org, ws, tok, member, strconv.FormatInt(member.ID, 10)
	}
	addTeam := func(t *testing.T, app *application, org database.Organization, ws database.Workspace, member database.Account) database.Team {
		team, err := testDB(app).InsertTeam(context.Background(), org.ID, "revoke-team", "Revoke Team")
		if err != nil {
			t.Fatal(err)
		}
		if err := testDB(app).AddTeamMember(context.Background(), team.ID, member.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := testDB(app).AddWorkspaceTeam(context.Background(), ws.ID, team.ID, nil); err != nil {
			t.Fatal(err)
		}
		return team
	}

	tests := []struct {
		name string
		// returnsRecord marks an update, whose 202 keeps the record as its body.
		returnsRecord bool
		run           func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput)
	}{
		{
			name: "workspace member removal",
			run: func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput) {
				res := send(t, newAuthRequest(t, http.MethodDelete,
					fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/users/%d", org.Slug, ws.ID, member.ID), nil, tok), app.routes())
				return res, []jobs.SessionRevokeInput{{Kind: jobs.SessionRevokeWorkspaceAccount, WorkspaceID: strconv.FormatInt(ws.ID, 10), AccountID: strconv.FormatInt(member.ID, 10)}}
			},
		},
		{
			name: "workspace team removal",
			run: func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput) {
				team := addTeam(t, app, org, ws, member)
				res := send(t, newAuthRequest(t, http.MethodDelete,
					fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/teams/%d", org.Slug, ws.ID, team.ID), nil, tok), app.routes())
				return res, []jobs.SessionRevokeInput{{Kind: jobs.SessionRevokeWorkspaceAccount, WorkspaceID: strconv.FormatInt(ws.ID, 10), AccountID: strconv.FormatInt(member.ID, 10)}}
			},
		},
		{
			name: "team member removal",
			run: func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput) {
				team := addTeam(t, app, org, ws, member)
				res := send(t, newAuthRequest(t, http.MethodDelete,
					fmt.Sprintf("/api/v1/orgs/%s/teams/%s/members/%d", org.Slug, team.Slug, member.ID), nil, tok), app.routes())
				return res, []jobs.SessionRevokeInput{{Kind: jobs.SessionRevokeWorkspaceAccount, WorkspaceID: strconv.FormatInt(ws.ID, 10), AccountID: strconv.FormatInt(member.ID, 10)}}
			},
		},
		{
			name: "connection update with forced dsn rotation", returnsRecord: true,
			run: func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput) {
				envID := defaultEnvironmentID(t, app, ws.ID)
				createRes := send(t, newAuthRequest(t, http.MethodPost, orgEnvConnectionsURL(org.Slug, ws.ID, envID),
					map[string]any{"name": "Primary", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
				if createRes.StatusCode != http.StatusCreated {
					t.Fatalf("create connection status = %d", createRes.StatusCode)
				}
				connID := fmt.Sprintf("%v", createRes.BodyFields["id"])
				res := send(t, newAuthRequest(t, http.MethodPatch, orgConnectionURL(org.Slug, ws.ID, connID),
					map[string]any{"name": "Primary", "params": map[string]any{"path": filepath.Join(t.TempDir(), "rotated.db")}, "access_mode": "open", "force": true}, tok), app.routes())
				return res, []jobs.SessionRevokeInput{{Kind: jobs.SessionRevokeConnection, ConnectionID: connID}}
			},
		},
		{
			name: "connection delete",
			run: func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput) {
				envID := defaultEnvironmentID(t, app, ws.ID)
				connID := createSQLiteConnection(t, app, org, ws, envID, tok)
				res := send(t, newAuthRequest(t, http.MethodDelete, orgConnectionURL(org.Slug, ws.ID, connID), nil, tok), app.routes())
				return res, []jobs.SessionRevokeInput{{Kind: jobs.SessionRevokeConnection, ConnectionID: connID}}
			},
		},
		{
			name: "workspace delete",
			run: func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput) {
				connID := createSQLiteConnection(t, app, org, ws, defaultEnvironmentID(t, app, ws.ID), tok)
				res := send(t, newAuthRequest(t, http.MethodDelete, fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d", org.Slug, ws.ID), nil, tok), app.routes())
				return res, []jobs.SessionRevokeInput{{Kind: jobs.SessionRevokeConnection, ConnectionID: connID}}
			},
		},
		{
			name: "team delete",
			run: func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput) {
				team := addTeam(t, app, org, ws, member)
				res := send(t, newAuthRequest(t, http.MethodDelete, fmt.Sprintf("/api/v1/orgs/%s/teams/%s", org.Slug, team.Slug), nil, tok), app.routes())
				return res, []jobs.SessionRevokeInput{{Kind: jobs.SessionRevokeOrgAccount, OrgID: strconv.FormatInt(org.ID, 10), AccountID: strconv.FormatInt(member.ID, 10)}}
			},
		},
		{
			name: "connection restricted", returnsRecord: true,
			run: func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput) {
				envID := defaultEnvironmentID(t, app, ws.ID)
				connID := createSQLiteConnection(t, app, org, ws, envID, tok)
				res := send(t, newAuthRequest(t, http.MethodPatch, orgConnectionURL(org.Slug, ws.ID, connID),
					map[string]any{"name": "Revoked", "access_mode": "restricted"}, tok), app.routes())
				return res, []jobs.SessionRevokeInput{{Kind: jobs.SessionRevokeConnection, ConnectionID: connID}}
			},
		},
		{
			name: "org delete",
			run: func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput) {
				connID := createSQLiteConnection(t, app, org, ws, defaultEnvironmentID(t, app, ws.ID), tok)
				res := send(t, newAuthRequest(t, http.MethodDelete, "/api/v1/orgs/"+org.Slug, nil, tok), app.routes())
				return res, []jobs.SessionRevokeInput{{Kind: jobs.SessionRevokeConnection, ConnectionID: connID}}
			},
		},
		{
			name: "org policy revoke",
			run: func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput) {
				roleID := createRoleForTest(t, app, org.ID, nil, "org", access.PermPolicyRead)
				if grant := grantOrgPolicyRole(t, app, tok, org.Slug, roleID, access.SubjectTypeAccount, member.ID); grant.StatusCode != http.StatusNoContent {
					t.Fatalf("grant status = %d", grant.StatusCode)
				}
				var bindingID int64
				if err := testDB(app).NewRaw("SELECT id FROM role_bindings WHERE org_id = ? AND role_id = ? AND subject_id = ?", org.ID, roleID, member.ID).Scan(context.Background(), &bindingID); err != nil {
					t.Fatal(err)
				}
				res := send(t, newAuthRequest(t, http.MethodDelete, fmt.Sprintf("/api/v1/orgs/%s/policies/%d", org.Slug, bindingID), nil, tok), app.routes())
				return res, []jobs.SessionRevokeInput{{Kind: jobs.SessionRevokeOrgAccount, OrgID: strconv.FormatInt(org.ID, 10), AccountID: strconv.FormatInt(member.ID, 10)}}
			},
		},
		{
			name: "workspace members policy revoke",
			run: func(t *testing.T, app *application, org database.Organization, ws database.Workspace, tok string, member database.Account) (testResponse, []jobs.SessionRevokeInput) {
				connID := createSQLiteConnection(t, app, org, ws, defaultEnvironmentID(t, app, ws.ID), tok)
				bindingID := findWorkspacePolicyBindingID(t, app, tok, org.Slug, ws.ID, access.SubjectTypeWorkspaceMembers, access.BuiltinWorkspaceMemberRole)
				res := send(t, newAuthRequest(t, http.MethodDelete, workspacePoliciesURL(org.Slug, ws.ID)+"/"+strconv.FormatInt(bindingID, 10), nil, tok), app.routes())
				return res, []jobs.SessionRevokeInput{{Kind: jobs.SessionRevokeConnection, ConnectionID: connID}}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app, org, ws, tok, member, _ := setup(t)
			res, want := tc.run(t, app, org, ws, tok, member)
			if tc.returnsRecord {
				if res.StatusCode != http.StatusAccepted || fmt.Sprintf("%v", res.BodyFields["id"]) != want[0].ConnectionID {
					t.Fatalf("status = %d body = %s, want 202 with the connection", res.StatusCode, res.BodyBytes)
				}
			} else {
				assertRevocationPending(t, res)
			}
			records := sessionRevokeJobs(t, app)
			if len(records) != len(want) {
				t.Fatalf("session_revoke jobs = %d, want %d", len(records), len(want))
			}
			wantJSON, err := json.Marshal(want[0])
			if err != nil {
				t.Fatal(err)
			}
			if records[0].InputJSON != string(wantJSON) {
				t.Fatalf("input = %s, want %s", records[0].InputJSON, wantJSON)
			}
			if records[0].SingletonKey != want[0].UniqueKey() {
				t.Fatalf("singleton key = %q, want %q", records[0].SingletonKey, want[0].UniqueKey())
			}
		})
	}
}

func createSQLiteConnection(t *testing.T, app *application, org database.Organization, ws database.Workspace, envID int64, tok string) string {
	t.Helper()
	res := send(t, newAuthRequest(t, http.MethodPost, orgEnvConnectionsURL(org.Slug, ws.ID, envID),
		map[string]any{"name": "Revoked", "driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create connection status = %d", res.StatusCode)
	}
	return fmt.Sprintf("%v", res.BodyFields["id"])
}

func assertRevocationPending(t *testing.T, res testResponse) {
	t.Helper()
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", res.StatusCode)
	}
	body, ok := res.BodyFields["session_revocation"].(map[string]any)
	if !ok || body["status"] != "pending" {
		t.Fatalf("body = %s, want pending session revocation", res.BodyBytes)
	}
}

func TestSessionRevokeSuccessfulRemovalAnswersNoContent(t *testing.T) {
	t.Parallel()
	fake := &fakeRevoker{}
	app, org, ws, tok := setupWorkspaceOwnerWith(t, testAppOptions{revoker: fake})
	envID := defaultEnvironmentID(t, app, ws.ID)
	connID := createSQLiteConnection(t, app, org, ws, envID, tok)

	res := send(t, newAuthRequest(t, http.MethodDelete, orgConnectionURL(org.Slug, ws.ID, connID), nil, tok), app.routes())
	if res.StatusCode != http.StatusNoContent || len(res.BodyBytes) != 0 {
		t.Fatalf("status = %d body = %s, want empty 204", res.StatusCode, res.BodyBytes)
	}
	if !slices.Contains(fake.calls, "connection:"+connID) {
		t.Fatalf("revoker calls = %v, want connection:%s", fake.calls, connID)
	}
	if got := sessionRevokeJobs(t, app); len(got) != 0 {
		t.Fatalf("session_revoke jobs = %d, want 0", len(got))
	}
}

func TestSessionRevokeOrgMemberDemotionClosesSessions(t *testing.T) {
	t.Parallel()
	fake := &fakeRevoker{}
	app := newTestAppWith(t, testAppOptions{revoker: fake})

	_, ownerTok, slug := registerAndLogin(t, app, "owner-demote@example.com", "Owner", "securepass99")
	memberID, _, _ := registerAndLogin(t, app, "member-demote@example.com", "Member", "securepass99")
	addOrgMemberDirect(t, app, slug, "member-demote@example.com")
	path := "/api/v1/orgs/" + slug + "/members/" + memberID

	baseline := send(t, newAuthRequest(t, http.MethodPatch, path, map[string]any{"role": access.BuiltinOrgMemberRole}, ownerTok), app.routes())
	if baseline.StatusCode != http.StatusOK {
		t.Fatalf("baseline status = %d, want 200", baseline.StatusCode)
	}
	fake.calls = nil

	promote := send(t, newAuthRequest(t, http.MethodPatch, path, map[string]any{"role": access.BuiltinOrgAdminRole}, ownerTok), app.routes())
	if promote.StatusCode != http.StatusOK {
		t.Fatalf("promote status = %d, want 200", promote.StatusCode)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("promotion revoked database sessions: %v", fake.calls)
	}

	demote := send(t, newAuthRequest(t, http.MethodPatch, path, map[string]any{"role": access.BuiltinOrgMemberRole}, ownerTok), app.routes())
	if demote.StatusCode != http.StatusOK {
		t.Fatalf("demote status = %d, want 200", demote.StatusCode)
	}
	if len(fake.calls) != 1 || !strings.HasPrefix(fake.calls[0], "org_account:") || !strings.HasSuffix(fake.calls[0], ":"+memberID) {
		t.Fatalf("demotion revoker calls = %v, want one org_account revocation for the member", fake.calls)
	}
}
