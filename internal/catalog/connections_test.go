package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/revocation"
	"github.com/sqlwarden/internal/settings"

	_ "github.com/sqlwarden/internal/engine/engines/oracle"
	_ "github.com/sqlwarden/internal/engine/engines/postgres"
)

type fakeStore struct {
	members       map[[2]int64]bool
	workspaces    map[int64]database.Workspace
	environments  map[int64]database.Environment
	connections   map[int64]database.Connection
	nextID        int64
	cacheDeletes  int
	structuredErr error
	updateErr     error
	effective     map[[3]int64]bool
	// creds is the credential state the fake transactions restore on failure.
	creds *fakeCredentials
	// beforeLock runs before UpdateConnectionLocked takes the row lock, to
	// simulate a concurrent writer.
	beforeLock    func(*fakeStore)
	lockedUpdates int
}

func (s *fakeStore) GetOrg(_ context.Context, id int64) (database.Organization, bool, error) {
	if id != 1 {
		return database.Organization{}, false, nil
	}
	return database.Organization{ID: 1, Slug: "acme", Name: "Acme"}, true, nil
}
func (s *fakeStore) IsEffectiveWorkspaceMember(_ context.Context, orgID, workspaceID, accountID int64) (bool, error) {
	return s.effective[[3]int64{orgID, workspaceID, accountID}], nil
}

func (s *fakeStore) IsOrgMember(_ context.Context, orgID, accountID int64) (bool, error) {
	return s.members[[2]int64{orgID, accountID}], nil
}
func (s *fakeStore) GetWorkspace(_ context.Context, id int64) (database.Workspace, bool, error) {
	value, ok := s.workspaces[id]
	return value, ok, nil
}
func (s *fakeStore) GetEnvironment(_ context.Context, id int64) (database.Environment, bool, error) {
	value, ok := s.environments[id]
	return value, ok, nil
}
func (s *fakeStore) GetConnection(_ context.Context, id int64) (database.Connection, bool, error) {
	value, ok := s.connections[id]
	return value, ok, nil
}
func (s *fakeStore) CreateConnection(ctx context.Context, in database.NewConnection, fn func(context.Context, database.ConnectionTx, database.Connection) error) (database.Connection, error) {
	var created database.Connection
	err := s.inTx(func() error {
		s.nextID++
		environmentID := int64(20)
		if in.EnvironmentID != nil {
			environmentID = *in.EnvironmentID
		}
		conn := database.Connection{ID: s.nextID, WorkspaceID: in.WorkspaceID, EnvironmentID: environmentID, Name: in.Name, Driver: in.Driver, AccessMode: in.AccessMode, SchemaSnapshotPolicy: database.SchemaSnapshotPolicyInherit, DefaultScope: in.DefaultScope, ShowSystemSchemas: in.ShowSystemSchemas, ShowAllDatabases: in.ShowAllDatabases, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		s.connections[conn.ID] = conn
		if err := s.UpdateConnectionStructured(ctx, conn.ID, in.Params, in.TLSConfig, in.SSHConfig); err != nil {
			return err
		}
		created = s.connections[conn.ID]
		if fn == nil {
			return nil
		}
		return fn(ctx, s, created)
	})
	if err != nil {
		return database.Connection{}, err
	}
	return created, nil
}
func (s *fakeStore) UpdateConnectionLocked(ctx context.Context, id int64, fn func(context.Context, database.ConnectionTx, database.Connection, bool) error) error {
	if s.beforeLock != nil {
		s.beforeLock(s)
	}
	s.lockedUpdates++
	return s.inTx(func() error {
		conn, found := s.connections[id]
		return fn(ctx, s, conn, found)
	})
}

// inTx runs fn and restores the connections and linked credentials when it
// fails, standing in for a metadata transaction.
func (s *fakeStore) inTx(fn func() error) error {
	connections := maps.Clone(s.connections)
	nextID := s.nextID
	var states map[credentials.SecretName]credentials.SecretState
	var values map[credentials.SecretName]string
	if s.creds != nil {
		states, values = maps.Clone(s.creds.states), maps.Clone(s.creds.values)
	}
	if err := fn(); err != nil {
		s.connections, s.nextID = connections, nextID
		if s.creds != nil {
			s.creds.states, s.creds.values = states, values
		}
		return err
	}
	return nil
}
func (s *fakeStore) ListConnectionSecretValues(context.Context, int64) (map[string]string, map[string]string, error) {
	sources, ciphertexts := map[string]string{}, map[string]string{}
	if s.creds == nil {
		return sources, ciphertexts, nil
	}
	for name, state := range s.creds.states {
		if state.Set {
			sources[string(name)] = string(state.Source)
			ciphertexts[string(name)] = s.creds.values[name]
		}
	}
	return sources, ciphertexts, nil
}
func (s *fakeStore) LoadConnectionCredentials(context.Context, int64, int64, int64) (string, string, json.RawMessage, json.RawMessage, json.RawMessage, bool, bool, error) {
	return "", "", nil, nil, nil, false, false, errors.New("fakeStore: credentials are written through fakeCredentials")
}
func (s *fakeStore) UpsertConnectionSecretValue(context.Context, int64, string, string, string, string) error {
	return errors.New("fakeStore: credentials are written through fakeCredentials")
}
func (s *fakeStore) DeleteConnectionSecret(context.Context, int64, string) error {
	return errors.New("fakeStore: credentials are written through fakeCredentials")
}
func (s *fakeStore) UpdateConnectionWithScopeAndPolicy(_ context.Context, id int64, name, accessMode, snapshotPolicy string, defaultScope metadata.ScopePath, showSystemSchemas, showAllDatabases bool) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	conn := s.connections[id]
	conn.Name, conn.AccessMode, conn.SchemaSnapshotPolicy, conn.DefaultScope = name, accessMode, snapshotPolicy, defaultScope
	conn.ShowSystemSchemas, conn.ShowAllDatabases = showSystemSchemas, showAllDatabases
	s.connections[id] = conn
	return nil
}
func (s *fakeStore) UpdateConnectionStructured(_ context.Context, id int64, params, tlsConfig, sshConfig json.RawMessage) error {
	if s.structuredErr != nil {
		return s.structuredErr
	}
	conn := s.connections[id]
	conn.Params, conn.TLSConfig, conn.SSHConfig = cloneRaw(params), cloneRaw(tlsConfig), cloneRaw(sshConfig)
	s.connections[id] = conn
	return nil
}
func (s *fakeStore) ClearLegacyConnectionColumns(_ context.Context, id int64) error {
	conn := s.connections[id]
	conn.DSNEncrypted, conn.TLSConfigEncrypted, conn.SSHConfigEncrypted = "", "", ""
	s.connections[id] = conn
	return nil
}
func (s *fakeStore) DeleteConnection(_ context.Context, id int64) error {
	delete(s.connections, id)
	return nil
}
func (s *fakeStore) DeleteSchemaCache(context.Context, int64) error {
	s.cacheDeletes++
	return nil
}

func cloneRaw(value json.RawMessage) json.RawMessage { return append(json.RawMessage(nil), value...) }

type fakePolicy struct{ permissions map[string]bool }

func (p fakePolicy) Can(_ context.Context, _, _ int64, _, _ string, _ int64, permission string) bool {
	return p.permissions[permission]
}
func (fakePolicy) EffectivePermissions(context.Context, int64, int64, string, string, int64) ([]string, error) {
	return nil, nil
}

func (fakePolicy) Prefetch(context.Context, int64, int64, string, string, []int64) error {
	return nil
}

type fakeCredentials struct {
	states      map[credentials.SecretName]credentials.SecretState
	values      map[credentials.SecretName]string
	setCalls    map[credentials.SecretName][]string
	clearCalls  map[credentials.SecretName]int
	revealCalls int
	// describeCalls counts reads of the secret states.
	describeCalls int
	setErr        map[credentials.SecretName]error
}

func newFakeCredentials() *fakeCredentials {
	return &fakeCredentials{states: map[credentials.SecretName]credentials.SecretState{}, values: map[credentials.SecretName]string{}, setCalls: map[credentials.SecretName][]string{}, clearCalls: map[credentials.SecretName]int{}}
}
func (f *fakeCredentials) Resolve(context.Context, credentials.ConnectionRef) (credentials.Credentials, error) {
	return credentials.Credentials{}, nil
}
func (f *fakeCredentials) Reveal(_ context.Context, _ credentials.ConnectionRef, name credentials.SecretName) (string, error) {
	f.revealCalls++
	state := f.states[name]
	if !state.Set || state.Source != credentials.SourceStored {
		return "", credentials.ErrNotRevealable
	}
	return f.values[name], nil
}
func (f *fakeCredentials) Describe(context.Context, credentials.ConnectionRef) (map[credentials.SecretName]credentials.SecretState, error) {
	f.describeCalls++
	states := make(map[credentials.SecretName]credentials.SecretState, len(allSecretNames))
	for _, name := range allSecretNames {
		states[name] = f.states[name]
	}
	return states, nil
}
func (f *fakeCredentials) Set(_ context.Context, _ credentials.ConnectionRef, name credentials.SecretName, value string) error {
	if err := f.setErr[name]; err != nil {
		return err
	}
	f.setCalls[name] = append(f.setCalls[name], value)
	f.states[name] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	f.values[name] = value
	return nil
}

// WithStore returns f itself; the fake store's transactions restore f's state
// when they fail.
func (f *fakeCredentials) WithStore(credentials.Store) credentials.Writer { return f }

func (f *fakeCredentials) Clear(_ context.Context, _ credentials.ConnectionRef, name credentials.SecretName) error {
	f.clearCalls[name]++
	delete(f.states, name)
	delete(f.values, name)
	return nil
}

type fakeSpec struct{}

func (fakeSpec) Fields() []engine.FieldSpec {
	return []engine.FieldSpec{{Key: "host", Label: "Host", Type: engine.FieldTypeString, Required: true}, {Key: "password", Label: "Password", Type: engine.FieldTypeString, Secret: true}}
}
func (fakeSpec) BuildDSN(params engine.Params, secrets engine.Secrets) (string, error) {
	if params["host"] == "" {
		return "", errors.New("host required")
	}
	return "fake://" + params["host"] + "/" + secrets["password"], nil
}
func (fakeSpec) ParseDSN(string) (engine.Params, engine.Secrets, error) { return nil, nil, nil }

type fakeTargetPolicy struct {
	err   error
	calls int
}

type captureProber struct {
	creds  credentials.Credentials
	limits execution.Limits
	probed bool
}

type fakeProbeLimits struct {
	limits    execution.Limits
	workspace access.Workspace
}

func (l *fakeProbeLimits) ForWorkspace(_ context.Context, ws access.Workspace) (execution.Limits, error) {
	l.workspace = ws
	return l.limits, nil
}

type fakeAncestry struct{ invalidated []int64 }

func (a *fakeAncestry) InvalidateAncestry(_ string, id int64) {
	a.invalidated = append(a.invalidated, id)
}

type fakeRevoker struct {
	mu       sync.Mutex
	onRevoke func()
	// openedLater is counted from the second count on, like a session that began
	// to open after the first.
	openedLater      int
	counts           int
	active           int
	revoked          int
	revokedIDs       []string
	connectionErr    error
	pending          bool
	workspaceRevokes [][2]string
	workspaceErr     error
}

func (r *fakeRevoker) RevokeWorkspaceAccount(_ context.Context, workspaceID, accountID string) (revocation.Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.onRevoke != nil {
		r.onRevoke()
	}
	r.workspaceRevokes = append(r.workspaceRevokes, [2]string{workspaceID, accountID})
	return revocation.Status{Pending: r.pending}, r.workspaceErr
}

func (r *fakeRevoker) RevokeOrgAccount(context.Context, string, string) (revocation.Status, error) {
	return revocation.Status{}, nil
}

func (r *fakeRevoker) RevokeGrant(context.Context, string) (revocation.Status, error) {
	return revocation.Status{}, nil
}

func (r *fakeRevoker) CountForConnection(context.Context, string) (int, error) {
	r.counts++
	if r.counts > 1 {
		return r.active + r.openedLater, nil
	}
	return r.active, nil
}

func (r *fakeRevoker) RevokeConnection(_ context.Context, connectionID string) (revocation.Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revoked++
	r.revokedIDs = append(r.revokedIDs, connectionID)
	if r.pending {
		return revocation.Status{Pending: true}, r.connectionErr
	}
	return revocation.Status{Revoked: r.active}, r.connectionErr
}

type fakeSchemaCache struct{ purged []int64 }

func (c *fakeSchemaCache) PurgeConnection(connectionID int64) {
	c.purged = append(c.purged, connectionID)
}

func (p *captureProber) Probe(_ context.Context, _ execution.Scope, creds credentials.Credentials, limits execution.Limits, _ func(metadata.SchemaInspector) error) error {
	p.creds, p.limits, p.probed = creds, limits, true
	return execution.ErrSchemaUnsupported
}

