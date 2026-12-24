package catalog

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/access/accesstest"
	"github.com/sqlwarden/internal/database"
)

func TestAddWorkspaceMemberRequiresOrgMember(t *testing.T) {
	f := workspaceFixture()
	ctx := context.Background()
	var validation *ValidationError

	if err := f.service.AddWorkspaceMember(ctx, f.principal, AddWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 0}); !errors.As(err, &validation) || validation.Fields["account_id"] != "Account is required." {
		t.Fatalf("error = %v, want account validation", err)
	}
	accesstest.AssertNotFound(t, f.service.AddWorkspaceMember(ctx, f.principal, AddWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42}), "non org member")
	if len(f.workspaces.members) != 0 {
		t.Fatal("non org member was added")
	}

	f.store.members[[2]int64{1, 42}] = true
	if err := f.service.AddWorkspaceMember(ctx, f.principal, AddWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42}); err != nil {
		t.Fatal(err)
	}
	if !f.workspaces.members[[2]int64{10, 42}] || f.workspaces.addMemberCreator == nil || *f.workspaces.addMemberCreator != 7 {
		t.Fatalf("members=%v creator=%v", f.workspaces.members, f.workspaces.addMemberCreator)
	}
	if len(f.cache.principals) != 1 || f.cache.principals[0] != [2]int64{1, 42} {
		t.Fatalf("cache = %+v", f.cache.principals)
	}
}

func TestRemoveWorkspaceMemberRevokesDatabaseSessions(t *testing.T) {
	f := workspaceFixture()
	f.workspaces.members[[2]int64{10, 42}] = true
	status, err := f.service.RemoveWorkspaceMember(context.Background(), f.principal, RemoveWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42})
	if err != nil {
		t.Fatal(err)
	}
	if status.Pending {
		t.Fatalf("status = %+v, want nothing pending", status)
	}
	if f.workspaces.members[[2]int64{10, 42}] {
		t.Fatal("member was not removed")
	}
	if len(f.revoker.workspaceRevokes) != 1 || f.revoker.workspaceRevokes[0] != [2]string{"10", "42"} {
		t.Fatalf("revokes = %v", f.revoker.workspaceRevokes)
	}
	if len(f.cache.principals) != 1 || f.cache.principals[0] != [2]int64{1, 42} {
		t.Fatalf("cache = %+v", f.cache.principals)
	}
}

func TestRemoveWorkspaceMemberRevocationFailureDoesNotFailRemoval(t *testing.T) {
	f := workspaceFixture()
	f.revoker.workspaceErr = errors.New("runtime unavailable")
	status, err := f.service.RemoveWorkspaceMember(context.Background(), f.principal, RemoveWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42})
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if !status.Pending {
		t.Fatalf("status = %+v, want pending after a failed revocation", status)
	}
}

func TestRemoveWorkspaceMemberReportsQueuedRevocation(t *testing.T) {
	f := workspaceFixture()
	f.revoker.pending = true
	status, err := f.service.RemoveWorkspaceMember(context.Background(), f.principal, RemoveWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42})
	if err != nil {
		t.Fatal(err)
	}
	if !status.Pending {
		t.Fatalf("status = %+v, want pending", status)
	}
}

func TestAddWorkspaceTeamRequiresOrgTeamAndRevokesMembers(t *testing.T) {
	f := workspaceFixture()
	ctx := context.Background()
	var validation *ValidationError
	f.workspaces.teams[5] = database.Team{ID: 5, OrgID: 1}
	f.workspaces.teams[6] = database.Team{ID: 6, OrgID: 2}
	f.workspaces.teamMembers[5] = []int64{42, 43}

	if _, err := f.service.AddWorkspaceTeam(ctx, f.principal, AddWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: 0}); !errors.As(err, &validation) || validation.Fields["team_id"] != "Team is required." {
		t.Fatalf("error = %v, want team validation", err)
	}
	for _, teamID := range []int64{6, 99} {
		if _, err := f.service.AddWorkspaceTeam(ctx, f.principal, AddWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: teamID}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("team %d error = %v, want ErrNotFound", teamID, err)
		}
	}

	affected, err := f.service.AddWorkspaceTeam(ctx, f.principal, AddWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: 5})
	if err != nil || affected != 2 {
		t.Fatalf("AddWorkspaceTeam = %d, %v", affected, err)
	}
	if len(f.revoker.workspaceRevokes) != 2 || len(f.cache.principals) != 2 {
		t.Fatalf("revokes=%v cache=%v", f.revoker.workspaceRevokes, f.cache.principals)
	}
}

func TestRemoveWorkspaceTeamRevokesMembersCollectedBeforeRemoval(t *testing.T) {
	f := workspaceFixture()
	f.workspaces.workspaceTeams[[2]int64{10, 5}] = true
	f.workspaces.teamMembers[5] = []int64{42, 43}

	affected, status, err := f.service.RemoveWorkspaceTeam(context.Background(), f.principal, RemoveWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: 5})
	if err != nil || affected != 2 || status.Pending {
		t.Fatalf("RemoveWorkspaceTeam = %d, %+v, %v", affected, status, err)
	}
	if f.workspaces.workspaceTeams[[2]int64{10, 5}] {
		t.Fatal("team was not removed")
	}
	want := [][2]string{{"10", "42"}, {"10", "43"}}
	slices.SortFunc(f.revoker.workspaceRevokes, func(a, b [2]string) int { return slices.Compare(a[:], b[:]) })
	if len(f.revoker.workspaceRevokes) != 2 || f.revoker.workspaceRevokes[0] != want[0] || f.revoker.workspaceRevokes[1] != want[1] {
		t.Fatalf("revokes = %v", f.revoker.workspaceRevokes)
	}
}

