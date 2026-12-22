package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/resultstream"
	"github.com/sqlwarden/internal/exports"
	"github.com/sqlwarden/internal/files"
	"github.com/sqlwarden/internal/files/filestore"
	"github.com/sqlwarden/internal/jobs"
)

func TestConnectionExportsUnavailableWithoutRegisteredClassifier(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	account, tok, org := seedOrgOwner(t, app, uniqueEmail(t, "export-unavailable"), "Export Unavailable", "Export Unavailable Org")
	ws := seedWorkspaceForAccount(t, app, org, account, "Export Unavailable WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)
	// Every registered engine ships a classifier, so exercise the unavailable
	// path with a connection whose driver name resolves to no engine.
	conn := seedConnection(t, app, ws.ID, &envID, org.ID, "driver-with-no-engine", "ExportUnavailableConn", "open")
	baseURL := orgConnectionURL(org.Slug, ws.ID, fmt.Sprintf("%d", conn.ID))

	for _, path := range []string{"/exports", "/exports/download"} {
		res := send(t, newAuthRequest(t, http.MethodPost, baseURL+path,
			map[string]any{"sql": "SELECT 1 AS id", "filename": "report"}, tok), app.routes())
		assert.Equal(t, res.StatusCode, http.StatusNotImplemented)
	}

	count, err := testDB(app).NewSelect().Model((*jobs.Record)(nil)).Count(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, count, 0)
}

func TestHandleExportJobFailsBeforeTargetAccessWithoutRegisteredClassifier(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	account, _, org := seedOrgOwner(t, app, uniqueEmail(t, "export-worker-unavailable"), "Export Worker Unavailable", "Export Worker Unavailable Org")
	ws := seedWorkspaceForAccount(t, app, org, account, "Export Worker Unavailable WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)
	conn := seedConnection(t, app, ws.ID, &envID, org.ID, "driver-with-no-engine", "Export Worker Unavailable Conn", "open")

	inputJSON, err := json.Marshal(exports.JobInput{
		AccountID:    account.ID,
		OrgID:        org.ID,
		WorkspaceID:  ws.ID,
		ConnectionID: conn.ID,
		SQL:          "SELECT 7 AS id",
		Format:       "csv",
		Filename:     "worker-export",
	})
	if err != nil {
		t.Fatal(err)
	}

	output, err := app.exportService().RunJob(context.Background(), jobs.Runtime{
		Job:    jobs.Record{ID: database.NewID(), Type: jobs.TypeExportQueryCSV, InputJSON: string(inputJSON)},
		Events: recordingEventWriter{},
	})
	if output != nil {
		t.Fatalf("output = %#v, want nil", output)
	}
	var coded jobs.CodedError
	if !errors.As(err, &coded) {
		t.Fatalf("error = %v, want jobs.CodedError", err)
	}
	assert.Equal(t, coded.Code, "export_classifier_unavailable")
	assert.Equal(t, coded.Retryable, false)
}

type recordingEventWriter struct{}

func (recordingEventWriter) Info(context.Context, string, string, any)  {}
func (recordingEventWriter) Warn(context.Context, string, string, any)  {}
func (recordingEventWriter) Error(context.Context, string, string, any) {}

type lifecycleRuntime struct {
	execution.Runtime
	mu        sync.Mutex
	opens     []execution.OpenRequest
	closes    []execution.SessionID
	closeErrs []error
	streamFn  func(ctx context.Context, w io.Writer) error
	probes    []probeCall
}

type probeCall struct {
	scope execution.Scope
	creds credentials.Credentials
}

func (l *lifecycleRuntime) Open(ctx context.Context, req execution.OpenRequest) (execution.SessionInfo, error) {
	l.mu.Lock()
	l.opens = append(l.opens, req)
	l.mu.Unlock()
	return l.Runtime.Open(ctx, req)
}

func (l *lifecycleRuntime) Close(ctx context.Context, scope execution.Scope, id execution.SessionID) error {
	l.mu.Lock()
	l.closes = append(l.closes, id)
	l.closeErrs = append(l.closeErrs, ctx.Err())
	l.mu.Unlock()
	return l.Runtime.Close(ctx, scope, id)
}

func (l *lifecycleRuntime) Stream(ctx context.Context, scope execution.Scope, id execution.SessionID, req execution.StreamRequest, w io.Writer) (resultstream.StreamResult, error) {
	if l.streamFn != nil {
		return resultstream.StreamResult{}, l.streamFn(ctx, w)
	}
	return l.Runtime.Stream(ctx, scope, id, req, w)
}

func (l *lifecycleRuntime) Probe(ctx context.Context, scope execution.Scope, creds credentials.Credentials, limits execution.Limits, fn func(metadata.SchemaInspector) error) error {
	l.mu.Lock()
	l.probes = append(l.probes, probeCall{scope: scope, creds: creds})
	l.mu.Unlock()
	return l.Runtime.Probe(ctx, scope, creds, limits, fn)
}

func newLifecycleApp(t *testing.T, opts testAppOptions) (*application, *lifecycleRuntime) {
	t.Helper()
	var rt *lifecycleRuntime
	opts.runtime = func(base execution.Runtime) execution.Runtime {
		rt = &lifecycleRuntime{Runtime: base}
		return rt
	}
	return newTestAppWith(t, opts), rt
}

func seedExportJobInput(t *testing.T, app *application, sql string) (exports.JobInput, jobs.Runtime) {
	t.Helper()
	account, _, org := seedOrgOwner(t, app, uniqueEmail(t, "export-lifecycle"), "Export Lifecycle", "Export Lifecycle Org")
	ws := seedWorkspaceForAccount(t, app, org, account, "Export Lifecycle WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)
	conn := insertStructuredConnection(t, app, ws.ID, &envID, "Export Lifecycle Conn", "sqlite",
		map[string]any{"path": filepath.Join(t.TempDir(), "export.db")})
	testEnforcer(app).InvalidateAncestry("connection", conn.ID)
	input := exports.JobInput{
		AccountID: account.ID, OrgID: org.ID, WorkspaceID: ws.ID, ConnectionID: conn.ID,
		SQL: sql, Format: "csv", Filename: "lifecycle",
	}
	inputJSON, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return input, jobs.Runtime{
		Job:    jobs.Record{ID: database.NewID(), Type: jobs.TypeExportQueryCSV, InputJSON: string(inputJSON)},
		Events: recordingEventWriter{},
	}
}

func requireSingleClosedEphemeralSession(t *testing.T, rt *lifecycleRuntime, input exports.JobInput) {
	t.Helper()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	assert.Equal(t, len(rt.opens), 1)
	assert.Equal(t, rt.opens[0].Ephemeral, true)
	assert.Equal(t, rt.opens[0].Scope, execution.Scope{
		OrgID:        strconv.FormatInt(input.OrgID, 10),
		WorkspaceID:  strconv.FormatInt(input.WorkspaceID, 10),
		AccountID:    strconv.FormatInt(input.AccountID, 10),
		ConnectionID: strconv.FormatInt(input.ConnectionID, 10),
	})
	assert.Equal(t, rt.opens[0].Limits, execution.Limits{})
	assert.Equal(t, len(rt.closes), 1)
	if rt.closeErrs[0] != nil {
		t.Fatalf("session was closed with a cancelled context: %v", rt.closeErrs[0])
	}
}

func TestHandleExportJobClosesEphemeralSessionOnSuccess(t *testing.T) {
	t.Parallel()
	app, rt := newLifecycleApp(t, testAppOptions{})
	input, job := seedExportJobInput(t, app, "SELECT 1 AS id")

	output, err := app.exportService().RunJob(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	result, ok := output.(exports.JobOutput)
	if !ok {
		t.Fatalf("output = %#v, want exports.JobOutput", output)
	}
	assert.Equal(t, result.RowCount, int64(1))
	requireSingleClosedEphemeralSession(t, rt, input)
}

func TestHandleExportJobClosesEphemeralSessionOnStreamError(t *testing.T) {
	t.Parallel()
	app, rt := newLifecycleApp(t, testAppOptions{})
	input, job := seedExportJobInput(t, app, "SELECT * FROM table_that_does_not_exist")

	output, err := app.exportService().RunJob(context.Background(), job)
	if err == nil || output != nil {
		t.Fatalf("output = %#v, err = %v, want failure", output, err)
	}
	requireSingleClosedEphemeralSession(t, rt, input)
}

func TestHandleExportJobClosesEphemeralSessionOnCancel(t *testing.T) {
	t.Parallel()
	app, rt := newLifecycleApp(t, testAppOptions{})
	input, job := seedExportJobInput(t, app, "SELECT 1 AS id")

	ctx, cancel := context.WithCancel(context.Background())
	rt.streamFn = func(ctx context.Context, _ io.Writer) error {
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}
	_, err := app.exportService().RunJob(ctx, job)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	requireSingleClosedEphemeralSession(t, rt, input)
}

func TestHandleExportJobBlockedTargetOpensNoSession(t *testing.T) {
	t.Parallel()
	app, rt := newLifecycleApp(t, testAppOptions{})
	_, job := seedExportJobInput(t, app, "SELECT 1 AS id")
	updateInstanceSettingsForTest(t, app, func(s *database.InstanceSettings) {
		s.SQLiteLocalTargetsEnabled = false
	})

	_, err := app.exportService().RunJob(context.Background(), job)
	var coded jobs.CodedError
	if !errors.As(err, &coded) {
		t.Fatalf("error = %v, want jobs.CodedError", err)
	}
	assert.Equal(t, coded.Code, "export_target_blocked")
	assert.Equal(t, coded.Retryable, false)
	assert.Equal(t, len(rt.closes), 0)
}

func TestTestConnectionProbesWithCallerCredentials(t *testing.T) {
	t.Parallel()
	app, rt := newLifecycleApp(t, testAppOptions{})

	_, tok, slug := registerAndLogin(t, app, "conn-test-probe@example.com", "Conn Test Probe", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Probe WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID, _ := strconv.ParseInt(fmt.Sprintf("%v", wsRes.BodyFields["id"]), 10, 64)
	envID := defaultEnvironmentID(t, app, wsID)

	res := send(t, newAuthRequest(t, http.MethodPost, orgEnvConnectionsURL(slug, wsID, envID)+"/test",
		map[string]any{"driver": "sqlite", "params": map[string]any{"path": ":memory:"}}, tok), app.routes())
	assert.Equal(t, res.StatusCode, http.StatusOK)
	assert.Equal(t, res.BodyFields["ok"], true)

	assert.Equal(t, len(rt.probes), 1)
	assert.Equal(t, rt.probes[0].creds.Driver, "sqlite")
	assert.Equal(t, rt.probes[0].creds.DSN, "file::memory:")
	assert.Equal(t, rt.probes[0].scope.ConnectionID, "")
	assert.Equal(t, rt.probes[0].scope.WorkspaceID, strconv.FormatInt(wsID, 10))
	assert.Equal(t, len(rt.opens), 0)
}

type failingPutStores struct{ files.StoreResolver }

func (f failingPutStores) Store(ctx context.Context, backendID string) (filestore.Store, error) {
	store, err := f.StoreResolver.Store(ctx, backendID)
	if err != nil {
		return nil, err
	}
	return failingPutStore{Store: store}, nil
}

type failingPutStore struct{ filestore.Store }

var errTestDiskFull = errors.New("disk full")

func (failingPutStore) Put(_ context.Context, _ string, content io.Reader) (filestore.StoredObject, error) {
	_, _ = content.Read(make([]byte, 1))
	return filestore.StoredObject{}, errTestDiskFull
}

func TestHandleExportJobAbandonedPipeStopsStreamAndClosesSession(t *testing.T) {
	t.Parallel()
	app, rt := newLifecycleApp(t, testAppOptions{fileStores: func(base files.StoreResolver) files.StoreResolver {
		return failingPutStores{StoreResolver: base}
	}})
	input, job := seedExportJobInput(t, app, "SELECT 1 AS id")

	streamDone := make(chan struct{})
	rt.streamFn = func(_ context.Context, w io.Writer) error {
		defer close(streamDone)
		chunk := make([]byte, 4096)
		for {
			if _, err := w.Write(chunk); err != nil {
				return err
			}
		}
	}
	_, err := app.exportService().RunJob(context.Background(), job)
	if !errors.Is(err, errTestDiskFull) {
		t.Fatalf("err = %v, want the write failure", err)
	}
	select {
	case <-streamDone:
	default:
		t.Fatal("stream goroutine was still running when the job returned")
	}
	requireSingleClosedEphemeralSession(t, rt, input)
}

func TestTestConnectionFailureDoesNotEchoCallerSecrets(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)

	_, tok, slug := registerAndLogin(t, app, "conn-test-secret@example.com", "Conn Test Secret", "securepass99")
	wsRes := send(t, newAuthRequest(t, http.MethodPost, "/api/v1/orgs/"+slug+"/workspaces",
		map[string]any{"name": "Secret WS"}, tok), app.routes())
	assert.Equal(t, wsRes.StatusCode, http.StatusCreated)
	wsID, _ := strconv.ParseInt(fmt.Sprintf("%v", wsRes.BodyFields["id"]), 10, 64)
	envID := defaultEnvironmentID(t, app, wsID)

	const secret = "s3cr3t-Passw0rd-xyz"
	for name, driver := range map[string]string{"postgres": "postgres", "mysql": "mysql"} {
		res := send(t, newAuthRequest(t, http.MethodPost, orgEnvConnectionsURL(slug, wsID, envID)+"/test",
			map[string]any{
				"driver":  driver,
				"params":  map[string]any{"host": "localhost", "port": "19999", "database": "test", "username": "test"},
				"secrets": map[string]any{"password": secret},
			}, tok), app.routes())
		if strings.Contains(string(res.BodyBytes), secret) {
			t.Fatalf("%s: response echoes the caller password: %s", name, res.BodyBytes)
		}
	}
}

func TestDownloadConnectionExportAbortsConnectionOnMidStreamFailure(t *testing.T) {
	t.Parallel()
	app, rt := newLifecycleApp(t, testAppOptions{})
	account, tok, org := seedOrgOwner(t, app, uniqueEmail(t, "export-abort"), "Export Abort", "Export Abort Org")
	ws := seedWorkspaceForAccount(t, app, org, account, "Export Abort WS", "")
	envID := defaultEnvironmentID(t, app, ws.ID)
	conn := insertStructuredConnection(t, app, ws.ID, &envID, "Export Abort Conn", "sqlite",
		map[string]any{"path": filepath.Join(t.TempDir(), "export.db")})
	testEnforcer(app).InvalidateAncestry("connection", conn.ID)
	connURL := orgConnectionURL(org.Slug, ws.ID, strconv.FormatInt(conn.ID, 10))
	sessionID := connectCharacterizationSession(t, app, connURL, tok)

	rt.streamFn = func(_ context.Context, w io.Writer) error {
		if _, err := io.WriteString(w, "id\n1\n"); err != nil {
			return err
		}
		return errors.New("target connection lost")
	}

	srv := httptest.NewServer(app.routes())
	t.Cleanup(srv.Close)
	body, err := json.Marshal(map[string]any{"sql": "SELECT 1 AS id", "filename": "report"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, srv.URL+connURL+"/exports/download", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Warden-Session", sessionID)

	res, err := srv.Client().Do(req)
	if err != nil {
		return
	}
	defer func() { _ = res.Body.Close() }()
	if _, err := io.ReadAll(res.Body); err == nil {
		t.Fatalf("status %d with a complete body, want the connection aborted", res.StatusCode)
	}
}