func (p *fakeTargetPolicy) Check(context.Context, string, string) error {
	p.calls++
	return p.err
}

func setPermissions(service *Service, permissions ...string) {
	service.deps.Requirer = testRequirer(service.deps.Store, permissions...)
}

func testRequirer(store Store, permissions ...string) *access.Requirer {
	policy := fakePolicy{permissions: make(map[string]bool, len(permissions))}
	for _, permission := range permissions {
		policy.permissions[permission] = true
	}
	return access.NewRequirer(storeDirectory{store: store}, policy)
}

func catalogFixture() (*Service, *fakeStore, *fakeCredentials, access.Principal) {
	orgID, accountID := int64(1), int64(7)
	store := &fakeStore{
		members:      map[[2]int64]bool{{orgID, accountID}: true},
		workspaces:   map[int64]database.Workspace{10: {ID: 10, OrgID: &orgID, OwnerType: "org", OwnerID: orgID}},
		environments: map[int64]database.Environment{20: {ID: 20, WorkspaceID: 10}},
		connections: map[int64]database.Connection{30: {
			ID: 30, WorkspaceID: 10, EnvironmentID: 20, Name: "primary", Driver: "fake",
			Params: json.RawMessage(`{"host":"old"}`), AccessMode: "open", SchemaSnapshotPolicy: database.SchemaSnapshotPolicyInherit,
		}},
		nextID: 30,
	}
	provider := newFakeCredentials()
	store.creds = provider
	service := New(Deps{
		Store:       store,
		Requirer:    testRequirer(store, access.PermConnRead, access.PermConnUpdate, access.PermConnCreate, access.PermConnDelete, access.PermConnRevealSecret),
		Credentials: provider, Writer: provider, RevealPolicy: fakeRevealPolicy{allowed: true},
		SpecLookup: func(string) (engine.ConnectionSpec, bool) { return fakeSpec{}, true },
	})
	principal := access.Principal{Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: accountID}}
	return service, store, provider, principal
}

func TestGetForeignAndUnknownConnectionAreNotFound(t *testing.T) {
	service, _, _, principal := catalogFixture()
	for _, ref := range []ConnRef{
		{OrgID: 1, WorkspaceID: 10, ConnectionID: 999},
		{OrgID: 1, WorkspaceID: 999, ConnectionID: 30},
	} {
		if _, err := service.Get(context.Background(), principal, ref); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get(%+v) error = %v, want ErrNotFound", ref, err)
		}
	}
}

type movedConnectionStore struct {
	*fakeStore
	reads int
}

func (s *movedConnectionStore) GetConnection(ctx context.Context, id int64) (database.Connection, bool, error) {
	conn, found, err := s.fakeStore.GetConnection(ctx, id)
	s.reads++
	if s.reads > 1 {
		conn.WorkspaceID = 11
	}
	return conn, found, err
}

func TestLoadConnectionRechecksWorkspaceAfterAuthorization(t *testing.T) {
	_, store, provider, principal := catalogFixture()
	moved := &movedConnectionStore{fakeStore: store}
	service := New(Deps{
		Store:       moved,
		Requirer:    testRequirer(moved, access.PermConnRead),
		Credentials: provider, Writer: provider, RevealPolicy: fakeRevealPolicy{allowed: true},
		SpecLookup: func(string) (engine.ConnectionSpec, bool) { return fakeSpec{}, true },
	})
	_, err := service.Get(context.Background(), principal, ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get error = %v, want ErrNotFound when the stored connection no longer belongs to the authorized workspace", err)
	}
}

func TestUpdateSecretsKeepClearAndReplacePerName(t *testing.T) {
	for _, name := range allSecretNames {
		t.Run(string(name), func(t *testing.T) {
			service, _, provider, principal := catalogFixture()
			provider.states[name] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
			provider.values[name] = "old"
			ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}

			newName := "renamed"
			if _, err := service.Update(context.Background(), principal, UpdateInput{Ref: ref, Name: &newName}); err != nil {
				t.Fatalf("keep Update: %v", err)
			}
			if len(provider.setCalls[name]) != 0 || provider.clearCalls[name] != 0 {
				t.Fatalf("absent secret was changed: sets=%v clears=%d", provider.setCalls[name], provider.clearCalls[name])
			}

			if _, err := service.Update(context.Background(), principal, UpdateInput{Ref: ref, Secrets: map[credentials.SecretName]*string{name: nil}}); err != nil {
				t.Fatalf("clear Update: %v", err)
			}
			if provider.clearCalls[name] != 1 {
				t.Fatalf("clear calls = %d, want 1", provider.clearCalls[name])
			}

			replacement := "new"
			if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Secrets: map[credentials.SecretName]*string{name: &replacement}, Force: true})); err != nil {
				t.Fatalf("replace Update: %v", err)
			}
			calls := provider.setCalls[name]
			if len(calls) != 1 || calls[0] != replacement {
				t.Fatalf("set calls = %v, want [%q]", calls, replacement)
			}
		})
	}
}

func TestUpdateWithParamsClearsLegacyColumnsOfConnectionNeedingReentry(t *testing.T) {
	service, store, _, principal := catalogFixture()
	conn := store.connections[30]
	conn.DSNEncrypted = "legacy-dsn"
	store.connections[30] = conn
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}

	view, err := service.Get(context.Background(), principal, ref)
	if err != nil || !view.NeedsReentry {
		t.Fatalf("Get: needs_reentry = %v, error = %v; want true", view.NeedsReentry, err)
	}
	newName := "renamed"
	if _, err := service.Update(context.Background(), principal, UpdateInput{Ref: ref, Name: &newName}); err != nil {
		t.Fatalf("name-only Update: %v", err)
	}
	if !store.connections[30].HasLegacyColumns() {
		t.Fatal("an update without connection settings cleared the legacy columns")
	}
	password := "pw"
	if _, err := service.Update(context.Background(), principal, UpdateInput{
		Ref: ref, Params: engine.Params{"host": "db"}, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &password},
	}); err != nil {
		t.Fatalf("re-entry Update: %v", err)
	}
	if store.connections[30].HasLegacyColumns() {
		t.Fatal("re-entered connection still carries legacy columns")
	}
	view, err = service.Get(context.Background(), principal, ref)
	if err != nil || view.NeedsReentry {
		t.Fatalf("Get after re-entry: needs_reentry = %v, error = %v; want false", view.NeedsReentry, err)
	}
}

func TestCreateHonorsTargetPolicyDenial(t *testing.T) {
	service, store, _, principal := catalogFixture()
	want := errors.New("denied")
	targetPolicy := &fakeTargetPolicy{err: want}
	service.deps.TargetPolicy = targetPolicy
	_, err := service.Create(context.Background(), principal, CreateInput{OrgID: 1, WorkspaceID: 10, Name: "new", Driver: "fake", Params: engine.Params{"host": "db"}})
	if !errors.Is(err, want) {
		t.Fatalf("Create error = %v, want %v", err, want)
	}
	if len(store.connections) != 1 {
		t.Fatalf("connections changed after policy denial: %d", len(store.connections))
	}
}

func TestUpdateRejectsClearingRequiredSSHSecret(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	conn := store.connections[30]
	conn.Driver = "postgres"
	conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
	conn.SSHConfig = json.RawMessage(`{"enabled":true,"host":"bastion","user":"deploy","auth_method":"password","insecure_skip_host_key":true}`)
	store.connections[30] = conn
	service.deps.SpecLookup = engine.ConnectionSpecFor
	provider.states[credentials.SecretSSHPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	provider.values[credentials.SecretSSHPassword] = "stored"

	_, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Secrets: map[credentials.SecretName]*string{credentials.SecretSSHPassword: nil}}))
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("Update error = %v, want ErrValidation", err)
	}
	if provider.clearCalls[credentials.SecretSSHPassword] != 0 {
		t.Fatal("required SSH password was cleared")
	}
}

func TestUpdateActiveSessionsRequireForceAndRevokeAfterChange(t *testing.T) {
	service, store, _, principal := catalogFixture()
	revoker := &fakeRevoker{active: 2}
	service.deps.Revoker = revoker
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
	nextParams := engine.Params{"host": "new"}
	if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Params: nextParams})); !errors.Is(err, ErrActiveSessions) {
		t.Fatalf("Update error = %v, want ErrActiveSessions", err)
	}
	if revoker.revoked != 0 || store.cacheDeletes != 0 {
		t.Fatalf("denied update side effects: revoked=%d cache_deletes=%d", revoker.revoked, store.cacheDeletes)
	}
	if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Params: nextParams, Force: true})); err != nil {
		t.Fatalf("forced Update: %v", err)
	}
	if revoker.revoked != 1 || store.cacheDeletes != 1 {
		t.Fatalf("forced update side effects: revoked=%d cache_deletes=%d", revoker.revoked, store.cacheDeletes)
	}
}

// A session that begins to open after the gate can still use the old target.
func TestUpdateEndsSessionsThatOpenedAfterTheGate(t *testing.T) {
	for name, tc := range map[string]struct {
		in          UpdateInput
		openedLater int
		want        int
	}{
		"target change":            {UpdateInput{Params: engine.Params{"host": "new"}}, 1, 1},
		"forced target change":     {UpdateInput{Params: engine.Params{"host": "new"}, Force: true}, 1, 1},
		"target change, none open": {UpdateInput{Params: engine.Params{"host": "new"}}, 0, 0},
		"rename":                   {UpdateInput{Name: new("renamed")}, 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			service, _, _, principal := catalogFixture()
			revoker := &fakeRevoker{openedLater: tc.openedLater}
			service.deps.Revoker = revoker
			tc.in.Ref = ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
			if _, err := service.Update(context.Background(), principal, tc.in); err != nil {
				t.Fatal(err)
			}
			if revoker.revoked != tc.want {
				t.Fatalf("revocations = %d, want %d", revoker.revoked, tc.want)
			}
		})
	}
}

func TestRestrictingOpenConnectionRevokesDatabaseSessions(t *testing.T) {
	service, store, _, principal := catalogFixture()
	conn := store.connections[30]
	conn.AccessMode = "open"
	store.connections[30] = conn
	revoker := &fakeRevoker{}
	service.deps.Revoker = revoker
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}

	restricted, open := "restricted", "open"
	if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{AccessMode: &restricted})); err != nil {
		t.Fatalf("restrict: %v", err)
	}
	if revoker.revoked != 1 || revoker.revokedIDs[0] != "30" {
		t.Fatalf("restrict revoked=%d ids=%v", revoker.revoked, revoker.revokedIDs)
	}
	if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{AccessMode: &open})); err != nil {
		t.Fatalf("open: %v", err)
	}
	if revoker.revoked != 1 {
		t.Fatalf("opening a connection revoked database sessions: %d", revoker.revoked)
	}
}

func TestTestConnectionIDAuthorizesBeforeLoadingSecrets(t *testing.T) {
	service, _, provider, principal := catalogFixture()
	setPermissions(service, access.PermConnCreate)
	connectionID := int64(30)
	_, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: &connectionID, Driver: "fake", Params: engine.Params{"host": "db"}})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("Test error = %v, want ErrForbidden", err)
	}
	if provider.revealCalls != 0 {
		t.Fatalf("Reveal called %d times before authorization", provider.revealCalls)
	}
}

func TestTestConnectionIDLoadsMissingSecretsAfterAuthorization(t *testing.T) {
	service, _, provider, principal := catalogFixture()
	recorder := &auditRecorder{}
	service.deps.Audit = recorder
	provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	provider.values[credentials.SecretPassword] = "stored-password"
	prober := &captureProber{}
	service.deps.Prober = prober
	connectionID := int64(30)
	result, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: &connectionID, Driver: "fake", Params: engine.Params{"host": "old"}})
	if err != nil || !result.OK {
		t.Fatalf("Test = %+v, %v", result, err)
	}
	if provider.revealCalls != 1 {
		t.Fatalf("Reveal calls = %d, want 1", provider.revealCalls)
	}
	if len(recorder.events) != 0 {
		t.Fatalf("unchanged target audit events = %d, want 0", len(recorder.events))
	}
	if prober.creds.DSN != "fake://old/stored-password" {
		t.Fatalf("probe DSN did not include stored password")
	}
}

func connIDPtr(id int64) *int64 { return &id }

func TestTestConnectionProbesWithWorkspaceLimits(t *testing.T) {
	service, _, _, principal := catalogFixture()
	prober := &captureProber{}
	service.deps.Prober = prober
	limits := &fakeProbeLimits{limits: execution.Limits{MaxRows: 7, MaxBytes: 4096}}
	service.deps.ProbeLimits = limits
	if _, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, Driver: "fake", Params: engine.Params{"host": "db"}}); err != nil {
		t.Fatal(err)
	}
	if limits.workspace.ID != 10 {
		t.Fatalf("limits resolved for workspace %d, want 10", limits.workspace.ID)
	}
	if prober.limits != limits.limits {
		t.Fatalf("probe limits = %+v, want %+v", prober.limits, limits.limits)
	}
}

