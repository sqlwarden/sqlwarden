package access

import (
	"context"
	"slices"
	"testing"
	"time"
)

type discoveryPolicy struct {
	allowed map[int64]bool
	calls   int
}

func (p *discoveryPolicy) Can(_ context.Context, _, _ int64, _, _ string, resourceID int64, _ string) bool {
	p.calls++
	return p.allowed[resourceID]
}

func (*discoveryPolicy) EffectivePermissions(context.Context, int64, int64, string, string, int64) ([]string, error) {
	return nil, nil
}

func (*discoveryPolicy) Prefetch(context.Context, int64, int64, string, string, []int64) error {
	return nil
}

type restrictingDiscoveryPolicy struct{ discoveryPolicy }

func (*restrictingDiscoveryPolicy) RestrictsRoleBindings() {}

func TestDiscoveryScopeCarriesClockAndCeiling(t *testing.T) {
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	req := NewRequirer(nil, nil)
	req.clock = func() time.Time { return now }

	unscoped := req.DiscoveryScope(Principal{})
	if !unscoped.Now.Equal(now) || unscoped.Permissions != nil || unscoped.Empty() {
		t.Fatalf("unscoped = %+v, want the clock and no permission limit", unscoped)
	}

	ceiling := &ScopeSet{Permissions: []string{PermConnRead}}
	scoped := req.DiscoveryScope(Principal{Ceiling: ceiling})
	if !slices.Equal(scoped.Permissions, []string{PermConnRead}) || scoped.Empty() {
		t.Fatalf("scoped = %+v, want the ceiling permissions", scoped)
	}
	scoped.Permissions[0] = PermConnDelete
	if ceiling.Permissions[0] != PermConnRead {
		t.Fatal("DiscoveryScope shares the principal's ceiling slice")
	}

	empty := req.DiscoveryScope(Principal{Ceiling: &ScopeSet{}})
	if empty.Permissions == nil || !empty.Empty() {
		t.Fatalf("empty ceiling scope = %+v, want one that admits nothing", empty)
	}
}

func TestFilterDiscoveredReturnsItemsUncheckedWithoutRestrictingPolicy(t *testing.T) {
	policy := &discoveryPolicy{}
	req := NewRequirer(nil, policy)
	items := []int64{1, 2}

	got := FilterDiscovered(context.Background(), req, Principal{}, 1, "org", "connection", ListableConnectionPermissions, items, func(id int64) int64 { return id })
	if !slices.Equal(got, items) || policy.calls != 0 {
		t.Fatalf("got %v after %d checks, want %v unchecked", got, policy.calls, items)
	}
}

func TestFilterDiscoveredRechecksThroughRestrictingPolicy(t *testing.T) {
	policy := &restrictingDiscoveryPolicy{discoveryPolicy{allowed: map[int64]bool{1: true, 3: true}}}
	recorder := &recordedDenials{}
	req := NewRequirer(nil, policy, WithDenialRecorder(recorder))

	got := FilterDiscovered(context.Background(), req, Principal{}, 1, "org", "connection", ListableConnectionPermissions, []int64{1, 2, 3}, func(id int64) int64 { return id })
	if !slices.Equal(got, []int64{1, 3}) {
		t.Fatalf("got %v, want [1 3]", got)
	}
	if policy.calls != 1+len(ListableConnectionPermissions)+1 {
		t.Fatalf("policy checks = %d, want one per attempted permission", policy.calls)
	}
	if len(recorder.denials) != 0 {
		t.Fatalf("filtering recorded denials: %+v", recorder.denials)
	}

	scoped := Principal{Ceiling: &ScopeSet{Permissions: []string{PermConnUpdate}}}
	if got := FilterDiscovered(context.Background(), req, scoped, 1, "org", "connection", ListableConnectionPermissions, []int64{1, 3}, func(id int64) int64 { return id }); len(got) != 0 {
		t.Fatalf("ceiling without the permission kept %v", got)
	}
}

func TestFilterDiscoveredKeepsItemsHoldingAnyListablePermission(t *testing.T) {
	policy := &anyPermissionPolicy{grants: map[int64]string{1: PermConnDQL, 2: PermConnRead, 3: PermConnUpdate, 4: PermConnRevealSecret, 5: PermConnDelete}}
	req := NewRequirer(nil, policy)

	got := FilterDiscovered(context.Background(), req, Principal{}, 1, "org", "connection", ListableConnectionPermissions, []int64{1, 2, 3, 4, 5, 6}, func(id int64) int64 { return id })
	if !slices.Equal(got, []int64{1, 2}) {
		t.Fatalf("got %v, want [1 2]", got)
	}
}

func TestListableConnectionPermissionsAreReadPlusRuntime(t *testing.T) {
	want := append([]string{PermConnRead}, RuntimeConnectionPermissions...)
	if !slices.Equal(ListableConnectionPermissions, want) {
		t.Fatalf("listable = %v, want conn:read plus runtime %v", ListableConnectionPermissions, RuntimeConnectionPermissions)
	}
}

func TestPermissionCatalogRequiresReadForDetailPermissions(t *testing.T) {
	for _, key := range []string{PermConnUpdate, PermConnRevealSecret, PermConnDelete} {
		if !slices.Equal(PermissionDefinitions[key].Requires, []string{PermConnRead}) {
			t.Errorf("%s requires %v, want [conn:read]", key, PermissionDefinitions[key].Requires)
		}
	}
	for _, definition := range PermissionCatalog {
		for _, required := range definition.Requires {
			if !ValidPermission(required) {
				t.Errorf("%s requires unknown permission %q", definition.Key, required)
			}
		}
	}
}

type anyPermissionPolicy struct{ grants map[int64]string }

func (p *anyPermissionPolicy) Can(_ context.Context, _, _ int64, _, _ string, resourceID int64, permission string) bool {
	return p.grants[resourceID] == permission
}

func (*anyPermissionPolicy) EffectivePermissions(context.Context, int64, int64, string, string, int64) ([]string, error) {
	return nil, nil
}

func (*anyPermissionPolicy) Prefetch(context.Context, int64, int64, string, string, []int64) error {
	return nil
}

func (*anyPermissionPolicy) RestrictsRoleBindings() {}
