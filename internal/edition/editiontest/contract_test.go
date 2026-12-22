package editiontest

import (
	"context"
	"errors"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/edition"
)

type policyEdition struct{ decorators []edition.PolicyDecorator }

func (policyEdition) Name() string                { return "policy-test" }
func (e policyEdition) Modules() []edition.Module { return []edition.Module{policyModule(e)} }
func (policyEdition) Licenser() edition.Licenser {
	return edition.LicenserFunc(func(context.Context) (edition.License, error) {
		return edition.License{Features: map[string]bool{edition.Catalog[0].Key: true}}, nil
	})
}

type policyModule policyEdition

func (policyModule) Name() string    { return "policy" }
func (policyModule) Feature() string { return edition.Catalog[0].Key }
func (m policyModule) Register(r *edition.Registrar) error {
	for _, decorator := range m.decorators {
		if err := r.DecoratePolicy(decorator); err != nil {
			return err
		}
	}
	return nil
}

// embedding overrides Can only, so it inherits the core's Prefetch.
type embedding struct {
	access.PolicyEvaluator
	denied int64
}

func (p embedding) Can(ctx context.Context, accountID, orgID int64, ownerType, resourceType string, resourceID int64, permission string) bool {
	return resourceID != p.denied && p.PolicyEvaluator.Can(ctx, accountID, orgID, ownerType, resourceType, resourceID, permission)
}

// granting tries to grant everything and does not forward Prefetch.
type granting struct{}

func (granting) Can(context.Context, int64, int64, string, string, int64, string) bool { return true }
func (granting) EffectivePermissions(context.Context, int64, int64, string, string, int64) ([]string, error) {
	return []string{access.PermConnRead}, nil
}
func (granting) Prefetch(context.Context, int64, int64, string, string, []int64) error { return nil }

type taggedFact struct{ resourceID int64 }

// tagged denies connections by data of its own, which it loads for a list in
// Prefetch.
type tagged struct {
	access.PolicyEvaluator
	secret      map[int64]bool
	prefetchErr error
	lookups     *int
}

func (p tagged) Can(ctx context.Context, accountID, orgID int64, ownerType, resourceType string, resourceID int64, permission string) bool {
	secret, err := access.OperationFact(ctx, taggedFact{resourceID}, func() (bool, error) {
		*p.lookups++
		return p.secret[resourceID], nil
	})
	return err == nil && !secret && p.PolicyEvaluator.Can(ctx, accountID, orgID, ownerType, resourceType, resourceID, permission)
}

func (p tagged) Prefetch(ctx context.Context, accountID, orgID int64, ownerType, resourceType string, resourceIDs []int64) error {
	if p.prefetchErr != nil {
		return p.prefetchErr
	}
	for _, id := range resourceIDs {
		access.StoreOperationFact(ctx, taggedFact{id}, p.secret[id])
	}
	return p.PolicyEvaluator.Prefetch(ctx, accountID, orgID, ownerType, resourceType, resourceIDs)
}

func composePolicy(t *testing.T, decorators ...edition.PolicyDecorator) func(access.PolicyEvaluator) access.PolicyEvaluator {
	t.Helper()
	composition, err := edition.Compose(context.Background(), policyEdition{decorators}, edition.Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	return composition.Policy
}

func listConnections(policy access.PolicyEvaluator, ids ...int64) []int64 {
	p := access.Principal{Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: 1}}
	return access.FilterDiscovered(context.Background(), access.NewRequirer(nil, policy), p, 2, "org", "connection", []string{access.PermConnRead}, ids, func(id int64) int64 { return id })
}

func TestPolicyContractHoldsForDecorators(t *testing.T) {
	lookups := 0
	deny := func(core access.PolicyEvaluator) access.PolicyEvaluator { return embedding{core, 5} }
	grant := func(access.PolicyEvaluator) access.PolicyEvaluator { return granting{} }
	tag := func(prefetchErr error) edition.PolicyDecorator {
		return func(core access.PolicyEvaluator) access.PolicyEvaluator {
			return tagged{core, map[int64]bool{8: true}, prefetchErr, &lookups}
		}
	}
	for name, decorators := range map[string][]edition.PolicyDecorator{
		"embeds the core":                            {deny},
		"grants everything":                          {grant},
		"loads its own data":                         {tag(nil)},
		"fails to prefetch":                          {tag(errors.New("unavailable"))},
		"several decorators":                         {deny, tag(nil)},
		"prefetching decorator inside a denying one": {tag(nil), deny},
	} {
		t.Run(name, func(t *testing.T) { RunPolicy(t, composePolicy(t, decorators...)) })
	}
}

func TestListCheckAsksEveryDecorator(t *testing.T) {
	lookups := 0
	policy := composePolicy(t,
		func(core access.PolicyEvaluator) access.PolicyEvaluator { return embedding{core, 5} },
		func(core access.PolicyEvaluator) access.PolicyEvaluator {
			return tagged{core, map[int64]bool{8: true}, nil, &lookups}
		},
	)(&corePolicy{granted: map[int64]bool{4: true, 5: true, 7: true, 8: true}})

	got := listConnections(policy, 3, 4, 5, 7, 8)
	if len(got) != 2 || got[0] != 4 || got[1] != 7 {
		t.Fatalf("listed %v, want [4 7]: 3 lacks a grant and each decorator denies one of 5 and 8", got)
	}
	if lookups != 0 {
		t.Fatalf("a decorator that prefetches still ran %d single lookups", lookups)
	}
}