func TestTestConnectionIDChangedTargetReusesStoredSecretForRevealingUser(t *testing.T) {
	service, _, provider, principal := catalogFixture()
	recorder := &auditRecorder{}
	service.deps.Audit = recorder
	provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	provider.values[credentials.SecretPassword] = "stored-password"
	prober := &captureProber{}
	service.deps.Prober = prober
	result, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "fake", Params: engine.Params{"host": "corrected"}})
	if err != nil || !result.OK || !prober.probed || prober.creds.DSN != "fake://corrected/stored-password" {
		t.Fatalf("Test = %+v, %v dsn=%q", result, err, prober.creds.DSN)
	}
	if provider.revealCalls != 1 {
		t.Fatalf("Reveal calls = %d, want 1", provider.revealCalls)
	}
	if len(recorder.events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(recorder.events))
	}
	event := recorder.events[0]
	if event.Action != actionConnectionSecretRevealed || event.Resource != "connection" || event.ResourceID != "30" || event.Outcome != "success" || event.Metadata["secret_name"] != "password" || event.Metadata["workspace_id"] != "10" || event.Metadata["via"] != "test" || event.Actor.SubjectID == nil || *event.Actor.SubjectID != principal.Subject.ID {
		t.Fatalf("audit event = %+v", event)
	}
}

func TestTestConnectionIDChangedTargetAuditFailureStopsProbe(t *testing.T) {
	service, _, provider, principal := catalogFixture()
	service.deps.Audit = failingAudit{}
	provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	provider.values[credentials.SecretPassword] = "stored-password"
	prober := &captureProber{}
	service.deps.Prober = prober

	_, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "fake", Params: engine.Params{"host": "corrected"}})
	if err == nil || provider.revealCalls != 1 || prober.probed {
		t.Fatalf("Test error = %v reveals=%d probed=%v", err, provider.revealCalls, prober.probed)
	}
}

func TestTestConnectionIDRejectsReferenceSourcedSecret(t *testing.T) {
	service, _, provider, principal := catalogFixture()
	provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceReference}
	prober := &captureProber{}
	service.deps.Prober = prober
	_, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "fake", Params: engine.Params{"host": "old"}})
	if !errors.Is(err, ErrValidation) || provider.revealCalls != 0 || prober.probed {
		t.Fatalf("Test error = %v reveals=%d probed=%v", err, provider.revealCalls, prober.probed)
	}
}

func TestTestConnectionIDSuppliedSecretWorksForChangedTarget(t *testing.T) {
	service, _, provider, principal := catalogFixture()
	provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	provider.values[credentials.SecretPassword] = "stored-password"
	prober := &captureProber{}
	service.deps.Prober = prober
	supplied := "typed"
	result, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "fake", Params: engine.Params{"host": "other"}, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &supplied}})
	if err != nil || !result.OK || prober.creds.DSN != "fake://other/typed" || provider.revealCalls != 0 {
		t.Fatalf("Test = %+v, %v dsn=%q reveals=%d", result, err, prober.creds.DSN, provider.revealCalls)
	}
}

func TestTestHonorsTargetPolicyDenial(t *testing.T) {
	service, _, _, principal := catalogFixture()
	want := errors.New("denied")
	service.deps.TargetPolicy = &fakeTargetPolicy{err: want}
	prober := &captureProber{}
	service.deps.Prober = prober
	_, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, Driver: "fake", Params: engine.Params{"host": "db"}})
	if !errors.Is(err, want) || prober.probed {
		t.Fatalf("Test error = %v probed=%v", err, prober.probed)
	}
}

func TestUpdateHonorsTargetPolicyDenial(t *testing.T) {
	service, store, _, principal := catalogFixture()
	want := errors.New("denied")
	service.deps.TargetPolicy = &fakeTargetPolicy{err: want}
	_, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Params: engine.Params{"host": "new"}}))
	if !errors.Is(err, want) || string(store.connections[30].Params) != `{"host":"old"}` {
		t.Fatalf("Update error = %v params=%s", err, store.connections[30].Params)
	}
}

func TestCreateSuccessAndDelete(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	ancestry := &fakeAncestry{}
	service.deps.Ancestry = ancestry
	secret := "pw"
	env := int64(20)
	view, err := service.Create(context.Background(), principal, CreateInput{OrgID: 1, WorkspaceID: 10, EnvironmentID: &env, Name: " new ", Driver: "fake", Params: engine.Params{"host": "db"}, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &secret}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if view.Name != "new" || view.Params["host"] != "db" || !view.Secrets[credentials.SecretPassword].Set || provider.values[credentials.SecretPassword] != "pw" {
		t.Fatalf("view = %+v", view)
	}
	if _, err := service.Delete(context.Background(), principal, ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: view.ID}); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := store.connections[view.ID]; ok || len(ancestry.invalidated) != 1 || ancestry.invalidated[0] != view.ID {
		t.Fatalf("connection remains or ancestry not invalidated: %v", ancestry.invalidated)
	}
}

func TestMutationsDenyMissingPermissionAndNonMembers(t *testing.T) {
	create := CreateInput{OrgID: 1, WorkspaceID: 10, Name: "n", Driver: "fake", Params: engine.Params{"host": "db"}}
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
	name := "x"
	calls := map[string]func(*Service, access.Principal) error{
		"create": func(s *Service, p access.Principal) error {
			_, err := s.Create(context.Background(), p, create)
			return err
		},
		"update": func(s *Service, p access.Principal) error {
			_, err := s.Update(context.Background(), p, updateInputFor(ref, UpdateInput{Name: &name}))
			return err
		},
		"delete": func(s *Service, p access.Principal) error {
			_, err := s.Delete(context.Background(), p, ref)
			return err
		},
	}
	for label, call := range calls {
		t.Run(label+"/no permission", func(t *testing.T) {
			service, store, _, principal := catalogFixture()
			setPermissions(service)
			if err := call(service, principal); !errors.Is(err, ErrForbidden) {
				t.Fatalf("error = %v, want ErrForbidden", err)
			}
			if len(store.connections) != 1 || store.connections[30].Name != "primary" {
				t.Fatal("denied call changed state")
			}
		})
		t.Run(label+"/non member", func(t *testing.T) {
			service, _, _, principal := catalogFixture()
			principal.Subject.ID = 99
			if err := call(service, principal); !errors.Is(err, ErrNotFound) {
				t.Fatalf("error = %v, want ErrNotFound", err)
			}
		})
		t.Run(label+"/non account subject", func(t *testing.T) {
			service, _, _, principal := catalogFixture()
			principal.Subject.Kind = access.SubjectKind("service")
			if err := call(service, principal); !errors.Is(err, ErrNotFound) {
				t.Fatalf("error = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestConnectionInOtherWorkspaceOrEnvironmentIsNotFound(t *testing.T) {
	service, store, _, principal := catalogFixture()
	orgID := int64(1)
	store.workspaces[11] = database.Workspace{ID: 11, OrgID: &orgID, OwnerType: "org", OwnerID: orgID}
	wrongEnv := int64(21)
	name := "x"
	for _, ref := range []ConnRef{
		{OrgID: 1, WorkspaceID: 11, ConnectionID: 30},
		{OrgID: 1, WorkspaceID: 10, EnvironmentID: &wrongEnv, ConnectionID: 30},
	} {
		if _, err := service.Get(context.Background(), principal, ref); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get(%+v) = %v", ref, err)
		}
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Name: &name})); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Update(%+v) = %v", ref, err)
		}
		if _, err := service.Delete(context.Background(), principal, ref); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Delete(%+v) = %v", ref, err)
		}
	}
	if len(store.connections) != 1 {
		t.Fatal("foreign delete removed the connection")
	}
}

func TestConnectionViewJSONOmitsSecretValuesAndReflectsRevealPermission(t *testing.T) {
	service, _, provider, principal := catalogFixture()
	provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	provider.values[credentials.SecretPassword] = "highly-secret-value"
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
	view, err := service.Get(context.Background(), principal, ref)
	if err != nil || !view.Secrets[credentials.SecretPassword].Revealable {
		t.Fatalf("Get = %+v, %v", view, err)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), "highly-secret-value") {
		t.Fatalf("view JSON contains secret value: %s", raw)
	}

	setPermissions(service, access.PermConnRead)
	view, err = service.Get(context.Background(), principal, ref)
	if err != nil || !view.Secrets[credentials.SecretPassword].Set || view.Secrets[credentials.SecretPassword].Revealable {
		t.Fatalf("read-only Get = %+v, %v", view, err)
	}
}

func TestConnectionViewResolvesRevealPolicyOncePerView(t *testing.T) {
	service, _, provider, principal := catalogFixture()
	for _, name := range allSecretNames {
		provider.states[name] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	}
	policy := &countingRevealPolicy{}
	service.deps.RevealPolicy = policy
	if _, err := service.Get(context.Background(), principal, ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}); err != nil {
		t.Fatal(err)
	}
	if policy.calls != 1 {
		t.Fatalf("reveal policy evaluated %d times, want 1", policy.calls)
	}
}

func TestCreateLeavesNoConnectionWhenLaterStepFails(t *testing.T) {
	secret := "pw"
	secrets := map[credentials.SecretName]*string{credentials.SecretPassword: &secret}
	for name, mutate := range map[string]func(*fakeStore, *fakeCredentials){
		"structured columns": func(s *fakeStore, _ *fakeCredentials) { s.structuredErr = errors.New("boom") },
		"secrets": func(_ *fakeStore, c *fakeCredentials) {
			c.setErr = map[credentials.SecretName]error{credentials.SecretPassword: errors.New("boom")}
		},
	} {
		t.Run(name, func(t *testing.T) {
			service, store, provider, principal := catalogFixture()
			service.deps.Ancestry = &fakeAncestry{}
			mutate(store, provider)
			_, err := service.Create(context.Background(), principal, CreateInput{OrgID: 1, WorkspaceID: 10, Name: "n", Driver: "fake", Params: engine.Params{"host": "db"}, Secrets: secrets})
			if err == nil {
				t.Fatal("Create succeeded")
			}
			if len(store.connections) != 1 {
				t.Fatalf("half-configured connection remains: %d rows", len(store.connections))
			}
		})
	}
}

func TestUpdateRestoresStateWhenLaterStepFails(t *testing.T) {
	newPassword, newSSH := "new-password", "ssh-secret"
	name := "renamed"
	input := UpdateInput{Name: &name, Params: engine.Params{"host": "new"}, Force: true, Secrets: map[credentials.SecretName]*string{
		credentials.SecretPassword: &newPassword, credentials.SecretSSHPassword: &newSSH,
	}}
	for label, mutate := range map[string]func(*fakeStore, *fakeCredentials){
		"structured columns": func(s *fakeStore, _ *fakeCredentials) { s.structuredErr = errors.New("boom") },
		"second secret": func(_ *fakeStore, c *fakeCredentials) {
			c.setErr = map[credentials.SecretName]error{credentials.SecretSSHPassword: errors.New("boom")}
		},
	} {
		t.Run(label, func(t *testing.T) {
			service, store, provider, principal := catalogFixture()
			provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
			provider.values[credentials.SecretPassword] = "old-password"
			mutate(store, provider)
			_, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, input))
			if err == nil {
				t.Fatal("Update succeeded")
			}
			store.structuredErr = nil
			conn := store.connections[30]
			if conn.Name != "primary" || string(conn.Params) != `{"host":"old"}` {
				t.Fatalf("columns not restored: name=%q params=%s", conn.Name, conn.Params)
			}
			if provider.values[credentials.SecretPassword] != "old-password" || provider.states[credentials.SecretSSHPassword].Set {
				t.Fatalf("secrets not restored: %v %v", provider.values, provider.states)
			}
		})
	}
}

func TestCreateSecretFailureStoresNothing(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	service.deps.Ancestry = &fakeAncestry{}
	password, sshPassword := "pw", "ssh"
	provider.setErr = map[credentials.SecretName]error{credentials.SecretSSHPassword: errors.New("boom")}
	_, err := service.Create(context.Background(), principal, CreateInput{OrgID: 1, WorkspaceID: 10, Name: "n", Driver: "fake", Params: engine.Params{"host": "db"}, Secrets: map[credentials.SecretName]*string{
		credentials.SecretPassword: &password, credentials.SecretSSHPassword: &sshPassword,
	}})
	if err == nil {
		t.Fatal("Create succeeded")
	}
	if len(store.connections) != 1 || store.nextID != 30 {
		t.Fatalf("connection rows = %d, next id = %d, want only the fixture row", len(store.connections), store.nextID)
	}
	if len(provider.states) != 0 || len(provider.values) != 0 {
		t.Fatalf("secrets stored after failed create: %v", provider.states)
	}
}

