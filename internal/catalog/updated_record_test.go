package catalog

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/revocation"
)

func TestUpdateReturnsTheSavedConnection(t *testing.T) {
	service, _, provider, principal := catalogFixture()
	revoker := &fakeRevoker{active: 1, pending: true}
	service.deps.Revoker = revoker
	password, restricted := "new-password", "restricted"

	result, err := service.Update(context.Background(), principal, UpdateInput{
		Ref: versionTestRef, Force: true, AccessMode: &restricted,
		Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &password},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Revocation.Pending || result.Connection == nil {
		t.Fatalf("result = %+v, want a pending revocation and the connection", result)
	}
	if secret := result.Connection.Secrets[credentials.SecretPassword]; !secret.Set || !secret.Revealable {
		t.Fatalf("password = %+v, want it set and revealable", secret)
	}
	saved, err := service.Get(context.Background(), principal, versionTestRef)
	if err != nil || !reflect.DeepEqual(*result.Connection, saved) {
		t.Fatalf("updated connection = %+v, want %+v (%v)", *result.Connection, saved, err)
	}

	// The returned version is enough for the next edit.
	name := "second edit"
	if _, err := service.Update(context.Background(), principal, UpdateInput{Ref: versionTestRef, Name: &name, ExpectedVersion: &result.Connection.Version}); err != nil {
		t.Fatalf("update with the returned version: %v", err)
	}
	if provider.revealCalls != 0 {
		t.Fatalf("secret values were opened %d times", provider.revealCalls)
	}
}

func TestUpdateReturnsWhatItSavedDespiteALaterChange(t *testing.T) {
	service, store, _, principal := catalogFixture()
	revoker := &renamingRevoker{store: store}
	service.deps.Revoker = revoker
	restricted := "restricted"

	result, err := service.Update(context.Background(), principal, UpdateInput{Ref: versionTestRef, AccessMode: &restricted})
	if err != nil {
		t.Fatal(err)
	}
	if store.connections[30].Name != "later change" || result.Connection.Name != "primary" {
		t.Fatalf("returned name = %q, stored name = %q", result.Connection.Name, store.connections[30].Name)
	}
	if _, err := service.Update(context.Background(), principal, UpdateInput{Ref: versionTestRef, AccessMode: &restricted, ExpectedVersion: &result.Connection.Version}); !errors.Is(err, ErrConnectionChanged) {
		t.Fatalf("update over the later change = %v, want ErrConnectionChanged", err)
	}
}

// renamingRevoker saves another change between the commit and the response.
type renamingRevoker struct {
	fakeRevoker
	store *fakeStore
}

func (r *renamingRevoker) RevokeConnection(ctx context.Context, connectionID string) (revocation.Status, error) {
	conn := r.store.connections[30]
	conn.Name = "later change"
	r.store.connections[30] = conn
	return r.fakeRevoker.RevokeConnection(ctx, connectionID)
}

func TestUpdateWithoutReadPermissionReturnsNoConnection(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	setPermissions(service, access.PermConnUpdate)
	revoker := &fakeRevoker{pending: true}
	service.deps.Revoker = revoker
	restricted := "restricted"

	result, err := service.Update(context.Background(), principal, UpdateInput{Ref: versionTestRef, AccessMode: &restricted})
	if err != nil {
		t.Fatal(err)
	}
	if result.Connection != nil || !result.Revocation.Pending {
		t.Fatalf("result = %+v, want only the pending revocation", result)
	}
	if store.connections[30].AccessMode != restricted || provider.describeCalls != 0 {
		t.Fatalf("access mode = %q, secret states read %d times", store.connections[30].AccessMode, provider.describeCalls)
	}
}

func TestUpdateWorkspaceAndEnvironmentReturnTheSavedRecord(t *testing.T) {
	ctx := context.Background()
	for _, readable := range []bool{true, false} {
		f := workspaceFixture()
		f.workspaces.accessible[10] = readable
		f.workspaces.accessibleEnvs[20] = readable

		ws, err := f.service.UpdateWorkspace(ctx, f.principal, updateWorkspaceInputFor(1, 10, UpdateWorkspaceInput{Name: "Renamed", Description: "new"}))
		if err != nil {
			t.Fatal(err)
		}
		if (ws != nil) != readable || (readable && (ws.Name != "Renamed" || ws.Description != "new" || ws.EnvironmentCount != 1)) {
			t.Errorf("readable %t: workspace = %+v", readable, ws)
		}
		env, err := f.service.UpdateEnvironment(ctx, f.principal, updateEnvironmentInputFor(1, 10, 20, UpdateEnvironmentInput{Name: "Prod", Description: "new"}))
		if err != nil {
			t.Fatal(err)
		}
		if (env != nil) != readable || (readable && (env.ID != 20 || env.Name != "Prod" || env.Description != "new")) {
			t.Errorf("readable %t: environment = %+v", readable, env)
		}
	}
}
