package catalog

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine"
)

var _ Store = (*database.DB)(nil)

func TestConnectionMutationsEmitAudit(t *testing.T) {
	service, _, _, principal := catalogFixture()
	recorder := &auditRecorder{}
	service.deps.Audit = recorder
	ctx := context.Background()
	secret := "hunter2-secret"
	env := int64(20)

	view, err := service.Create(ctx, principal, CreateInput{OrgID: 1, WorkspaceID: 10, EnvironmentID: &env, Name: "new", Driver: "fake", Params: engine.Params{"host": "db"}, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &secret}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	name := "renamed"
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: view.ID}
	if _, err := service.Update(ctx, principal, updateInputFor(ref, UpdateInput{Name: &name, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &secret}})); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if _, err := service.Delete(ctx, principal, ref); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if len(recorder.events) != 3 {
		t.Fatalf("audit events = %+v, want 3", recorder.events)
	}
	for i, action := range []string{ActionConnectionCreated, ActionConnectionUpdated, ActionConnectionDeleted} {
		event := recorder.events[i]
		if event.Action != action || event.Resource != "connection" || event.ResourceID != strconv.FormatInt(view.ID, 10) || event.Outcome != audit.OutcomeSuccess || event.OrgID == nil || *event.OrgID != 1 {
			t.Fatalf("event %d = %+v", i, event)
		}
		if event.Metadata["workspace_id"] != "10" || event.Metadata["environment_id"] != "20" || event.Metadata["engine"] != "fake" {
			t.Fatalf("event %d metadata = %v", i, event.Metadata)
		}
		for _, value := range event.Metadata {
			if strings.Contains(value, secret) || strings.Contains(value, "fake://") {
				t.Fatalf("event %d metadata leaks sensitive value: %v", i, event.Metadata)
			}
		}
	}
	if got := recorder.events[1].Metadata["changed"]; got != "name,secrets" {
		t.Fatalf("update changed = %q, want name,secrets", got)
	}
}

func TestConnectionAuditFailureDoesNotFailMutation(t *testing.T) {
	service, store, _, principal := catalogFixture()
	service.deps.Audit = failingAudit{}
	ctx := context.Background()

	view, err := service.Create(ctx, principal, CreateInput{OrgID: 1, WorkspaceID: 10, Name: "new", Driver: "fake", Params: engine.Params{"host": "db"}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	name := "renamed"
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: view.ID}
	if _, err := service.Update(ctx, principal, updateInputFor(ref, UpdateInput{Name: &name})); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if _, err := service.Delete(ctx, principal, ref); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := store.connections[view.ID]; ok {
		t.Fatal("connection was not deleted")
	}
}