func TestUpdateReplansWhenConnectionChangesBeforeLock(t *testing.T) {
	service, store, _, principal := catalogFixture()
	store.beforeLock = func(s *fakeStore) {
		s.beforeLock = nil
		conn := s.connections[30]
		conn.AccessMode = "restricted"
		s.connections[30] = conn
	}
	name := "renamed"
	if _, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Name: &name})); err != nil {
		t.Fatalf("Update: %v", err)
	}
	conn := store.connections[30]
	if conn.Name != "renamed" || conn.AccessMode != "restricted" {
		t.Fatalf("name=%q access_mode=%q, want the rename applied on top of the concurrent restriction", conn.Name, conn.AccessMode)
	}
	if store.lockedUpdates != 2 {
		t.Fatalf("locked updates = %d, want 2", store.lockedUpdates)
	}
}

func TestUpdateReplansWhenSecretsChangeBeforeLock(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	store.beforeLock = func(s *fakeStore) {
		s.beforeLock = nil
		provider.states[credentials.SecretSSHPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
		provider.values[credentials.SecretSSHPassword] = "concurrent"
	}
	password := "new-password"
	if _, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &password}})); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if store.lockedUpdates != 2 {
		t.Fatalf("locked updates = %d, want 2", store.lockedUpdates)
	}
	if provider.values[credentials.SecretPassword] != "new-password" || provider.values[credentials.SecretSSHPassword] != "concurrent" {
		t.Fatalf("secrets = %v, want both the update and the concurrent secret", provider.values)
	}
}

func TestUpdateReadsSecretStatesAtMostOncePerPlan(t *testing.T) {
	password, sshPassword := "new-password", "new-ssh"
	name := "renamed"
	ssh := &SSHConfig{Enabled: true, Host: "bastion", User: "ops", AuthMethod: "password", InsecureSkipHostKey: true}
	// Every check that needs the states applies: a secret changes, the target
	// moves, and the SSH configuration is validated against stored secrets.
	everything := UpdateInput{Params: engine.Params{"host": "new"}, SSHConfig: ssh, Secrets: map[credentials.SecretName]*string{
		credentials.SecretPassword: &password, credentials.SecretSSHPassword: &sshPassword,
	}}
	concurrentRename := func(s *fakeStore) {
		s.beforeLock = nil
		conn := s.connections[30]
		conn.Name = "concurrent"
		s.connections[30] = conn
	}
	for label, tc := range map[string]struct {
		input      UpdateInput
		beforeLock func(*fakeStore)
		want       int
	}{
		"name only":                 {input: UpdateInput{Name: &name}, want: 0},
		"secret, target and tunnel": {input: everything, want: 1},
		"replanned after a rename":  {input: everything, beforeLock: concurrentRename, want: 2},
	} {
		t.Run(label, func(t *testing.T) {
			service, store, provider, principal := catalogFixture()
			store.connections[30] = withDriver(store.connections[30], "postgres")
			provider.states[credentials.SecretTLSClientKey] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
			provider.values[credentials.SecretTLSClientKey] = "stored-key"
			store.beforeLock = tc.beforeLock
			if _, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, tc.input)); err != nil {
				t.Fatalf("Update: %v", err)
			}
			// The returned connection describes the secrets once more, as saved.
			if want := tc.want + 1; provider.describeCalls != want {
				t.Fatalf("secret states read %d times, want %d", provider.describeCalls, want)
			}
		})
	}
}

func withDriver(conn database.Connection, driver string) database.Connection {
	conn.Driver = driver
	return conn
}

func TestUpdateGivesUpWhenConnectionKeepsChanging(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	revoker := &fakeRevoker{active: 1}
	service.deps.Revoker = revoker
	store.beforeLock = func(s *fakeStore) {
		conn := s.connections[30]
		conn.Name += "!"
		s.connections[30] = conn
	}
	password := "new-password"
	input := UpdateInput{Params: engine.Params{"host": "new"}, Force: true, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &password}}
	_, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, input))
	if !errors.Is(err, ErrConnectionChanged) {
		t.Fatalf("Update error = %v, want ErrConnectionChanged", err)
	}
	conn := store.connections[30]
	if string(conn.Params) != `{"host":"old"}` || provider.states[credentials.SecretPassword].Set || revoker.revoked != 0 {
		t.Fatalf("abandoned update left effects: params=%s secrets=%v revoked=%d", conn.Params, provider.states, revoker.revoked)
	}
	if store.lockedUpdates != updateAttempts {
		t.Fatalf("locked updates = %d, want %d", store.lockedUpdates, updateAttempts)
	}
}

type plainWriter struct{ credentials.Writer }

func TestSecretWritesRefuseNonTransactionalWriter(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	service.deps.Ancestry = &fakeAncestry{}
	service.deps.Writer = plainWriter{Writer: provider}
	password := "pw"
	secrets := map[credentials.SecretName]*string{credentials.SecretPassword: &password}
	if _, err := service.Create(context.Background(), principal, CreateInput{OrgID: 1, WorkspaceID: 10, Name: "n", Driver: "fake", Params: engine.Params{"host": "db"}, Secrets: secrets}); err == nil {
		t.Fatal("Create succeeded with a writer that cannot join the transaction")
	}
	if _, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Secrets: secrets})); err == nil {
		t.Fatal("Update succeeded with a writer that cannot join the transaction")
	}
	if len(store.connections) != 1 || len(provider.setCalls) != 0 {
		t.Fatalf("rows=%d set calls=%v, want no writes", len(store.connections), provider.setCalls)
	}
	name := "renamed"
	if _, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Name: &name})); err != nil {
		t.Fatalf("Update without secrets: %v", err)
	}
}

type countingRevealPolicy struct{ calls int }

func (p *countingRevealPolicy) Allowed(context.Context, credentials.OrgRef, access.Principal) (bool, error) {
	p.calls++
	return true, nil
}

func TestUpdateRejectsReplaceAndClearOfReferenceSecret(t *testing.T) {
	replacement := "new"
	for label, change := range map[string]*string{"replace": &replacement, "clear": nil} {
		t.Run(label, func(t *testing.T) {
			service, store, provider, principal := catalogFixture()
			provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceReference}
			name := "renamed"
			_, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Name: &name, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: change}}))
			var validation *ValidationError
			if !errors.As(err, &validation) || validation.Fields["secrets.password"] == "" {
				t.Fatalf("Update error = %v, want field error on secrets.password", err)
			}
			if store.connections[30].Name != "primary" || len(provider.setCalls[credentials.SecretPassword]) != 0 || provider.clearCalls[credentials.SecretPassword] != 0 {
				t.Fatal("rejected update wrote state")
			}
			if provider.states[credentials.SecretPassword].Source != credentials.SourceReference {
				t.Fatal("reference binding lost")
			}
		})
	}
}

func TestUpdateKeepsReferenceSecretWhenAbsent(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceReference}
	name := "renamed"
	if _, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Name: &name})); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if store.connections[30].Name != "renamed" || provider.states[credentials.SecretPassword].Source != credentials.SourceReference {
		t.Fatal("keep did not preserve reference secret")
	}
}

func TestGetRejectsNonAccountSubject(t *testing.T) {
	service, _, _, principal := catalogFixture()
	principal.Subject.Kind = access.SubjectKind("service")
	if _, err := service.Get(context.Background(), principal, ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get error = %v, want ErrNotFound", err)
	}
}

func TestTestConnectionIDSSHHostOrUserChangeCountsAsChangedTarget(t *testing.T) {
	base := SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true}
	for label, mutate := range map[string]func(*SSHConfig){
		"host": func(c *SSHConfig) { c.Host = "evil" },
		"user": func(c *SSHConfig) { c.User = "root" },
	} {
		t.Run(label, func(t *testing.T) {
			service, store, provider, principal := catalogFixture()
			setPermissions(service, access.PermConnCreate, access.PermConnRead)
			conn := store.connections[30]
			conn.Driver = "postgres"
			conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
			stored, _ := json.Marshal(base)
			conn.SSHConfig = stored
			store.connections[30] = conn
			service.deps.SpecLookup = engine.ConnectionSpecFor
			provider.states[credentials.SecretSSHPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
			provider.values[credentials.SecretSSHPassword] = "stored-ssh"
			service.deps.Prober = &captureProber{}
			changed := base
			mutate(&changed)
			_, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "postgres", Params: engine.Params{"host": "db", "port": "5432", "username": "user"}, SSHConfig: &changed})
			if !errors.Is(err, ErrValidation) || provider.revealCalls != 0 {
				t.Fatalf("Test error = %v reveals=%d", err, provider.revealCalls)
			}
		})
	}
}

func TestTestConnectionIDRepointedTunnelRejectsDatabasePasswordForNonRevealingUser(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	recorder := &auditRecorder{}
	service.deps.Audit = recorder
	setPermissions(service, access.PermConnCreate, access.PermConnRead)
	conn := store.connections[30]
	conn.Driver = "postgres"
	conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
	conn.SSHConfig = json.RawMessage(`{"enabled":true,"host":"bastion-a","port":22,"user":"deploy","auth_method":"password","insecure_skip_host_key":true}`)
	store.connections[30] = conn
	service.deps.SpecLookup = engine.ConnectionSpecFor
	for name, value := range map[credentials.SecretName]string{credentials.SecretPassword: "db-password", credentials.SecretSSHPassword: "ssh-password"} {
		provider.states[name] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
		provider.values[name] = value
	}
	prober := &captureProber{}
	service.deps.Prober = prober
	next := &SSHConfig{Enabled: true, Host: "bastion-b", Port: 22, User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true}
	_, err := service.Test(context.Background(), principal, TestInput{
		OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "postgres",
		Params: engine.Params{"host": "db", "port": "5432", "username": "user"}, SSHConfig: next,
	})
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Fields["secrets.password"] == "" {
		t.Fatalf("Test error = %v, want database password field error", err)
	}
	if provider.revealCalls != 0 || prober.probed || len(recorder.events) != 0 {
		t.Fatalf("denied test revealed, audited, or probed: reveals=%d audits=%d probed=%v", provider.revealCalls, len(recorder.events), prober.probed)
	}
}

type failingProber struct{ err error }

func (p failingProber) Probe(context.Context, execution.Scope, credentials.Credentials, execution.Limits, func(metadata.SchemaInspector) error) error {
	return p.err
}

type callbackProber struct{}

type emptyInspector struct{ metadata.SchemaInspector }

func (emptyInspector) Tree() metadata.Tree { return metadata.Tree{} }

func (callbackProber) Probe(_ context.Context, _ execution.Scope, _ credentials.Credentials, _ execution.Limits, fn func(metadata.SchemaInspector) error) error {
	return fn(emptyInspector{})
}

