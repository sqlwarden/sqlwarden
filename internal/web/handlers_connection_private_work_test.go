package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/resultstream"
	"github.com/sqlwarden/internal/exports"
	"github.com/sqlwarden/internal/jobs"
)

// heldStreamRuntime holds a stream between the opening of its session and its
// query, and keeps the error of that query in streamErr. revokeErr is added to the
// result of a connection's revocation.
type heldStreamRuntime struct {
	execution.Runtime
	streaming chan struct{}
	proceed   chan struct{}
	streamErr error
	revokeErr error
}

func (r *heldStreamRuntime) Stream(ctx context.Context, scope execution.Scope, id execution.SessionID, req execution.StreamRequest, w io.Writer) (resultstream.StreamResult, error) {
	close(r.streaming)
	<-r.proceed
	res, err := r.Runtime.Stream(ctx, scope, id, req, w)
	r.streamErr = err
	return res, err
}

func (r *heldStreamRuntime) RevokeConnection(ctx context.Context, connID string) (int, error) {
	n, err := r.Runtime.RevokeConnection(ctx, connID)
	return n, errors.Join(err, r.revokeErr)
}

// privateWorkFixture is a connection of Maria's workspace, where Tom is a member.
type privateWorkFixture struct {
	app      *application
	org      database.Organization
	ws       database.Workspace
	conn     database.Connection
	mariaTok string
	tom      database.Account
	tomTok   string
}

func newPrivateWorkFixture(t *testing.T, opts testAppOptions) privateWorkFixture {
	t.Helper()
	app, org, ws, mariaTok := setupWorkspaceOwnerWith(t, opts)
	tom, tomTok := addWorkspaceMemberForFiles(t, app, org, ws, uniqueEmail(t, "tom"))
	envID := defaultEnvironmentID(t, app, ws.ID)
	conn := insertStructuredConnection(t, app, ws.ID, &envID, "Reports", "sqlite",
		map[string]any{"path": filepath.Join(t.TempDir(), "old.db")})
	testEnforcer(app).InvalidateAncestry("connection", conn.ID)
	roleID := createRoleForTest(t, app, org.ID, nil, "connection", "conn:dql")
	granted := grantWorkspacePolicyRole(t, app, mariaTok, org.Slug, strconv.FormatInt(ws.ID, 10), roleID, "account", tom.ID, "connection", conn.ID)
	assert.Equal(t, granted.StatusCode, http.StatusNoContent)
	return privateWorkFixture{app: app, org: org, ws: ws, conn: conn, mariaTok: mariaTok, tom: tom, tomTok: tomTok}
}

func (f privateWorkFixture) moveTarget(t *testing.T, force bool) testResponse {
	t.Helper()
	return send(t, newAuthRequest(t, http.MethodPatch, orgConnectionURL(f.org.Slug, f.ws.ID, strconv.FormatInt(f.conn.ID, 10)),
		map[string]any{"params": map[string]any{"path": filepath.Join(t.TempDir(), "new.db")}, "force": force}, f.mariaTok), f.app.routes())
}

// requireRefusedWithoutForce checks that the work blocks the update and that
// neither user can see it in the session list.
func (f privateWorkFixture) requireRefusedWithoutForce(t *testing.T) {
	t.Helper()
	res := f.moveTarget(t, false)
	assert.Equal(t, res.StatusCode, http.StatusConflict)
	assert.Equal(t, res.ErrorCode(), "connection_active_sessions")
	for _, tok := range []string{f.mariaTok, f.tomTok} {
		listed := send(t, newOrgRequest(t, http.MethodGet,
			fmt.Sprintf("/api/v1/orgs/%s/workspaces/%d/sessions", f.org.Slug, f.ws.ID), tok), f.app.routes())
		assert.Equal(t, listed.StatusCode, http.StatusOK)
		items, ok := listed.BodyFields["items"].([]any)
		if !ok || len(items) != 0 {
			t.Fatalf("sessions = %s, want none", listed.BodyBytes)
		}
	}
}

func TestUpdateConnectionTargetDuringAnExportRequiresForce(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		revokeErr error
		status    int
	}{
		"session ended":         {status: http.StatusOK},
		"session still closing": {revokeErr: execution.ErrStillClosing, status: http.StatusAccepted},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			held := &heldStreamRuntime{streaming: make(chan struct{}), proceed: make(chan struct{}), revokeErr: tc.revokeErr}
			f := newPrivateWorkFixture(t, testAppOptions{runtime: func(base execution.Runtime) execution.Runtime {
				held.Runtime = base
				return held
			}})
			input, err := json.Marshal(exports.JobInput{AccountID: f.tom.ID, OrgID: f.org.ID, WorkspaceID: f.ws.ID, ConnectionID: f.conn.ID, SQL: "SELECT 1 AS id", Format: "csv", Filename: "report"})
			if err != nil {
				t.Fatal(err)
			}
			exported := make(chan error, 1)
			go func() {
				_, err := f.app.exportService().RunJob(context.Background(), jobs.Runtime{
					Job:    jobs.Record{ID: database.NewID(), Type: jobs.TypeExportQueryCSV, InputJSON: string(input)},
					Events: recordingEventWriter{},
				})
				exported <- err
			}()
			finish := sync.OnceValue(func() error {
				close(held.proceed)
				return <-exported
			})
			t.Cleanup(func() { _ = finish() })
			select {
			case <-held.streaming:
			case err := <-exported:
				exported <- err
				t.Fatalf("export ended before it streamed: %v", err)
			}

			f.requireRefusedWithoutForce(t)
			assert.Equal(t, f.moveTarget(t, true).StatusCode, tc.status)
			if err := finish(); err == nil || !errors.Is(held.streamErr, execution.ErrSessionNotFound) {
				t.Fatalf("export after the forced update = %v, stream = %v, want its session gone", err, held.streamErr)
			}
		})
	}
}

func TestUpdateConnectionTargetDuringAPrivateOpenRequiresForce(t *testing.T) {
	t.Parallel()
	f := newPrivateWorkFixture(t, testAppOptions{})
	opening := testConnManager(t, f.app).Begin(connection.Owner{
		AccountID:    strconv.FormatInt(f.tom.ID, 10),
		ConnectionID: strconv.FormatInt(f.conn.ID, 10),
		OrgID:        strconv.FormatInt(f.org.ID, 10),
		WorkspaceID:  strconv.FormatInt(f.ws.ID, 10),
		Private:      true,
	})
	defer opening.End()

	f.requireRefusedWithoutForce(t)
	assert.Equal(t, f.moveTarget(t, true).StatusCode, http.StatusOK)
	_, _, err := opening.Session(context.Background(), "sqlite", func(context.Context) (connection.Target, error) {
		t.Error("a revoked opening connected to the target")
		return connection.Target{}, errors.New("unexpected connect")
	})
	if !errors.Is(err, connection.ErrOpeningRevoked) {
		t.Fatalf("private open after the forced update = %v, want ErrOpeningRevoked", err)
	}
}
