package settings_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/revocation"
	"github.com/sqlwarden/internal/settings"
)

type policyDirectory struct{ fakeDirectory }

func (policyDirectory) GetOrg(_ context.Context, id int64) (access.Org, bool, error) {
	return access.Org{ID: id}, true, nil
}

type policyStore struct {
	settings.Store
	policies map[int64]access.MCPPolicy
}

func (s policyStore) UpdateMCPPolicy(ctx context.Context, id int64, change func(access.MCPPolicy) access.MCPPolicy) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.policies[id] = change(s.policies[id])
	return nil
}

func TestMCPRestoreWaitsForCleanup(t *testing.T) {
	for _, tc := range []struct {
		name              string
		restrict, restore settings.MCPChanges
		pending           bool
	}{
		{"disable", settings.MCPChanges{Enabled: new(false)}, settings.MCPChanges{Enabled: new(true)}, true},
		{"read-only", settings.MCPChanges{ReadOnly: new(true)}, settings.MCPChanges{ReadOnly: new(false)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				initial := access.MCPPolicy{Enabled: true, MaxLifetimeDays: 366}
				store := policyStore{policies: map[int64]access.MCPPolicy{testOrg: initial}}
				entered, release := make(chan struct{}), make(chan struct{})
				svc := settings.New(settings.Deps{Store: store, Requirer: access.NewRequirer(policyDirectory{}, fakePolicy{}), StopAgents: func(context.Context, string, bool) revocation.Status {
					close(entered)
					<-release
					return revocation.Status{Pending: tc.pending}
				}})
				update := func(ctx context.Context, id int64, in settings.MCPChanges) <-chan error {
					done := make(chan error, 1)
					go func() { _, err := svc.UpdateMCPPolicy(ctx, account(writerID), id, in); done <- err }()
					return done
				}
				first := update(ctx, testOrg, tc.restrict)
				<-entered
				restricted := store.policies[testOrg]
				canceled, cancel := context.WithCancel(ctx)
				waiting := update(canceled, testOrg, tc.restore)
				synctest.Wait()
				cancel()
				if err := <-waiting; !errors.Is(err, context.Canceled) {
					t.Errorf("restore overtook cleanup: %v", err)
				}
				restore := update(ctx, testOrg, tc.restore)
				synctest.Wait()
				other := update(ctx, testOrg+1, settings.MCPChanges{Enabled: new(true)})
				synctest.Wait()
				if len(other) != 1 || !store.policies[testOrg+1].Enabled {
					t.Error("another organization blocked")
				}
				if restricted == initial || store.policies[testOrg] != restricted || len(restore) != 0 {
					t.Error("restriction lifted before cleanup acknowledgement")
				}
				close(release)
				for _, result := range []<-chan error{first, restore, other} {
					if err := <-result; err != nil {
						t.Fatal(err)
					}
				}
				if store.policies[testOrg] != initial {
					t.Fatal("policy not restored")
				}
			})
		})
	}
}