func TestRedactSecrets(t *testing.T) {
	const pem = "-----BEGIN KEY-----\nAAAA\nBBBB\n-----END KEY-----\n"
	tests := []struct {
		name    string
		text    string
		dsn     string
		secrets map[string]string
		want    string
	}{
		{name: "empty secret does not blank text", text: "dial failed", secrets: map[string]string{"password": ""}, want: "dial failed"},
		{name: "short secret", text: "auth failed for pw", secrets: map[string]string{"password": "pw"}, want: "auth failed for [redacted]"},
		{name: "url-escaped password in dsn fragment", text: "parse postgres://u:p%40ss%2Fw%20d@h/db failed", secrets: map[string]string{"password": "p@ss/w d"}, want: "parse postgres://u:[redacted]@h/db failed"},
		{name: "query-escaped password", text: "bad dsn password=p%40ss+w", secrets: map[string]string{"password": "p@ss w"}, want: "bad dsn password=[redacted]"},
		{name: "json-escaped pem", text: `key rejected: "-----BEGIN KEY-----\nAAAA\nBBBB\n-----END KEY-----\n"`, secrets: map[string]string{"ssh_private_key": pem}, want: `key rejected: "[redacted]"`},
		{name: "newline-collapsed pem", text: "key rejected: -----BEGIN KEY----- AAAA BBBB -----END KEY-----", secrets: map[string]string{"ssh_private_key": pem}, want: "key rejected: [redacted]"},
		{name: "dsn echo", text: "dial tcp: postgres://u:x@h:1/db refused", dsn: "postgres://u:x@h:1/db", want: "dial tcp: [redacted] refused"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := redactSecrets(tc.text, tc.dsn, tc.secrets); got != tc.want {
				t.Fatalf("redactSecrets = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTestRedactsStoredSecretEchoedByConnectError(t *testing.T) {
	service, _, provider, principal := catalogFixture()
	provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	provider.values[credentials.SecretPassword] = "stored-password"
	service.deps.Prober = failingProber{err: &execution.ConnectError{Err: errors.New("auth failed using stored-password")}}
	result, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "fake", Params: engine.Params{"host": "old"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.OK || strings.Contains(result.Error, "stored-password") || result.Stage != TestStageConnect || result.ErrorCategory != "target_unreachable" {
		t.Fatalf("result = %+v", result)
	}
}

func TestTestReportsFailedProbeStageAndCategory(t *testing.T) {
	const password = "typed-password"
	refused := errors.New("refused " + password)
	denied := fmt.Errorf("policy: %w", settings.ErrTargetDenied)
	tests := []struct {
		name string
		err  error
		want TestResult
	}{
		{"tunnel timeout", &execution.TunnelError{Err: context.DeadlineExceeded}, TestResult{Stage: TestStageSSHTunnel, ErrorCategory: "timeout", Error: "SSH tunnel: context deadline exceeded"}},
		{"tunnel refused", &execution.TunnelError{Err: refused}, TestResult{Stage: TestStageSSHTunnel, ErrorCategory: "target_unreachable", Error: "SSH tunnel: refused [redacted]"}},
		{"connect timeout", &execution.ConnectError{Err: context.DeadlineExceeded}, TestResult{Stage: TestStageConnect, ErrorCategory: "timeout", Error: "context deadline exceeded"}},
		{"connect cancelled", &execution.ConnectError{Err: context.Canceled}, TestResult{Stage: TestStageConnect, ErrorCategory: "cancelled", Error: "context canceled"}},
		{"connect denied", &execution.ConnectError{Err: denied}, TestResult{Stage: TestStageConnect, ErrorCategory: "policy_denied", Error: "policy: target connection denied"}},
		{"connect refused", &execution.ConnectError{Err: refused}, TestResult{Stage: TestStageConnect, ErrorCategory: "target_unreachable", Error: "refused [redacted]"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, _, _, principal := catalogFixture()
			service.deps.Prober = failingProber{err: tc.err}
			secret := password
			got, err := service.Test(context.Background(), principal, TestInput{
				OrgID: 1, WorkspaceID: 10, Driver: "fake", Params: engine.Params{"host": "db"},
				Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &secret},
			})
			if err != nil {
				t.Fatal(err)
			}
			got.LatencyMS = 0
			if got != tc.want {
				t.Fatalf("result = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestTestReturnsUnclassifiedProbeErrors(t *testing.T) {
	service, _, _, principal := catalogFixture()
	boom := errors.New("boom")
	service.deps.Prober = failingProber{err: boom}
	result, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, Driver: "fake", Params: engine.Params{"host": "db"}})
	if !errors.Is(err, boom) || result != (TestResult{}) {
		t.Fatalf("Test = %+v, %v, want an empty result and the probe error", result, err)
	}
}

func TestTestReportsUnregisteredDriver(t *testing.T) {
	service, _, _, principal := catalogFixture()
	service.deps.SpecLookup = engine.ConnectionSpecFor
	got, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, Driver: "db2"})
	if err != nil {
		t.Fatal(err)
	}
	want := TestResult{Stage: TestStageDriverInit, ErrorCategory: "unsupported_driver", Error: `engine: unknown engine: "db2"`}
	if got != want {
		t.Fatalf("result = %+v, want %+v", got, want)
	}
}

func TestTestRedactsStoredSecretEchoedByScopeDiscoveryError(t *testing.T) {
	service, _, provider, principal := catalogFixture()
	provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	provider.values[credentials.SecretPassword] = "stored-password"
	service.deps.Prober = callbackProber{}
	result, err := service.Test(context.Background(), principal, TestInput{
		OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "fake",
		Params: engine.Params{"host": "old"}, ParentScope: metadata.NewScopePath(metadata.ScopeSegment{Kind: "unknown", Name: "stored-password"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.OK || strings.Contains(result.ScopeDiscoveryError, "stored-password") || !strings.Contains(result.ScopeDiscoveryError, "[redacted]") {
		t.Fatalf("result = %+v", result)
	}
}

func TestRedactConnectionError(t *testing.T) {
	creds := credentials.Credentials{
		Driver: "postgres",
		DSN:    "postgresql://user:db-password@db.example.com:5432/app",
		TLS:    &engine.TLSConfig{ClientKeyPEM: "tls-private-key"},
		SSH:    &credentials.SSHConfig{Password: "ssh-password", PrivateKeyPEM: "ssh-private-key", Passphrase: "ssh-passphrase"},
	}
	message := "connect postgresql://user:db-password@db.example.com:5432/app db-password tls-private-key ssh-password ssh-private-key ssh-passphrase"
	redacted := RedactConnectionError(message, creds)
	for _, secret := range []string{creds.DSN, "db-password", "tls-private-key", "ssh-password", "ssh-private-key", "ssh-passphrase"} {
		if strings.Contains(redacted, secret) {
			t.Fatalf("redacted error contains %q: %s", secret, redacted)
		}
	}
}

type refResolver struct {
	creds credentials.Credentials
	err   error
	got   credentials.ConnectionRef
}

func (r *refResolver) Resolve(_ context.Context, ref credentials.ConnectionRef) (credentials.Credentials, error) {
	r.got = ref
	return r.creds, r.err
}

type fakeConnectionAuthorizer struct {
	conn  access.Connection
	err   error
	gotP  access.Principal
	gotR  access.ConnRef
	perms []string
}

func (a *fakeConnectionAuthorizer) Connection(_ context.Context, p access.Principal, ref access.ConnRef, anyOf ...string) (access.Connection, access.Workspace, error) {
	a.gotP, a.gotR, a.perms = p, ref, anyOf
	if a.err != nil {
		return access.Connection{}, access.Workspace{}, a.err
	}
	return a.conn, access.Workspace{ID: a.conn.WorkspaceID}, nil
}

func TestConnectErrorRedactorAuthorizesResolvesAndRedacts(t *testing.T) {
	principal := access.Principal{Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: 7}}
	ref := ConnRef{OrgID: 1, WorkspaceID: 2, ConnectionID: 3}
	resolver := &refResolver{creds: credentials.Credentials{Driver: "postgres", DSN: "postgresql://user:db-password@db.example.com:5432/app"}}
	authorizer := &fakeConnectionAuthorizer{conn: access.Connection{ID: 3, WorkspaceID: 2}}
	redacted, err := NewConnectErrorRedactor(resolver, authorizer).RedactConnectError(context.Background(), principal, ref, "dial failed: db-password")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(redacted, "db-password") {
		t.Fatalf("redacted message contains the secret: %s", redacted)
	}
	if authorizer.gotP.Subject != principal.Subject || authorizer.gotR != ref {
		t.Fatalf("authorized %+v %+v, want %+v %+v", authorizer.gotP, authorizer.gotR, principal, ref)
	}
	if len(authorizer.perms) == 0 {
		t.Fatal("redactor authorized without connection permissions")
	}
	want := credentials.ConnectionRef{OrgID: "1", WorkspaceID: "2", ConnectionID: "3"}
	if resolver.got != want {
		t.Fatalf("resolved %+v, want %+v", resolver.got, want)
	}

	failing := &refResolver{err: errors.New("resolve failed")}
	if _, err := NewConnectErrorRedactor(failing, authorizer).RedactConnectError(context.Background(), principal, ref, "dial failed"); err == nil {
		t.Fatal("a resolve failure returned no error")
	}
}

func TestConnectErrorRedactorRefusesUnauthorizedPrincipals(t *testing.T) {
	for _, denial := range []error{access.ErrNotFound, access.ErrForbidden} {
		resolver := &refResolver{creds: credentials.Credentials{Driver: "postgres", DSN: "postgresql://user:db-password@db.example.com:5432/app"}}
		authorizer := &fakeConnectionAuthorizer{err: denial}
		_, err := NewConnectErrorRedactor(resolver, authorizer).RedactConnectError(context.Background(), access.Principal{Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: 9}}, ConnRef{OrgID: 1, WorkspaceID: 2, ConnectionID: 3}, "dial failed: db-password")
		if !errors.Is(err, denial) {
			t.Fatalf("err = %v, want %v", err, denial)
		}
		if resolver.got != (credentials.ConnectionRef{}) {
			t.Fatalf("resolver ran for an unauthorized principal: %+v", resolver.got)
		}
	}
}

func TestConnectionTargetChanged(t *testing.T) {
	spec := fakeSpec{}
	tests := []struct {
		name string
		old  connectionTarget
		new  connectionTarget
		want bool
	}{
		{name: "verification downgrade", old: canonicalConnectionTarget(engine.Params{"host": "db"}, &TLSConfig{Mode: "verify-full"}, nil), new: canonicalConnectionTarget(engine.Params{"host": "db"}, &TLSConfig{Mode: "disable"}, nil), want: true},
		{name: "ca", old: canonicalConnectionTarget(engine.Params{"host": "db"}, &TLSConfig{Mode: "verify-ca", CAPEM: "ca-a"}, nil), new: canonicalConnectionTarget(engine.Params{"host": "db"}, &TLSConfig{Mode: "verify-ca", CAPEM: "ca-b"}, nil), want: true},
		{name: "server name", old: canonicalConnectionTarget(engine.Params{"host": "db"}, &TLSConfig{Mode: "verify-full", ServerName: "db-a"}, nil), new: canonicalConnectionTarget(engine.Params{"host": "db"}, &TLSConfig{Mode: "verify-full", ServerName: "db-b"}, nil), want: true},
		{name: "host", old: canonicalConnectionTarget(engine.Params{"host": "db-a"}, nil, nil), new: canonicalConnectionTarget(engine.Params{"host": "db-b"}, nil, nil), want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := connectionTargetChanged(spec, tc.old, tc.new); got != tc.want {
				t.Fatalf("connectionTargetChanged = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestConnectFailureCategory(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{context.DeadlineExceeded, "timeout"},
		{context.Canceled, "cancelled"},
		{fmt.Errorf("wrapped: %w", settings.ErrTargetDenied), "policy_denied"},
		{fmt.Errorf("%w: %q", engine.ErrUnknownEngine, "x"), "unsupported_driver"},
		{errors.New("connection refused"), "target_unreachable"},
	}
	for _, tc := range tests {
		if got := ConnectFailureCategory(tc.err); got != tc.want {
			t.Errorf("ConnectFailureCategory(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestTestResultAlwaysSerializesLatency(t *testing.T) {
	data, err := json.Marshal(TestResult{OK: false})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"latency_ms":0`) {
		t.Fatalf("json = %s", data)
	}
}

func TestUpdateTargetChangeRequiresStoredSecretsResupplied(t *testing.T) {
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
	newPassword := "new"

	t.Run("repoint host keeping password is rejected", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		setPermissions(service, access.PermConnUpdate)
		provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
		_, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Params: engine.Params{"host": "evil"}}))
		var validation *ValidationError
		if !errors.As(err, &validation) || validation.Fields["secrets.password"] == "" {
			t.Fatalf("Update error = %v, want field error on secrets.password", err)
		}
		if string(store.connections[30].Params) != `{"host":"old"}` {
			t.Fatalf("rejected update wrote params: %s", store.connections[30].Params)
		}
	})
	t.Run("repoint host with new password", func(t *testing.T) {
		service, _, provider, principal := catalogFixture()
		provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
		_, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Params: engine.Params{"host": "new"}, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &newPassword}}))
		if err != nil {
			t.Fatalf("Update: %v", err)
		}
	})
	t.Run("repoint host clearing password", func(t *testing.T) {
		service, _, provider, principal := catalogFixture()
		provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
		_, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Params: engine.Params{"host": "new"}, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: nil}}))
		if err != nil {
			t.Fatalf("Update: %v", err)
		}
	})
	t.Run("name-only edit keeps secrets", func(t *testing.T) {
		service, _, provider, principal := catalogFixture()
		provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
		name := "renamed"
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Name: &name})); err != nil {
			t.Fatalf("Update: %v", err)
		}
	})
	t.Run("database-only edit keeps secrets", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		conn := store.connections[30]
		conn.Driver = "postgres"
		conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user","database":"a"}`)
		store.connections[30] = conn
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
		_, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Params: engine.Params{"host": "db", "port": "5432", "username": "user", "database": "b"}}))
		if err != nil {
			t.Fatalf("Update: %v", err)
		}
	})
	t.Run("oracle service-only edit keeps secrets", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		conn := store.connections[30]
		conn.Driver = "oracle"
		conn.Params = json.RawMessage(`{"host":"db","port":"1521","username":"user","serviceName":"a"}`)
		store.connections[30] = conn
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
		_, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Params: engine.Params{"host": "db", "port": "1521", "username": "user", "serviceName": "b"}}))
		if err != nil {
			t.Fatalf("Update: %v", err)
		}
	})
}

func TestUpdateSSHTargetChangeRequiresStoredSecretsResupplied(t *testing.T) {
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}

	t.Run("ssh host change rejects kept secret and revokes database sessions once resupplied", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		setPermissions(service, access.PermConnUpdate)
		revoker := &fakeRevoker{active: 1}
		service.deps.Revoker = revoker
		conn := store.connections[30]
		stored, _ := json.Marshal(SSHConfig{Enabled: true, Host: "bastion", User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true})
		conn.SSHConfig = stored
		conn.Driver = "postgres"
		conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
		store.connections[30] = conn
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
		next := &SSHConfig{Enabled: true, Host: "evil", User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true}
		sshPassword := "ssh"
		_, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: next, Force: true, Secrets: map[credentials.SecretName]*string{credentials.SecretSSHPassword: &sshPassword}}))
		if !errors.Is(err, ErrValidation) {
			t.Fatalf("Update error = %v, want ErrValidation for kept password", err)
		}
		_, err = service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: next, Force: true, Secrets: map[credentials.SecretName]*string{credentials.SecretSSHPassword: &sshPassword, credentials.SecretPassword: nil}}))
		if err != nil {
			t.Fatalf("Update: %v", err)
		}
		if revoker.revoked != 1 || store.cacheDeletes != 1 {
			t.Fatalf("ssh change side effects: revoked=%d cache_deletes=%d", revoker.revoked, store.cacheDeletes)
		}
	})
}

