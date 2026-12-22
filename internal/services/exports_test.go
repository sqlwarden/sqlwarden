package services

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/resultstream"
	"github.com/sqlwarden/internal/exports"
	"github.com/sqlwarden/internal/files"
	"github.com/sqlwarden/internal/files/filestore"
	"github.com/sqlwarden/internal/jobs"
	"github.com/sqlwarden/internal/settings"
)

const exportedCSV = "id\n1\n"

// streamRuntime streams one fixed result and records the limits it was given.
type streamRuntime struct {
	execution.Runtime
	mu     sync.Mutex
	limits []execution.Limits
}

func (*streamRuntime) Open(_ context.Context, req execution.OpenRequest) (execution.SessionInfo, error) {
	return execution.SessionInfo{ID: "export", Scope: req.Scope}, nil
}

func (*streamRuntime) Close(context.Context, execution.Scope, execution.SessionID) error { return nil }

func (r *streamRuntime) Stream(_ context.Context, _ execution.Scope, _ execution.SessionID, req execution.StreamRequest, w io.Writer) (resultstream.StreamResult, error) {
	r.mu.Lock()
	r.limits = append(r.limits, req.Limits)
	r.mu.Unlock()
	n, err := io.WriteString(w, exportedCSV)
	return resultstream.StreamResult{Rows: 1, Bytes: int64(n)}, err
}

type singleFileStore struct{ store filestore.Store }

func (singleFileStore) ActiveBackendID() string { return database.DefaultFileStorageBackendID }

func (s singleFileStore) Store(context.Context, string) (filestore.Store, error) { return s.store, nil }

type discardEvents struct{}

func (discardEvents) Info(context.Context, string, string, any)  {}
func (discardEvents) Warn(context.Context, string, string, any)  {}
func (discardEvents) Error(context.Context, string, string, any) {}

// The registry and the services are built once, so an export that starts after
// a settings change must still run under the new settings.
func TestExportJobWritesWorkspaceFileUnderCurrentSettings(t *testing.T) {
	ctx := context.Background()
	deps := newTestDeps(t)
	runtime := &streamRuntime{Runtime: deps.Runtime}
	deps.Runtime = runtime
	store, err := filestore.NewFilesystem(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	deps.FileStores = singleFileStore{store: store}
	if err := settings.InitializeInstanceBaseURL(ctx, deps.DB, "https://sqlwarden.example.com"); err != nil {
		t.Fatal(err)
	}
	svc, infra, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := infra.JobRegistry()
	if err != nil {
		t.Fatal(err)
	}
	definition, _ := registry.Definition(jobs.TypeExportQueryCSV)

	org, owner := seedOwnedOrg(t, svc, deps, "export-wiring")
	principal := accountPrincipal(owner.ID)
	workspaceInput := catalog.CreateWorkspaceInput{Name: "Exports"}
	workspaceInput.OrgID = org.ID
	ws, err := svc.Catalog.CreateWorkspace(ctx, principal, workspaceInput)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := deps.DB.InsertConnection(ctx, ws.ID, nil, "target", "postgres", "open")
	if err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(exports.JobInput{AccountID: owner.ID, OrgID: org.ID, WorkspaceID: ws.ID, ConnectionID: conn.ID, SQL: "SELECT 1", Format: "csv"})
	if err != nil {
		t.Fatal(err)
	}

	admin := access.Principal{Subject: principal.Subject, InstanceAdmin: true}
	for _, limit := range []int64{4096, 8192} {
		if _, err := svc.Settings.UpdateInstance(ctx, admin, settings.UpdateInstanceInput{ExportsBackgroundMaxBytes: &limit}); err != nil {
			t.Fatal(err)
		}
		out, err := definition.Handler.Handle(ctx, jobs.Runtime{Job: jobs.Record{InputJSON: string(input)}, Events: discardEvents{}})
		if err != nil {
			t.Fatal(err)
		}
		assert.Equal(t, runtime.limits[len(runtime.limits)-1].MaxBytes, limit)

		content, err := svc.Files.ReadContent(ctx, principal, files.ReadContentInput{
			Scope:  files.Scope{OrgID: org.ID, WorkspaceID: ws.ID, Visibility: files.VisibilityPrivate},
			FileID: out.(exports.JobOutput).FileID,
		})
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(content.Reader)
		_ = content.Reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		assert.Equal(t, string(data), exportedCSV)
	}
}
