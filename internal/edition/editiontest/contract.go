package editiontest

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/edition"
	"github.com/sqlwarden/internal/identity"
)

// Run verifies composition, core delegation, denial preservation, and
// capability isolation for a concrete Edition implementation.
func Run(t *testing.T, candidate edition.Edition, deps edition.Dependencies) {
	t.Helper()
	composition, err := edition.Compose(context.Background(), candidate, deps)
	if err != nil {
		t.Fatalf("Compose: %v", err)
	}
	if composition.Name() != candidate.Name() {
		t.Fatalf("composition name = %q, want %q", composition.Name(), candidate.Name())
	}

	auditCalled := false
	writer := composition.Audit(audit.WriterFunc(func(context.Context, audit.Event) error {
		auditCalled = true
		return nil
	}))
	if err := writer.Write(context.Background(), audit.Event{ID: "contract", Action: "contract", Outcome: audit.OutcomeSuccess}); err != nil {
		t.Fatal(err)
	}
	if !auditCalled {
		t.Fatal("edition audit writer did not delegate to core durability")
	}

	RunPolicy(t, composition.Policy)

	authCalled := false
	coreAuthenticator := authenticatorFunc(func(context.Context, identity.Presented) (identity.Authenticated, bool, error) {
		authCalled = true
		return identity.Authenticated{}, true, nil
	})
	if _, claimed, err := composition.Authenticator(coreAuthenticator).Authenticate(context.Background(), identity.Presented{}); err != nil || !claimed || !authCalled {
		t.Fatalf("identity delegation: called=%t claimed=%t err=%v", authCalled, claimed, err)
	}

	capabilities := composition.Capabilities()
	if len(capabilities.Features) > 0 {
		key := capabilities.Features[0].Key
		state := capabilities.Features[0].State
		capabilities.Features[0].State = edition.StateUpgrade
		if got := composition.Capabilities().Features[0]; got.Key != key || got.State != state {
			t.Fatal("mutating returned capabilities changed edition state")
		}
	}
}

// RunPolicy verifies the policy that compose builds around a core evaluator. The
// policy never grants what the core denies, one by one or in a list, and a list
// check answers for every resource what a check of that resource alone answers.
// An edition that decorates the policy passes Composition.Policy with the
// decorator active.
func RunPolicy(t *testing.T, compose func(access.PolicyEvaluator) access.PolicyEvaluator) {
	t.Helper()
	const accountID, orgID = 1, 2
	ids := []int64{3, 4, 5, 6, 7, 8}
	for name, core := range map[string]*corePolicy{
		"core denies all":   {},
		"core grants some":  {granted: map[int64]bool{3: true, 5: true, 8: true}},
		"core grants all":   {granted: map[int64]bool{3: true, 4: true, 5: true, 6: true, 7: true, 8: true}},
		"core cannot batch": {granted: map[int64]bool{3: true, 4: true}, prefetchErr: errors.New("prefetch failed")},
	} {
		policy := compose(core)
		if policy.Can(context.Background(), accountID, orgID, "org", "workspace", 0, access.PermWsRead) {
			t.Fatalf("%s: edition policy granted a permission denied by core", name)
		}

		alone := make([]int64, 0, len(ids))
		for _, id := range ids {
			if !policy.Can(context.Background(), accountID, orgID, "org", "connection", id, access.PermConnRead) {
				continue
			}
			if !core.granted[id] {
				t.Fatalf("%s: edition policy granted connection %d, which core denies", name, id)
			}
			alone = append(alone, id)
		}

		// The list path rechecks only through a restricting policy, so the
		// comparison forces that path.
		requirer := access.NewRequirer(nil, restricting{policy})
		principal := access.Principal{Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: accountID}}
		listed := access.FilterDiscovered(context.Background(), requirer, principal, orgID, "org", "connection", []string{access.PermConnRead}, ids, func(id int64) int64 { return id })
		if !slices.Equal(listed, alone) {
			t.Fatalf("%s: a list check allows %v, checks one by one allow %v", name, listed, alone)
		}
		if !slices.Equal(core.prefetched, ids) {
			t.Fatalf("%s: core prefetched %v for the list, want %v", name, core.prefetched, ids)
		}
	}
}

// corePolicy grants every permission on the granted resources and records the
// ids of its first prefetch.
type corePolicy struct {
	granted     map[int64]bool
	prefetchErr error
	prefetched  []int64
}

// Can implements [access.PolicyEvaluator].
func (p *corePolicy) Can(_ context.Context, _, _ int64, _, _ string, resourceID int64, _ string) bool {
	return p.granted[resourceID]
}

// EffectivePermissions implements [access.PolicyEvaluator]. It reports no
// permissions.
func (*corePolicy) EffectivePermissions(context.Context, int64, int64, string, string, int64) ([]string, error) {
	return nil, nil
}

// Prefetch implements [access.PolicyEvaluator].
func (p *corePolicy) Prefetch(_ context.Context, _, _ int64, _, _ string, resourceIDs []int64) error {
	if p.prefetched == nil {
		p.prefetched = slices.Clone(resourceIDs)
	}
	return p.prefetchErr
}

type restricting struct{ access.PolicyEvaluator }

// RestrictsRoleBindings implements [access.Restricting].
func (restricting) RestrictsRoleBindings() {}

type authenticatorFunc func(context.Context, identity.Presented) (identity.Authenticated, bool, error)

// Authenticate implements [identity.Authenticator].
func (f authenticatorFunc) Authenticate(ctx context.Context, presented identity.Presented) (identity.Authenticated, bool, error) {
	return f(ctx, presented)
}