// usePostgresConnection gives connection 30 of the fixture real PostgreSQL
// parameters.
func usePostgresConnection(store *fakeStore, tls *TLSConfig, ssh *SSHConfig) {
	conn := store.connections[30]
	conn.Driver = "postgres"
	conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
	if tls != nil {
		conn.TLSConfig, _ = json.Marshal(tls)
	}
	if ssh != nil {
		conn.SSHConfig, _ = json.Marshal(ssh)
	}
	store.connections[30] = conn
}

func TestUpdateSecretReentryIsScopedBySecretTarget(t *testing.T) {
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
	stored := credentials.SecretState{Set: true, Source: credentials.SourceStored}

	t.Run("ssh host change requires database password", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		setPermissions(service, access.PermConnUpdate)
		ssh := &SSHConfig{Enabled: true, Host: "bastion-a", Port: 22, User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true}
		usePostgresConnection(store, nil, ssh)
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretPassword] = stored
		provider.states[credentials.SecretSSHPassword] = stored
		provider.values[credentials.SecretSSHPassword] = "old-ssh"
		newSSH := "new-ssh"
		next := *ssh
		next.Host = "bastion-b"
		_, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: &next, Secrets: map[credentials.SecretName]*string{credentials.SecretSSHPassword: &newSSH}}))
		var validation *ValidationError
		if !errors.As(err, &validation) || validation.Fields["secrets.password"] == "" {
			t.Fatalf("Update error = %v, want database password field error", err)
		}
	})

	t.Run("database host change requires password", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		setPermissions(service, access.PermConnUpdate)
		usePostgresConnection(store, nil, nil)
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretPassword] = stored
		_, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Params: engine.Params{"host": "other", "port": "5432", "username": "user"}}))
		var validation *ValidationError
		if !errors.As(err, &validation) || validation.Fields["secrets.password"] == "" {
			t.Fatalf("Update error = %v, want database password field error", err)
		}
	})

	t.Run("ssh host change requires ssh secret", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		setPermissions(service, access.PermConnUpdate)
		ssh := &SSHConfig{Enabled: true, Host: "bastion-a", Port: 22, User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true}
		usePostgresConnection(store, nil, ssh)
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretSSHPassword] = stored
		provider.values[credentials.SecretSSHPassword] = "old-ssh"
		next := *ssh
		next.Host = "bastion-b"
		_, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: &next}))
		var validation *ValidationError
		if !errors.As(err, &validation) || validation.Fields["secrets.ssh_password"] == "" {
			t.Fatalf("Update error = %v, want ssh password field error", err)
		}
	})
}

func TestUpdateDisablingTunnelNeedsNoSecretReentry(t *testing.T) {
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
	stored := credentials.SecretState{Set: true, Source: credentials.SourceStored}

	t.Run("clear ssh secret while disabling tunnel", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		setPermissions(service, access.PermConnUpdate)
		ssh := &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true}
		usePostgresConnection(store, nil, ssh)
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretSSHPassword] = stored
		provider.values[credentials.SecretSSHPassword] = "old-ssh"
		next := *ssh
		next.Enabled = false
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: &next, Secrets: map[credentials.SecretName]*string{credentials.SecretSSHPassword: nil}})); err != nil {
			t.Fatalf("Update: %v", err)
		}
		if provider.states[credentials.SecretSSHPassword].Set || provider.clearCalls[credentials.SecretSSHPassword] != 1 {
			t.Fatalf("ssh password was not cleared: state=%+v clears=%d", provider.states[credentials.SecretSSHPassword], provider.clearCalls[credentials.SecretSSHPassword])
		}
	})

	t.Run("disabling tunnel keeps database password", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		ssh := &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true}
		usePostgresConnection(store, nil, ssh)
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretPassword] = stored
		provider.values[credentials.SecretPassword] = "db-password"
		provider.states[credentials.SecretSSHPassword] = stored
		provider.values[credentials.SecretSSHPassword] = "ssh-password"
		next := *ssh
		next.Enabled = false
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: &next})); err != nil {
			t.Fatalf("Update: %v", err)
		}
		if !provider.states[credentials.SecretPassword].Set {
			t.Fatal("database password was cleared")
		}
	})
}

func TestUpdateTLSSecretReentryIsScopedBySecretTarget(t *testing.T) {
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
	stored := credentials.SecretState{Set: true, Source: credentials.SourceStored}

	t.Run("tls downgrade keeps database password", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		usePostgresConnection(store, &TLSConfig{Mode: "verify-full"}, nil)
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretPassword] = stored
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{TLSConfig: &TLSConfig{Mode: "disable"}})); err != nil {
			t.Fatalf("Update: %v", err)
		}
		var saved TLSConfig
		if err := json.Unmarshal(store.connections[30].TLSConfig, &saved); err != nil || saved.Mode != "disable" {
			t.Fatalf("saved TLS config = %+v, %v", saved, err)
		}
		if !provider.states[credentials.SecretPassword].Set {
			t.Fatal("database password state was cleared")
		}
	})

	t.Run("ca change keeps database password", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		usePostgresConnection(store, &TLSConfig{Mode: "verify-ca", CAPEM: "old-ca"}, nil)
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretPassword] = stored
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{TLSConfig: &TLSConfig{Mode: "verify-ca", CAPEM: "new-ca"}})); err != nil {
			t.Fatalf("Update: %v", err)
		}
		var saved TLSConfig
		if err := json.Unmarshal(store.connections[30].TLSConfig, &saved); err != nil || saved.Mode != "verify-ca" || saved.CAPEM != "new-ca" {
			t.Fatalf("saved TLS config = %+v, %v", saved, err)
		}
		if !provider.states[credentials.SecretPassword].Set {
			t.Fatal("database password state was cleared")
		}
	})

	t.Run("tls server name change requires client key", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		setPermissions(service, access.PermConnUpdate)
		usePostgresConnection(store, &TLSConfig{Mode: "verify-full", ServerName: "db-a", ClientCertPEM: "cert"}, nil)
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretTLSClientKey] = stored
		provider.values[credentials.SecretTLSClientKey] = "key"
		_, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{TLSConfig: &TLSConfig{Mode: "verify-full", ServerName: "db-b", ClientCertPEM: "cert"}}))
		var validation *ValidationError
		if !errors.As(err, &validation) || validation.Fields["secrets.tls_client_key"] == "" {
			t.Fatalf("Update error = %v, want tls client key field error", err)
		}
	})
}

func TestUpdateAnyTargetChangeRequiresEveryStoredSecretForNonRevealer(t *testing.T) {
	baseParams := engine.Params{"host": "db", "port": "5432", "username": "user", "database": "app"}
	baseSSH := SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", Fingerprint: "SHA256:old"}
	tests := []struct {
		name       string
		currentTLS *TLSConfig
		nextTLS    *TLSConfig
		currentSSH *SSHConfig
		nextSSH    *SSHConfig
		nextParams engine.Params
	}{
		{name: "tls mode", currentTLS: &TLSConfig{Mode: "verify-full"}, nextTLS: &TLSConfig{Mode: "disable"}},
		{name: "tls ca", currentTLS: &TLSConfig{Mode: "verify-ca", CAPEM: "old-ca"}, nextTLS: &TLSConfig{Mode: "verify-ca", CAPEM: "new-ca"}},
		{name: "tls server name", currentTLS: &TLSConfig{Mode: "verify-full", ServerName: "db-a"}, nextTLS: &TLSConfig{Mode: "verify-full", ServerName: "db-b"}},
		{name: "tls client certificate", currentTLS: &TLSConfig{Mode: "verify-full", ClientCertPEM: "old-cert"}, nextTLS: &TLSConfig{Mode: "verify-full", ClientCertPEM: "new-cert"}},
		{name: "database port", nextParams: engine.Params{"host": "db", "port": "5433", "username": "user", "database": "app"}},
		{name: "ssh known hosts", currentSSH: &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", KnownHostsEntry: "old", InsecureSkipHostKey: true}, nextSSH: &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", KnownHostsEntry: "new", InsecureSkipHostKey: true}},
		{name: "ssh fingerprint", currentSSH: &baseSSH, nextSSH: &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", Fingerprint: "SHA256:new"}},
		{name: "ssh insecure skip host key", currentSSH: &baseSSH, nextSSH: &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", Fingerprint: "SHA256:old", InsecureSkipHostKey: true}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, store, provider, principal := catalogFixture()
			conn := store.connections[30]
			conn.Driver = "postgres"
			conn.Params, _ = json.Marshal(baseParams)
			if tc.currentTLS != nil {
				conn.TLSConfig, _ = json.Marshal(tc.currentTLS)
			}
			if tc.currentSSH != nil {
				conn.SSHConfig, _ = json.Marshal(tc.currentSSH)
			}
			store.connections[30] = conn
			service.deps.SpecLookup = engine.ConnectionSpecFor
			setPermissions(service, access.PermConnUpdate)
			for name, value := range map[credentials.SecretName]string{
				credentials.SecretPassword:    "db-password",
				credentials.SecretSSHPassword: "ssh-password",
			} {
				provider.states[name] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
				provider.values[name] = value
			}
			input := UpdateInput{TLSConfig: tc.nextTLS, SSHConfig: tc.nextSSH}
			if tc.nextParams != nil {
				input.Params = tc.nextParams
			}
			_, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, input))
			var validation *ValidationError
			if !errors.As(err, &validation) || validation.Fields["secrets.password"] == "" {
				t.Fatalf("Update error = %v, want database password re-entry", err)
			}
			if provider.revealCalls != 0 {
				t.Fatalf("rejected update revealed %d secrets", provider.revealCalls)
			}
		})
	}
}

func TestUpdateTargetChangesKeepStoredSecretsForRevealingUser(t *testing.T) {
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
	stored := credentials.SecretState{Set: true, Source: credentials.SourceStored}

	t.Run("database host", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		provider.states[credentials.SecretPassword] = stored
		provider.values[credentials.SecretPassword] = "db-password"
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{Params: engine.Params{"host": "corrected"}})); err != nil {
			t.Fatalf("Update: %v", err)
		}
		if string(store.connections[30].Params) != `{"host":"corrected"}` || provider.values[credentials.SecretPassword] != "db-password" || provider.revealCalls != 0 {
			t.Fatalf("params=%s password state=%+v reveals=%d", store.connections[30].Params, provider.states[credentials.SecretPassword], provider.revealCalls)
		}
	})

	t.Run("tls server name", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		conn := store.connections[30]
		conn.Driver = "postgres"
		conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
		conn.TLSConfig = json.RawMessage(`{"mode":"verify-full","server_name":"db-a","client_cert_pem":"cert"}`)
		store.connections[30] = conn
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretTLSClientKey] = stored
		provider.values[credentials.SecretTLSClientKey] = "client-key"
		next := &TLSConfig{Mode: "verify-full", ServerName: "db-b", ClientCertPEM: "cert"}
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{TLSConfig: next})); err != nil {
			t.Fatalf("Update: %v", err)
		}
		var saved TLSConfig
		if err := json.Unmarshal(store.connections[30].TLSConfig, &saved); err != nil || saved.ServerName != "db-b" {
			t.Fatalf("saved TLS config = %+v, %v", saved, err)
		}
		if !provider.states[credentials.SecretTLSClientKey].Set || provider.values[credentials.SecretTLSClientKey] != "client-key" {
			t.Fatal("TLS client key was not preserved")
		}
	})
}

