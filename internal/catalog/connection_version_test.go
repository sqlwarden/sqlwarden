package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine"
)

var versionTestRef = ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}

func loadedVersion(t *testing.T, service *Service, principal access.Principal) *string {
	t.Helper()
	view, err := service.Get(context.Background(), principal, versionTestRef)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if view.Version == "" {
		t.Fatal("connection view has no version")
	}
	return &view.Version
}

func changeRow(change func(*database.Connection)) func(*fakeStore, *fakeCredentials) {
	return func(store *fakeStore, _ *fakeCredentials) {
		conn := store.connections[30]
		change(&conn)
		store.connections[30] = conn
	}
}

// concurrentChanges are the changes another person can save while an editor is
// open.
var concurrentChanges = map[string]func(*fakeStore, *fakeCredentials){
	"name":        changeRow(func(c *database.Connection) { c.Name = "renamed by sam" }),
	"params":      changeRow(func(c *database.Connection) { c.Params = json.RawMessage(`{"host":"moved"}`) }),
	"tls":         changeRow(func(c *database.Connection) { c.TLSConfig = json.RawMessage(`{"mode":"require"}`) }),
	"ssh":         changeRow(func(c *database.Connection) { c.SSHConfig = json.RawMessage(`{"enabled":true,"host":"bastion"}`) }),
	"access mode": changeRow(func(c *database.Connection) { c.AccessMode = "restricted" }),
	"snapshots": changeRow(func(c *database.Connection) {
		c.SchemaSnapshotPolicy = database.SchemaSnapshotPolicyDisabled
	}),
	"system schemas": changeRow(func(c *database.Connection) { c.ShowSystemSchemas = true }),
	"all databases":  changeRow(func(c *database.Connection) { c.ShowAllDatabases = true }),
	"secret set": func(_ *fakeStore, provider *fakeCredentials) {
		provider.states[credentials.SecretSSHPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
		provider.values[credentials.SecretSSHPassword] = "by-sam"
	},
	"secret replaced": func(_ *fakeStore, provider *fakeCredentials) {
		provider.values[credentials.SecretPassword] = "by-sam"
	},
	"secret cleared": func(_ *fakeStore, provider *fakeCredentials) {
		delete(provider.states, credentials.SecretPassword)
	},
}

func TestUpdateRefusesConnectionChangedSinceItWasLoaded(t *testing.T) {
	for label, change := range concurrentChanges {
		for _, force := range []bool{false, true} {
			t.Run(label, func(t *testing.T) {
				service, store, provider, principal := catalogFixture()
				revoker := &fakeRevoker{active: 1}
				service.deps.Revoker = revoker
				provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
				provider.values[credentials.SecretPassword] = "original"
				version := loadedVersion(t, service, principal)

				change(store, provider)
				before := store.connections[30]

				name := "renamed by priya"
				_, err := service.Update(context.Background(), principal, UpdateInput{
					Ref: versionTestRef, ExpectedVersion: version, Force: force,
					Name: &name, Params: engine.Params{"host": "old"},
				})
				if !errors.Is(err, ErrConnectionChanged) {
					t.Fatalf("Update error = %v, want ErrConnectionChanged", err)
				}
				if !sameConnectionState(before, store.connections[30]) || store.lockedUpdates != 0 || revoker.revoked != 0 {
					t.Fatalf("refused update left effects: %+v locked=%d revoked=%d", store.connections[30], store.lockedUpdates, revoker.revoked)
				}
			})
		}
	}
}

func TestUpdateRefusesChangeThatLandsWhileSaving(t *testing.T) {
	for label, change := range concurrentChanges {
		t.Run(label, func(t *testing.T) {
			service, store, provider, principal := catalogFixture()
			provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
			provider.values[credentials.SecretPassword] = "original"
			version := loadedVersion(t, service, principal)
			store.beforeLock = func(s *fakeStore) {
				s.beforeLock = nil
				change(s, provider)
			}

			showSystemSchemas := false
			_, err := service.Update(context.Background(), principal, UpdateInput{
				Ref: versionTestRef, ExpectedVersion: version, Force: true, ShowSystemSchemas: &showSystemSchemas,
			})
			if !errors.Is(err, ErrConnectionChanged) {
				t.Fatalf("Update error = %v, want ErrConnectionChanged", err)
			}
		})
	}
}

func TestUpdateWithCurrentVersion(t *testing.T) {
	service, store, _, principal := catalogFixture()
	service.deps.Revoker = &fakeRevoker{active: 1}
	input := UpdateInput{Ref: versionTestRef, ExpectedVersion: loadedVersion(t, service, principal), Params: engine.Params{"host": "new"}}

	if _, err := service.Update(context.Background(), principal, input); !errors.Is(err, ErrActiveSessions) {
		t.Fatalf("Update error = %v, want ErrActiveSessions", err)
	}
	input.Force = true
	if _, err := service.Update(context.Background(), principal, input); err != nil {
		t.Fatalf("forced Update: %v", err)
	}
	if got := string(store.connections[30].Params); got != `{"host":"new"}` {
		t.Fatalf("params = %s", got)
	}
	if _, err := service.Update(context.Background(), principal, input); !errors.Is(err, ErrConnectionChanged) {
		t.Fatalf("second Update with the same version error = %v, want ErrConnectionChanged", err)
	}
	empty := ""
	input.ExpectedVersion = &empty
	if _, err := service.Update(context.Background(), principal, input); !errors.Is(err, ErrConnectionChanged) {
		t.Fatalf("Update with an empty version error = %v, want ErrConnectionChanged", err)
	}
}

func TestConnectionVersionIgnoresJSONFormattingAndTimestamps(t *testing.T) {
	service, store, _, principal := catalogFixture()
	changeRow(func(c *database.Connection) { c.Params = json.RawMessage(`{"host":"old","port":"1"}`) })(store, nil)
	before := *loadedVersion(t, service, principal)
	changeRow(func(c *database.Connection) {
		c.Params = json.RawMessage(`{ "port": "1", "host": "old" }`)
		c.UpdatedAt = c.UpdatedAt.AddDate(0, 0, 1)
	})(store, nil)
	if after := *loadedVersion(t, service, principal); after != before {
		t.Fatalf("version changed from %s to %s without a change", before, after)
	}
}
