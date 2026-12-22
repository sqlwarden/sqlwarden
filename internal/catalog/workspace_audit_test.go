package catalog

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/sqlwarden/internal/access/accesstest"
	"github.com/sqlwarden/internal/database"
)

func TestWorkspaceChangesAreAudited(t *testing.T) {
	f := workspaceFixture()
	ctx := context.Background()
	p := f.principal
	p.Request.ClientIP = netip.MustParseAddr("203.0.113.7")
	f.store.members[[2]int64{1, 42}] = true
	f.workspaces.teams[5] = database.Team{ID: 5, OrgID: 1}

	steps := []struct {
		action, resource, resourceID, key, value string
		run                                      func() error
	}{
		{ActionWorkspaceUpdated, "workspace", "10", "", "", func() error {
			return accesstest.Err(f.service.UpdateWorkspace(ctx, p, updateWorkspaceInputFor(1, 10, UpdateWorkspaceInput{Name: "Renamed"})))
		}},
		{ActionEnvironmentCreated, "environment", "", "workspace_id", "10", func() error {
			_, err := f.service.CreateEnvironment(ctx, p, CreateEnvironmentInput{OrgID: 1, WorkspaceID: 10, EnvironmentInput: EnvironmentInput{Name: "Staging"}})
			return err
		}},
		{ActionEnvironmentUpdated, "environment", "20", "workspace_id", "10", func() error {
			return accesstest.Err(f.service.UpdateEnvironment(ctx, p, updateEnvironmentInputFor(1, 10, 20, UpdateEnvironmentInput{Name: "Prod"})))
		}},
		{ActionEnvironmentDeleted, "environment", "20", "workspace_id", "10", func() error {
			_, err := f.service.DeleteEnvironment(ctx, p, DeleteEnvironmentInput{OrgID: 1, WorkspaceID: 10, EnvironmentID: 20})
			return err
		}},
		{ActionWorkspaceMemberAdded, "workspace", "10", "account_id", "42", func() error {
			return f.service.AddWorkspaceMember(ctx, p, AddWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42})
		}},
		{ActionWorkspaceMemberRemoved, "workspace", "10", "account_id", "42", func() error {
			_, err := f.service.RemoveWorkspaceMember(ctx, p, RemoveWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42})
			return err
		}},
		{ActionWorkspaceTeamAdded, "workspace", "10", "team_id", "5", func() error {
			_, err := f.service.AddWorkspaceTeam(ctx, p, AddWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: 5})
			return err
		}},
		{ActionWorkspaceTeamRemoved, "workspace", "10", "team_id", "5", func() error {
			_, _, err := f.service.RemoveWorkspaceTeam(ctx, p, RemoveWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: 5})
			return err
		}},
	}
	for _, step := range steps {
		f.audit.events = nil
		if err := step.run(); err != nil {
			t.Fatalf("%s: %v", step.action, err)
		}
		if len(f.audit.events) != 1 {
			t.Fatalf("%s: events = %+v", step.action, f.audit.events)
		}
		e := f.audit.events[0]
		if e.Action != step.action || e.Resource != step.resource || (step.resourceID != "" && e.ResourceID != step.resourceID) {
			t.Fatalf("%s: event = %+v", step.action, e)
		}
		if step.key != "" && e.Metadata[step.key] != step.value {
			t.Fatalf("%s: metadata = %v", step.action, e.Metadata)
		}
		if e.Metadata["client_ip"] != "203.0.113.7" {
			t.Fatalf("%s: client_ip = %q", step.action, e.Metadata["client_ip"])
		}
	}
}

func TestRepeatedWorkspaceMembershipChangesAreNotAudited(t *testing.T) {
	f := workspaceFixture()
	ctx := context.Background()
	p := f.principal
	f.store.members[[2]int64{1, 42}] = true
	f.workspaces.teams[5] = database.Team{ID: 5, OrgID: 1}

	if err := f.service.AddWorkspaceMember(ctx, p, AddWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.AddWorkspaceTeam(ctx, p, AddWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: 5}); err != nil {
		t.Fatal(err)
	}
	f.audit.events = nil
	if err := f.service.AddWorkspaceMember(ctx, p, AddWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.AddWorkspaceTeam(ctx, p, AddWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: 5}); err != nil {
		t.Fatal(err)
	}
	if len(f.audit.events) != 0 {
		t.Fatalf("repeated adds audited: %+v", f.audit.events)
	}

	for range 2 {
		if _, err := f.service.RemoveWorkspaceMember(ctx, p, RemoveWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.service.RemoveWorkspaceTeam(ctx, p, RemoveWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: 5}); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.audit.events) != 2 || f.audit.events[0].Action != ActionWorkspaceMemberRemoved || f.audit.events[1].Action != ActionWorkspaceTeamRemoved {
		t.Fatalf("events = %+v, want one member and one team removal", f.audit.events)
	}
	if len(f.revoker.workspaceRevokes) != 2 {
		t.Fatalf("member revokes = %v, want one per removal request", f.revoker.workspaceRevokes)
	}
}

func TestFailedWorkspaceChangesAreNotAudited(t *testing.T) {
	f := workspaceFixture()
	ctx := context.Background()

	f.workspaces.insertEnvErr = errors.New("UNIQUE constraint failed: environments.name")
	if _, err := f.service.CreateEnvironment(ctx, f.principal, CreateEnvironmentInput{OrgID: 1, WorkspaceID: 10, EnvironmentInput: EnvironmentInput{Name: "Staging"}}); err == nil {
		t.Fatal("duplicate environment was created")
	}
	f.workspaces.deleteEnvErr = database.ErrEnvironmentHasConnections
	if _, err := f.service.DeleteEnvironment(ctx, f.principal, DeleteEnvironmentInput{OrgID: 1, WorkspaceID: 10, EnvironmentID: 20}); err == nil {
		t.Fatal("environment with connections was deleted")
	}
	if err := f.service.AddWorkspaceMember(ctx, f.principal, AddWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42}); err == nil {
		t.Fatal("non org member was added")
	}
	if len(f.audit.events) != 0 {
		t.Fatalf("events = %+v", f.audit.events)
	}
}