func TestUpdateSSHChangesKeepStoredSecretsForRevealingUser(t *testing.T) {
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
	stored := credentials.SecretState{Set: true, Source: credentials.SourceStored}

	t.Run("ssh repoint", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		conn := store.connections[30]
		conn.Driver = "postgres"
		conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
		conn.SSHConfig = json.RawMessage(`{"enabled":true,"host":"bastion-a","port":22,"user":"deploy","auth_method":"password","insecure_skip_host_key":true}`)
		store.connections[30] = conn
		service.deps.SpecLookup = engine.ConnectionSpecFor
		for name, value := range map[credentials.SecretName]string{
			credentials.SecretPassword:    "db-password",
			credentials.SecretSSHPassword: "ssh-password",
		} {
			provider.states[name] = stored
			provider.values[name] = value
		}
		next := &SSHConfig{Enabled: true, Host: "bastion-b", Port: 22, User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true}
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: next})); err != nil {
			t.Fatalf("Update: %v", err)
		}
		var saved SSHConfig
		if err := json.Unmarshal(store.connections[30].SSHConfig, &saved); err != nil || saved.Host != "bastion-b" {
			t.Fatalf("saved SSH config = %+v, %v", saved, err)
		}
		for name, value := range map[credentials.SecretName]string{
			credentials.SecretPassword:    "db-password",
			credentials.SecretSSHPassword: "ssh-password",
		} {
			if !provider.states[name].Set || provider.values[name] != value || len(provider.setCalls[name]) != 0 || provider.clearCalls[name] != 0 {
				t.Fatalf("%s was changed: state=%+v sets=%v clears=%d", name, provider.states[name], provider.setCalls[name], provider.clearCalls[name])
			}
		}
	})

	t.Run("ssh host key", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		conn := store.connections[30]
		conn.Driver = "postgres"
		conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
		conn.SSHConfig = json.RawMessage(`{"enabled":true,"host":"bastion","port":22,"user":"deploy","auth_method":"password","fingerprint":"SHA256:old"}`)
		store.connections[30] = conn
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretSSHPassword] = stored
		provider.values[credentials.SecretSSHPassword] = "ssh-password"
		next := &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", Fingerprint: "SHA256:new"}
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: next})); err != nil {
			t.Fatalf("Update: %v", err)
		}
		if !provider.states[credentials.SecretSSHPassword].Set || provider.values[credentials.SecretSSHPassword] != "ssh-password" {
			t.Fatal("SSH password was not preserved")
		}
	})
}

func TestUpdateTargetChangesRejectUsersWhoCannotReveal(t *testing.T) {
	type targetCase struct {
		name      string
		configure func(*fakeStore, *fakeCredentials, *Service)
		input     UpdateInput
		field     string
	}
	stored := credentials.SecretState{Set: true, Source: credentials.SourceStored}
	cases := []targetCase{
		{
			name: "database host",
			configure: func(_ *fakeStore, provider *fakeCredentials, _ *Service) {
				provider.states[credentials.SecretPassword] = stored
				provider.values[credentials.SecretPassword] = "db-password"
			},
			input: UpdateInput{Params: engine.Params{"host": "other"}}, field: "secrets.password",
		},
		{
			name: "ssh repoint",
			configure: func(store *fakeStore, provider *fakeCredentials, service *Service) {
				conn := store.connections[30]
				conn.Driver = "postgres"
				conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
				conn.SSHConfig = json.RawMessage(`{"enabled":true,"host":"bastion-a","port":22,"user":"deploy","auth_method":"password","insecure_skip_host_key":true}`)
				store.connections[30] = conn
				service.deps.SpecLookup = engine.ConnectionSpecFor
				provider.states[credentials.SecretSSHPassword] = stored
				provider.values[credentials.SecretSSHPassword] = "ssh-password"
			},
			input: UpdateInput{SSHConfig: &SSHConfig{Enabled: true, Host: "bastion-b", Port: 22, User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true}}, field: "secrets.ssh_password",
		},
		{
			name: "tls server name",
			configure: func(store *fakeStore, provider *fakeCredentials, service *Service) {
				conn := store.connections[30]
				conn.Driver = "postgres"
				conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
				conn.TLSConfig = json.RawMessage(`{"mode":"verify-full","server_name":"db-a","client_cert_pem":"cert"}`)
				store.connections[30] = conn
				service.deps.SpecLookup = engine.ConnectionSpecFor
				provider.states[credentials.SecretTLSClientKey] = stored
				provider.values[credentials.SecretTLSClientKey] = "client-key"
			},
			input: UpdateInput{TLSConfig: &TLSConfig{Mode: "verify-full", ServerName: "db-b", ClientCertPEM: "cert"}}, field: "secrets.tls_client_key",
		},
	}
	for _, gate := range []struct {
		name  string
		apply func(*Service)
	}{
		{name: "permission missing", apply: func(service *Service) {
			setPermissions(service, access.PermConnUpdate)
		}},
		{name: "organization policy denied", apply: func(service *Service) {
			service.deps.RevealPolicy = fakeRevealPolicy{allowed: false}
		}},
	} {
		for _, tc := range cases {
			t.Run(gate.name+"/"+tc.name, func(t *testing.T) {
				service, store, provider, principal := catalogFixture()
				tc.configure(store, provider, service)
				gate.apply(service)
				_, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, tc.input))
				var validation *ValidationError
				if !errors.As(err, &validation) || validation.Fields[tc.field] == "" {
					t.Fatalf("Update error = %v, want field error on %s", err, tc.field)
				}
				if provider.revealCalls != 0 {
					t.Fatalf("denied update revealed %d secrets", provider.revealCalls)
				}
			})
		}
	}
}

func TestUpdateEnablingTunnelAppliesRevealGateToDatabaseAndSSHSecrets(t *testing.T) {
	fixture := func() (*Service, *fakeStore, *fakeCredentials, access.Principal) {
		service, store, provider, principal := catalogFixture()
		conn := store.connections[30]
		conn.Driver = "postgres"
		conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
		store.connections[30] = conn
		service.deps.SpecLookup = engine.ConnectionSpecFor
		for name, value := range map[credentials.SecretName]string{credentials.SecretPassword: "db-password", credentials.SecretSSHPassword: "ssh-password"} {
			provider.states[name] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
			provider.values[name] = value
		}
		return service, store, provider, principal
	}
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
	next := &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true}

	t.Run("revealing user", func(t *testing.T) {
		service, store, provider, principal := fixture()
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: next})); err != nil {
			t.Fatalf("Update: %v", err)
		}
		if !provider.states[credentials.SecretPassword].Set || !provider.states[credentials.SecretSSHPassword].Set {
			t.Fatal("stored secrets were not preserved")
		}
		var saved SSHConfig
		if err := json.Unmarshal(store.connections[30].SSHConfig, &saved); err != nil || !saved.Enabled {
			t.Fatalf("saved SSH config = %+v, %v", saved, err)
		}
	})

	t.Run("non-revealing user must re-enter both", func(t *testing.T) {
		service, _, _, principal := fixture()
		setPermissions(service, access.PermConnUpdate)
		_, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: next}))
		var validation *ValidationError
		if !errors.As(err, &validation) || validation.Fields["secrets.password"] == "" {
			t.Fatalf("Update error = %v, want database password error", err)
		}

		service, _, provider, principal := fixture()
		setPermissions(service, access.PermConnUpdate)
		reentered := "new-db-password"
		_, err = service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: next, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &reentered}}))
		if !errors.As(err, &validation) || validation.Fields["secrets.ssh_password"] == "" {
			t.Fatalf("Update error = %v, want SSH password error", err)
		}
		if provider.revealCalls != 0 || len(provider.setCalls[credentials.SecretPassword]) != 0 {
			t.Fatal("rejected update read or wrote a secret")
		}
	})
}

func TestUpdateRejectsEmptySecretAsTargetGateBypass(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	setPermissions(service, access.PermConnUpdate)
	provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	provider.values[credentials.SecretPassword] = "stored-password"
	empty := ""
	_, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{
		Params: engine.Params{"host": "other"}, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &empty},
	}))
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Fields["secrets.password"] == "" {
		t.Fatalf("Update error = %v, want empty-secret validation error", err)
	}
	if string(store.connections[30].Params) != `{"host":"old"}` || provider.values[credentials.SecretPassword] != "stored-password" || len(provider.setCalls[credentials.SecretPassword]) != 0 || provider.revealCalls != 0 {
		t.Fatalf("rejected bypass changed or revealed state: params=%s state=%+v sets=%v reveals=%d", store.connections[30].Params, provider.states[credentials.SecretPassword], provider.setCalls[credentials.SecretPassword], provider.revealCalls)
	}
	if strings.Contains(err.Error(), "stored-password") {
		t.Fatal("validation error leaked the stored secret")
	}
}

func TestUpdateDesktopStyleAlwaysAllowPolicyKeepsStoredSecret(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	policy := &countingRevealPolicy{}
	service.deps.RevealPolicy = policy
	provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
	provider.values[credentials.SecretPassword] = "stored-password"
	if _, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Params: engine.Params{"host": "corrected"}})); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if policy.calls != 1 || provider.values[credentials.SecretPassword] != "stored-password" || string(store.connections[30].Params) != `{"host":"corrected"}` {
		t.Fatalf("policy calls=%d params=%s secret=%+v", policy.calls, store.connections[30].Params, provider.states[credentials.SecretPassword])
	}
}

func TestStoredSSHDefaultsAreCanonicalForUpdateAndTest(t *testing.T) {
	fixture := func() (*Service, *fakeCredentials, access.Principal) {
		service, store, provider, principal := catalogFixture()
		conn := store.connections[30]
		conn.Driver = "postgres"
		conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
		conn.SSHConfig = json.RawMessage(`{"enabled":true,"host":"bastion","port":0,"user":"deploy","auth_method":"","insecure_skip_host_key":true}`)
		store.connections[30] = conn
		service.deps.SpecLookup = engine.ConnectionSpecFor
		for _, name := range []credentials.SecretName{credentials.SecretPassword, credentials.SecretSSHPassword} {
			provider.states[name] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
			provider.values[name] = string(name) + "-value"
		}
		return service, provider, principal
	}
	normalized := &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", InsecureSkipHostKey: true}

	t.Run("update", func(t *testing.T) {
		service, _, principal := fixture()
		ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
		if _, err := service.Update(context.Background(), principal, updateInputFor(ref, UpdateInput{SSHConfig: normalized})); err != nil {
			t.Fatalf("Update: %v", err)
		}
	})

	t.Run("test", func(t *testing.T) {
		service, provider, principal := fixture()
		prober := &captureProber{}
		service.deps.Prober = prober
		result, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "postgres", Params: engine.Params{"host": "db", "port": "5432", "username": "user"}, SSHConfig: normalized})
		if err != nil || !result.OK || !prober.probed || provider.revealCalls != 2 {
			t.Fatalf("Test = %+v, %v reveals=%d", result, err, provider.revealCalls)
		}
	})
}

func TestTestConnectionIDSecretReuseIsScopedByTarget(t *testing.T) {
	stored := credentials.SecretState{Set: true, Source: credentials.SourceStored}

	t.Run("tls downgrade audits database password reuse", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		recorder := &auditRecorder{}
		service.deps.Audit = recorder
		conn := store.connections[30]
		conn.Driver = "postgres"
		conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
		conn.TLSConfig = json.RawMessage(`{"mode":"verify-full"}`)
		store.connections[30] = conn
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretPassword] = stored
		provider.values[credentials.SecretPassword] = "db-password"
		prober := &captureProber{}
		service.deps.Prober = prober
		result, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "postgres", Params: engine.Params{"host": "db", "port": "5432", "username": "user"}, TLSConfig: &TLSConfig{Mode: "disable"}})
		if err != nil || !result.OK || !prober.probed || provider.revealCalls != 1 || len(recorder.events) != 1 || recorder.events[0].Metadata["secret_name"] != "password" || recorder.events[0].Metadata["via"] != "test" {
			t.Fatalf("Test = %+v, %v reveals=%d events=%+v", result, err, provider.revealCalls, recorder.events)
		}
	})

	t.Run("tls server name change does not reuse client key", func(t *testing.T) {
		service, store, provider, principal := catalogFixture()
		setPermissions(service, access.PermConnCreate, access.PermConnRead)
		conn := store.connections[30]
		conn.Driver = "postgres"
		conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
		conn.TLSConfig = json.RawMessage(`{"mode":"verify-full","server_name":"db-a","client_cert_pem":"cert"}`)
		store.connections[30] = conn
		service.deps.SpecLookup = engine.ConnectionSpecFor
		provider.states[credentials.SecretTLSClientKey] = stored
		provider.values[credentials.SecretTLSClientKey] = "client-key"
		service.deps.Prober = &captureProber{}
		_, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "postgres", Params: engine.Params{"host": "db", "port": "5432", "username": "user"}, TLSConfig: &TLSConfig{Mode: "verify-full", ServerName: "db-b", ClientCertPEM: "cert"}})
		var validation *ValidationError
		if !errors.As(err, &validation) || validation.Fields["secrets.tls_client_key"] == "" || provider.revealCalls != 0 {
			t.Fatalf("Test error = %v reveals=%d", err, provider.revealCalls)
		}
	})
}

