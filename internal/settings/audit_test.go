package settings_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/settings"
)

type recordingAudit struct {
	events []audit.Event
	err    error
}

func (r *recordingAudit) Write(_ context.Context, event audit.Event) error {
	r.events = append(r.events, event)
	return r.err
}

func newAuditedService(store *fakeStore, writer audit.Writer) *settings.Service {
	return settings.New(settings.Deps{
		Store:    store,
		Requirer: access.NewRequirer(fakeDirectory{}, fakePolicy{}),
		Sealer:   fakeSealer{},
		Audit:    writer,
	})
}

func TestSettingsMutationsEmitAuditWithoutValues(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	store.orgs[testOrg] = database.OrganizationRuntimeSettings{OrgID: testOrg}
	recorder := &recordingAudit{}
	svc := newAuditedService(store, recorder)

	if _, err := svc.UpdateInstance(ctx, instanceAdmin(adminID), settings.UpdateInstanceInput{
		InstanceName:             ptr("Renamed Instance"),
		AgentMaxSessionsPerGrant: ptr(3), AgentMaxSessionsPerAccount: ptr(5), AgentMaxSessionsPerConnection: ptr(21),
		AgentMaxActionSeconds: ptr(int64(16)), AgentMaxResultRows: ptr(501), AgentMaxResultBytes: ptr(int64(1000)), AgentMaxActionsPerMinute: ptr(31),
		SMTPPassword: set("smtp-secret-value"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateOrg(ctx, account(writerID), updateOrgInputFor(testOrg, settings.UpdateOrgInput{
		AgentMaxSessionsPerGrant: set(1), AgentMaxSessionsPerAccount: set(2), AgentMaxSessionsPerConnection: set(10),
		AgentMaxActionSeconds: set(int64(5)), AgentMaxResultRows: set(100), AgentMaxResultBytes: set(int64(500)), AgentMaxActionsPerMinute: set(15),
		QueryHistoryMode: set(settings.HistoryModeLocal),
	})); err != nil {
		t.Fatal(err)
	}
	if err := svc.PurgeOrgHistory(ctx, account(writerID), settings.PurgeOrgHistoryInput{OrgID: testOrg}); err != nil {
		t.Fatal(err)
	}
	if err := svc.PurgeOrgFavorites(ctx, account(writerID), settings.PurgeOrgFavoritesInput{OrgID: testOrg}); err != nil {
		t.Fatal(err)
	}

	orgID := strconv.FormatInt(testOrg, 10)
	want := []struct {
		action, resourceID, changed string
		orgScoped                   bool
	}{
		{settings.ActionInstanceSettingsUpdated, settings.InstanceKey, "instance_name,agent_max_sessions_per_grant,agent_max_sessions_per_account,agent_max_sessions_per_connection,agent_max_action_seconds,agent_max_result_rows,agent_max_result_bytes,agent_max_actions_per_minute,smtp_password", false},
		{settings.ActionOrgSettingsUpdated, orgID, "agent_max_sessions_per_grant,agent_max_sessions_per_account,agent_max_sessions_per_connection,agent_max_action_seconds,agent_max_result_rows,agent_max_result_bytes,agent_max_actions_per_minute,query_history_mode", true},
		{settings.ActionOrgHistoryPurged, orgID, "", true},
		{settings.ActionOrgFavoritesPurged, orgID, "", true},
	}
	if len(recorder.events) != len(want) {
		t.Fatalf("audit events = %+v, want %d", recorder.events, len(want))
	}
	for i, w := range want {
		event := recorder.events[i]
		if event.Action != w.action || event.Resource != "settings" || event.ResourceID != w.resourceID || event.Outcome != audit.OutcomeSuccess || event.Metadata["changed"] != w.changed {
			t.Fatalf("event %d = %+v", i, event)
		}
		if w.orgScoped != (event.OrgID != nil) || (w.orgScoped && *event.OrgID != testOrg) {
			t.Fatalf("event %d org = %v", i, event.OrgID)
		}
		for _, value := range event.Metadata {
			if strings.Contains(value, "smtp-secret-value") || strings.Contains(value, "Renamed Instance") {
				t.Fatalf("event %d leaks a value: %v", i, event.Metadata)
			}
		}
	}
}

func TestSettingsAuditFailureDoesNotFailMutation(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	store.orgs[testOrg] = database.OrganizationRuntimeSettings{OrgID: testOrg}
	svc := newAuditedService(store, &recordingAudit{err: errors.New("audit down")})

	if _, err := svc.UpdateInstance(ctx, instanceAdmin(adminID), settings.UpdateInstanceInput{InstanceName: ptr("Renamed")}); err != nil {
		t.Fatalf("UpdateInstance: %v", err)
	}
	if _, err := svc.UpdateOrg(ctx, account(writerID), updateOrgInputFor(testOrg, settings.UpdateOrgInput{QueryHistoryMode: set(settings.HistoryModeLocal)})); err != nil {
		t.Fatalf("UpdateOrg: %v", err)
	}
	if err := svc.PurgeOrgHistory(ctx, account(writerID), settings.PurgeOrgHistoryInput{OrgID: testOrg}); err != nil {
		t.Fatalf("PurgeOrgHistory: %v", err)
	}
	if err := svc.PurgeOrgFavorites(ctx, account(writerID), settings.PurgeOrgFavoritesInput{OrgID: testOrg}); err != nil {
		t.Fatalf("PurgeOrgFavorites: %v", err)
	}
}