// Closing sessions can take a while. Until the cached memberships are dropped, the
// account could connect again in that time.
func TestMembershipCacheIsDroppedBeforeSessionsAreRevoked(t *testing.T) {
	ctx := context.Background()
	for name, revoke := range map[string]func(f workspaceFixtureParts) error{
		"RemoveWorkspaceMember": func(f workspaceFixtureParts) error {
			_, err := f.service.RemoveWorkspaceMember(ctx, f.principal, RemoveWorkspaceMemberInput{OrgID: 1, WorkspaceID: 10, AccountID: 42})
			return err
		},
		"RemoveWorkspaceTeam": func(f workspaceFixtureParts) error {
			f.workspaces.workspaceTeams[[2]int64{10, 5}] = true
			f.workspaces.teamMembers[5] = []int64{42}
			_, _, err := f.service.RemoveWorkspaceTeam(ctx, f.principal, RemoveWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: 5})
			return err
		},
		"AddWorkspaceTeam": func(f workspaceFixtureParts) error {
			f.workspaces.teams[5] = database.Team{ID: 5, OrgID: 1}
			f.workspaces.teamMembers[5] = []int64{42}
			_, err := f.service.AddWorkspaceTeam(ctx, f.principal, AddWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: 5})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := workspaceFixture()
			revokes := 0
			f.revoker.onRevoke = func() {
				revokes++
				if len(f.cache.principals) == 0 {
					t.Error("sessions were revoked while the old memberships were still cached")
				}
			}
			if err := revoke(f); err != nil {
				t.Fatal(err)
			}
			if revokes != 1 {
				t.Fatalf("revocations = %d, want 1", revokes)
			}
		})
	}
}

func TestListWorkspaceMembersScopesToWorkspace(t *testing.T) {
	f := workspaceFixture()
	_, err := f.service.ListWorkspaceMembers(context.Background(), f.principal, ListWorkspaceMembersInput{OrgID: 1, WorkspaceID: 10, Params: database.ListWorkspaceMembersParams{WorkspaceID: 11, Page: 1, PageSize: 25}})
	if err != nil || f.workspaces.memberParams.WorkspaceID != 10 {
		t.Fatalf("ListWorkspaceMembers params = %+v, %v", f.workspaces.memberParams, err)
	}
}

func TestRemoveWorkspaceTeamReportsPendingOnRevocationFailure(t *testing.T) {
	f := workspaceFixture()
	f.workspaces.workspaceTeams[[2]int64{10, 5}] = true
	f.workspaces.teamMembers[5] = []int64{42}
	f.revoker.workspaceErr = errors.New("runtime unavailable")

	_, status, err := f.service.RemoveWorkspaceTeam(context.Background(), f.principal, RemoveWorkspaceTeamInput{OrgID: 1, WorkspaceID: 10, TeamID: 5})
	if err != nil {
		t.Fatal(err)
	}
	if !status.Pending {
		t.Fatalf("status = %+v, want pending", status)
	}
	if f.workspaces.workspaceTeams[[2]int64{10, 5}] {
		t.Fatal("team was not removed")
	}
}

func TestWorkspaceMethodsRequireExactlyTheirPermission(t *testing.T) {
	ctx := context.Background()
	calls := workspaceCalls(1, 10, 20)
	calls["create workspace"] = func(s *Service, p access.Principal) error {
		in := CreateWorkspaceInput{Name: "x"}
		in.OrgID = 1
		_, err := s.CreateWorkspace(ctx, p, in)
		return err
	}
	required := map[string]string{
		"create workspace":       access.PermWsCreate,
		"update workspace":       access.PermWsWrite,
		"delete workspace":       access.PermWsDelete,
		"list members":           access.PermPolicyRead,
		"list effective members": access.PermPolicyRead,
		"list teams":             access.PermPolicyRead,
		"add member":             access.PermPolicyModify,
		"remove member":          access.PermPolicyModify,
		"add team":               access.PermPolicyModify,
		"remove team":            access.PermPolicyModify,
	}
	seed := func(f workspaceFixtureParts) {
		f.workspaces.teams[5] = database.Team{ID: 5, OrgID: 1}
		f.workspaces.workspaceTeams[[2]int64{10, 5}] = true
		f.workspaces.members[[2]int64{10, 7}] = true
	}

	for label, permission := range required {
		t.Run(label+"/only expected permission", func(t *testing.T) {
			f := workspaceFixture()
			seed(f)
			setPermissions(f.service, permission)
			if err := calls[label](f.service, f.principal); err != nil {
				t.Fatalf("error = %v, want success with only %s", err, permission)
			}
		})
		t.Run(label+"/every other permission", func(t *testing.T) {
			f := workspaceFixture()
			seed(f)
			var others []string
			for _, p := range required {
				if p != permission {
					others = append(others, p)
				}
			}
			setPermissions(f.service, others...)
			if err := calls[label](f.service, f.principal); !errors.Is(err, ErrForbidden) {
				t.Fatalf("error = %v, want ErrForbidden without %s", err, permission)
			}
		})
	}
}