func TestTestConnectionIDAnyTargetChangeRejectsStoredSecretsForNonRevealer(t *testing.T) {
	baseParams := engine.Params{"host": "db", "port": "5432", "username": "user", "database": "app"}
	baseSSH := SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", Fingerprint: "SHA256:old"}
	tests := []struct {
		name       string
		currentTLS *TLSConfig
		nextTLS    *TLSConfig
		currentSSH *SSHConfig
		nextSSH    *SSHConfig
		nextParams engine.Params
	}{
		{name: "tls mode", currentTLS: &TLSConfig{Mode: "verify-full"}, nextTLS: &TLSConfig{Mode: "disable"}},
		{name: "tls ca", currentTLS: &TLSConfig{Mode: "verify-ca", CAPEM: "old-ca"}, nextTLS: &TLSConfig{Mode: "verify-ca", CAPEM: "new-ca"}},
		{name: "tls server name", currentTLS: &TLSConfig{Mode: "verify-full", ServerName: "db-a"}, nextTLS: &TLSConfig{Mode: "verify-full", ServerName: "db-b"}},
		{name: "database port", nextParams: engine.Params{"host": "db", "port": "5433", "username": "user", "database": "app"}},
		{name: "ssh known hosts", currentSSH: &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", KnownHostsEntry: "old", InsecureSkipHostKey: true}, nextSSH: &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", KnownHostsEntry: "new", InsecureSkipHostKey: true}},
		{name: "ssh fingerprint", currentSSH: &baseSSH, nextSSH: &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", Fingerprint: "SHA256:new"}},
		{name: "ssh insecure skip host key", currentSSH: &baseSSH, nextSSH: &SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", AuthMethod: "password", Fingerprint: "SHA256:old", InsecureSkipHostKey: true}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, store, provider, principal := catalogFixture()
			recorder := &auditRecorder{}
			service.deps.Audit = recorder
			setPermissions(service, access.PermConnCreate, access.PermConnRead)
			conn := store.connections[30]
			conn.Driver = "postgres"
			conn.Params, _ = json.Marshal(baseParams)
			if tc.currentTLS != nil {
				conn.TLSConfig, _ = json.Marshal(tc.currentTLS)
			}
			if tc.currentSSH != nil {
				conn.SSHConfig, _ = json.Marshal(tc.currentSSH)
			}
			store.connections[30] = conn
			service.deps.SpecLookup = engine.ConnectionSpecFor
			provider.states[credentials.SecretPassword] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
			provider.values[credentials.SecretPassword] = "db-password"
			prober := &captureProber{}
			service.deps.Prober = prober
			params := baseParams
			if tc.nextParams != nil {
				params = tc.nextParams
			}
			_, err := service.Test(context.Background(), principal, TestInput{OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "postgres", Params: params, TLSConfig: tc.nextTLS, SSHConfig: tc.nextSSH})
			var validation *ValidationError
			if !errors.As(err, &validation) || validation.Fields["secrets.password"] == "" {
				t.Fatalf("Test error = %v, want database password re-entry", err)
			}
			if provider.revealCalls != 0 || len(recorder.events) != 0 || prober.probed {
				t.Fatalf("rejected test side effects: reveals=%d audits=%d probed=%v", provider.revealCalls, len(recorder.events), prober.probed)
			}
		})
	}
}

func TestTestConnectionIDChangedTargetAuditsEveryStoredSecretUsed(t *testing.T) {
	service, store, provider, principal := catalogFixture()
	recorder := &auditRecorder{}
	service.deps.Audit = recorder
	conn := store.connections[30]
	conn.Driver = "postgres"
	conn.Params = json.RawMessage(`{"host":"db","port":"5432","username":"user"}`)
	conn.TLSConfig = json.RawMessage(`{"mode":"verify-ca","ca_pem":"old-ca","client_cert_pem":"cert"}`)
	store.connections[30] = conn
	service.deps.SpecLookup = engine.ConnectionSpecFor
	for name, value := range map[credentials.SecretName]string{
		credentials.SecretPassword:     "db-password",
		credentials.SecretTLSClientKey: "client-key",
	} {
		provider.states[name] = credentials.SecretState{Set: true, Source: credentials.SourceStored}
		provider.values[name] = value
	}
	prober := &captureProber{}
	service.deps.Prober = prober

	result, err := service.Test(context.Background(), principal, TestInput{
		OrgID: 1, WorkspaceID: 10, ConnectionID: connIDPtr(30), Driver: "postgres",
		Params:    engine.Params{"host": "db", "port": "5432", "username": "user"},
		TLSConfig: &TLSConfig{Mode: "verify-ca", CAPEM: "new-ca", ClientCertPEM: "cert"},
	})
	if err != nil || !result.OK || !prober.probed || provider.revealCalls != 2 || len(recorder.events) != 2 {
		t.Fatalf("Test = %+v, %v reveals=%d events=%+v", result, err, provider.revealCalls, recorder.events)
	}
	wantNames := map[string]bool{"password": true, "tls_client_key": true}
	for _, event := range recorder.events {
		if !wantNames[event.Metadata["secret_name"]] || event.Metadata["via"] != "test" {
			t.Fatalf("audit event = %+v", event)
		}
		delete(wantNames, event.Metadata["secret_name"])
	}
	if len(wantNames) != 0 {
		t.Fatalf("missing audit events for %v", wantNames)
	}
}

func TestUpdateSecretOnlyTunnelAndTLSChangesRequireForce(t *testing.T) {
	ref := ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}
	for _, name := range []credentials.SecretName{credentials.SecretSSHPassword, credentials.SecretSSHPrivateKey, credentials.SecretSSHPassphrase, credentials.SecretTLSClientKey} {
		t.Run(string(name), func(t *testing.T) {
			service, store, _, principal := catalogFixture()
			revoker := &fakeRevoker{active: 1}
			schema := &fakeSchemaCache{}
			service.deps.Revoker, service.deps.Schema = revoker, schema
			value := "rotated"
			in := UpdateInput{Secrets: map[credentials.SecretName]*string{name: &value}}
			if _, err := service.Update(context.Background(), principal, updateInputFor(ref, in)); !errors.Is(err, ErrActiveSessions) {
				t.Fatalf("Update error = %v, want ErrActiveSessions", err)
			}
			if revoker.revoked != 0 || store.cacheDeletes != 0 || len(schema.purged) != 0 {
				t.Fatalf("denied update side effects: revoked=%d cache_deletes=%d purged=%v", revoker.revoked, store.cacheDeletes, schema.purged)
			}
			in.Force = true
			result, err := service.Update(context.Background(), principal, updateInputFor(ref, in))
			if err != nil {
				t.Fatalf("forced Update: %v", err)
			}
			if revoker.revoked != 1 || result.Revocation.Revoked != 1 || result.Revocation.Pending {
				t.Fatalf("forced update: revoked=%d status=%+v", revoker.revoked, result.Revocation)
			}
		})
	}
}

func TestUpdateWithoutDatabaseSessionsSkipsForceForSecretOnlyChange(t *testing.T) {
	service, _, _, principal := catalogFixture()
	revoker := &fakeRevoker{}
	service.deps.Revoker = revoker
	value := "rotated"
	result, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Secrets: map[credentials.SecretName]*string{credentials.SecretSSHPassword: &value}}))
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if revoker.revoked != 0 || result.Revocation.Pending {
		t.Fatalf("revoked=%d status=%+v", revoker.revoked, result.Revocation)
	}
}

func TestUpdateTargetChangePurgesSchemaAfterCommit(t *testing.T) {
	service, store, _, principal := catalogFixture()
	schema := &fakeSchemaCache{}
	service.deps.Schema = schema
	if _, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Params: engine.Params{"host": "new"}})); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if store.cacheDeletes != 1 || len(schema.purged) != 1 || schema.purged[0] != 30 {
		t.Fatalf("cache_deletes=%d purged=%v", store.cacheDeletes, schema.purged)
	}
}

func TestUpdateRenameLeavesSchemaCached(t *testing.T) {
	service, store, _, principal := catalogFixture()
	schema := &fakeSchemaCache{}
	service.deps.Schema = schema
	name := "renamed"
	if _, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Name: &name})); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if store.cacheDeletes != 0 || len(schema.purged) != 0 {
		t.Fatalf("cache_deletes=%d purged=%v", store.cacheDeletes, schema.purged)
	}
}

func TestUpdateFailureLeavesSchemaAndDatabaseSessions(t *testing.T) {
	newPassword := "new-password"
	input := UpdateInput{Params: engine.Params{"host": "new"}, Force: true, Secrets: map[credentials.SecretName]*string{credentials.SecretPassword: &newPassword}}
	for label, mutate := range map[string]func(*fakeStore, *fakeCredentials){
		"structured columns": func(s *fakeStore, _ *fakeCredentials) { s.structuredErr = errors.New("boom") },
		"secret write": func(_ *fakeStore, c *fakeCredentials) {
			c.setErr = map[credentials.SecretName]error{credentials.SecretPassword: errors.New("boom")}
		},
	} {
		t.Run(label, func(t *testing.T) {
			service, store, provider, principal := catalogFixture()
			revoker := &fakeRevoker{active: 1}
			schema := &fakeSchemaCache{}
			service.deps.Revoker, service.deps.Schema = revoker, schema
			mutate(store, provider)
			if _, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, input)); err == nil {
				t.Fatal("Update succeeded")
			}
			if store.cacheDeletes != 0 || len(schema.purged) != 0 || revoker.revoked != 0 {
				t.Fatalf("failed update side effects: cache_deletes=%d purged=%v revoked=%d", store.cacheDeletes, schema.purged, revoker.revoked)
			}
		})
	}
}

func TestUpdateReportsPendingRevocation(t *testing.T) {
	service, _, _, principal := catalogFixture()
	service.deps.Revoker = &fakeRevoker{active: 1, connectionErr: errors.New("runtime unavailable")}
	result, err := service.Update(context.Background(), principal, updateInputFor(ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}, UpdateInput{Params: engine.Params{"host": "new"}, Force: true}))
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if !result.Revocation.Pending {
		t.Fatalf("status = %+v, want pending", result.Revocation)
	}
}

func TestDeleteRevokesDatabaseSessionsAndPurgesSchema(t *testing.T) {
	service, store, _, principal := catalogFixture()
	revoker := &fakeRevoker{active: 2}
	schema := &fakeSchemaCache{}
	service.deps.Revoker, service.deps.Schema = revoker, schema
	status, err := service.Delete(context.Background(), principal, ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30})
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := store.connections[30]; ok {
		t.Fatal("connection was not deleted")
	}
	if len(revoker.revokedIDs) != 1 || revoker.revokedIDs[0] != "30" || status.Revoked != 2 || status.Pending {
		t.Fatalf("revoked=%v status=%+v", revoker.revokedIDs, status)
	}
	if len(schema.purged) != 1 || schema.purged[0] != 30 {
		t.Fatalf("purged = %v", schema.purged)
	}
}

func TestDeleteReportsPendingRevocation(t *testing.T) {
	for label, revoker := range map[string]*fakeRevoker{
		"queued": {pending: true},
		"failed": {connectionErr: errors.New("runtime unavailable")},
	} {
		t.Run(label, func(t *testing.T) {
			service, store, _, principal := catalogFixture()
			service.deps.Revoker = revoker
			status, err := service.Delete(context.Background(), principal, ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30})
			if err != nil {
				t.Fatalf("Delete: %v", err)
			}
			if !status.Pending {
				t.Fatalf("status = %+v, want pending", status)
			}
			if _, ok := store.connections[30]; ok {
				t.Fatal("connection was not deleted")
			}
		})
	}
}

func TestDeleteDeniedRevokesNothing(t *testing.T) {
	service, store, _, principal := catalogFixture()
	revoker := &fakeRevoker{active: 1}
	service.deps.Revoker = revoker
	setPermissions(service, access.PermConnRead)
	if _, err := service.Delete(context.Background(), principal, ConnRef{OrgID: 1, WorkspaceID: 10, ConnectionID: 30}); err == nil {
		t.Fatal("Delete succeeded without permission")
	}
	if _, ok := store.connections[30]; !ok || revoker.revoked != 0 {
		t.Fatalf("denied delete side effects: revoked=%d", revoker.revoked)
	}
}
