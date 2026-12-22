package catalog

import (
	"context"
	"slices"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/database"
)

// countingPolicy grants every permission except those denied per connection,
// and counts the checks made through it.
type countingPolicy struct {
	denied map[int64][]string
	calls  int
}

func (p *countingPolicy) Can(_ context.Context, _, _ int64, _, resourceType string, resourceID int64, permission string) bool {
	p.calls++
	return resourceType != "connection" || !slices.Contains(p.denied[resourceID], permission)
}

func (*countingPolicy) EffectivePermissions(context.Context, int64, int64, string, string, int64) ([]string, error) {
	return nil, nil
}

func (*countingPolicy) Prefetch(context.Context, int64, int64, string, string, []int64) error {
	return nil
}

// restrictingPolicy is a countingPolicy that declares it restricts role
// bindings, as an edition-decorated evaluator does.
type restrictingPolicy struct{ countingPolicy }

func (*restrictingPolicy) RestrictsRoleBindings() {}

func listConnectionsFixture(policy access.PolicyEvaluator) (*Service, access.Principal) {
	f := workspaceFixture()
	f.store.connections = map[int64]database.Connection{
		30: {ID: 30, WorkspaceID: 10, EnvironmentID: 20, Name: "primary"},
		31: {ID: 31, WorkspaceID: 10, EnvironmentID: 20, Name: "replica"},
	}
	f.service.deps.Requirer = access.NewRequirer(storeDirectory{store: f.store}, policy)
	return f.service, f.principal
}

func listedConnectionIDs(t *testing.T, service *Service, p access.Principal) []int64 {
	t.Helper()
	page, err := service.ListConnections(context.Background(), p, ListConnectionsInput{OrgID: 1, WorkspaceID: 10, Sort: "name", Order: "asc", Page: 1, PageSize: 25})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, 0, len(page.Items))
	for _, conn := range page.Items {
		ids = append(ids, conn.ID)
	}
	return ids
}

func TestListConnectionsOmitsConnectionsARestrictingPolicyDenies(t *testing.T) {
	policy := &restrictingPolicy{countingPolicy{denied: map[int64][]string{31: access.ListableConnectionPermissions}}}
	service, principal := listConnectionsFixture(policy)

	if ids := listedConnectionIDs(t, service, principal); !slices.Equal(ids, []int64{30}) {
		t.Fatalf("listed connections = %v, want [30]", ids)
	}
	if want := 1 + len(access.ListableConnectionPermissions); policy.calls != want {
		t.Fatalf("policy checks = %d, want %d", policy.calls, want)
	}
	if _, err := service.Get(context.Background(), principal, ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 31}); err == nil {
		t.Fatal("Get opened the connection the list omitted")
	}
}

func TestListConnectionsKeepsConnectionsWithAnyListablePermission(t *testing.T) {
	for _, held := range access.ListableConnectionPermissions {
		t.Run(held, func(t *testing.T) {
			var denied []string
			for _, permission := range access.ListableConnectionPermissions {
				if permission != held {
					denied = append(denied, permission)
				}
			}
			policy := &restrictingPolicy{countingPolicy{denied: map[int64][]string{31: denied}}}
			service, principal := listConnectionsFixture(policy)

			if ids := listedConnectionIDs(t, service, principal); !slices.Equal(ids, []int64{30, 31}) {
				t.Fatalf("listed connections = %v, want [30 31]", ids)
			}
		})
	}
}

func TestListConnectionsSkipsRecheckWithoutRestrictingPolicy(t *testing.T) {
	policy := &countingPolicy{denied: map[int64][]string{31: access.ListableConnectionPermissions}}
	service, principal := listConnectionsFixture(policy)

	if ids := listedConnectionIDs(t, service, principal); !slices.Equal(ids, []int64{30, 31}) {
		t.Fatalf("listed connections = %v, want discovery result [30 31]", ids)
	}
	if policy.calls != 0 {
		t.Fatalf("policy checks = %d, want none without a restricting policy", policy.calls)
	}
}

func TestListsBoundDiscoveryByPrincipalCeiling(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(*Service, access.Principal) error{
		"list workspaces": func(s *Service, p access.Principal) error {
			_, err := s.ListWorkspaces(ctx, p, ListWorkspacesInput{OrgID: 1, Query: ListQuery{Page: 1, PageSize: 25}})
			return err
		},
		"get workspace": func(s *Service, p access.Principal) error {
			_, err := s.GetWorkspace(ctx, p, GetWorkspaceInput{OrgID: 1, WorkspaceID: 10})
			return err
		},
		"list environments": func(s *Service, p access.Principal) error {
			_, err := s.ListEnvironments(ctx, p, ListEnvironmentsInput{OrgID: 1, WorkspaceID: 10, Query: ListQuery{Page: 1, PageSize: 25}})
			return err
		},
		"get environment": func(s *Service, p access.Principal) error {
			_, err := s.GetEnvironment(ctx, p, GetEnvironmentInput{OrgID: 1, WorkspaceID: 10, EnvironmentID: 20})
			return err
		},
		"list connections": func(s *Service, p access.Principal) error {
			_, err := s.ListConnections(ctx, p, ListConnectionsInput{OrgID: 1, WorkspaceID: 10, Page: 1, PageSize: 25})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			f := workspaceFixture()
			if err := call(f.service, f.principal); err != nil {
				t.Fatal(err)
			}
			if scope := f.workspaces.scopes[name]; scope.Permissions != nil || scope.Now.IsZero() {
				t.Fatalf("unscoped principal discovery scope = %+v, want no permission limit and a clock", scope)
			}

			scoped := f.principal
			scoped.Ceiling = &access.ScopeSet{Permissions: []string{access.PermConnRead}}
			if err := call(f.service, scoped); err != nil {
				t.Fatal(err)
			}
			if scope := f.workspaces.scopes[name]; !slices.Equal(scope.Permissions, []string{access.PermConnRead}) {
				t.Fatalf("scoped principal discovery permissions = %v, want its ceiling", scope.Permissions)
			}

			scoped.Ceiling = &access.ScopeSet{}
			_ = call(f.service, scoped)
			if scope := f.workspaces.scopes[name]; !scope.Empty() {
				t.Fatalf("empty ceiling discovery scope = %+v, want one that admits nothing", scope)
			}
		})
	}
}
