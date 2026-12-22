package services

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/database/databasetest"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/orgs"
	"github.com/sqlwarden/internal/platform/encrypt"
	"github.com/sqlwarden/internal/platform/observability"
	"github.com/sqlwarden/internal/platform/smtp"
	"github.com/sqlwarden/internal/settings"
)

type denyReveal struct{}

func (denyReveal) Allowed(context.Context, credentials.OrgRef, access.Principal) (bool, error) {
	return false, nil
}

type recordingPolicy struct {
	mu    sync.Mutex
	calls []string
}

func (p *recordingPolicy) Can(_ context.Context, _ int64, _ int64, _, _ string, _ int64, permission string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, permission)
	return false
}

func (p *recordingPolicy) EffectivePermissions(context.Context, int64, int64, string, string, int64) ([]string, error) {
	return nil, nil
}

func (*recordingPolicy) Prefetch(context.Context, int64, int64, string, string, []int64) error {
	return nil
}

func newTestDeps(t testing.TB) Deps {
	t.Helper()
	return newTestDepsWith(t, databasetest.NewSQLite(t))
}

func newTestDepsOver(t testing.TB, driver, dsn string) Deps {
	t.Helper()
	db, err := database.New(driver, dsn, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { assert.Close(t, db) })
	if err := db.MigrateUp(); err != nil {
		t.Fatal(err)
	}
	return newTestDepsWith(t, db)
}

func newTestDepsWith(t testing.TB, db *database.DB) Deps {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	enforcer, err := access.New(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	keyring, err := encrypt.NewKeyring("test-encryption-key-32bytes!!!!!")
	if err != nil {
		t.Fatal(err)
	}
	core := credentials.NewEncryptedColumnProvider(db, credentials.NewKeyringSealer(keyring), engine.ConnectionSpecFor)
	runtime := execution.NewLocal(execution.LocalConfig{
		Credentials: core,
		Policy:      settings.NewTargetPolicy(db),
		IdleTimeout: time.Minute,
		Logger:      logger,
	})
	t.Cleanup(runtime.Shutdown)
	return Deps{
		DB:               db,
		Enforcer:         enforcer,
		Policy:           enforcer,
		Runtime:          runtime,
		Logger:           logger,
		Credentials:      core,
		CredentialWriter: core,
		RevealPolicy:     denyReveal{},
		Keyring:          keyring,
	}
}

func TestInfraSettingsAppliersInstallTheMailerServicesSendThrough(t *testing.T) {
	deps := newTestDeps(t)
	ctx := context.Background()
	if err := settings.InitializeInstanceBaseURL(ctx, deps.DB, "https://sqlwarden.example.com"); err != nil {
		t.Fatal(err)
	}
	svc, infra, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	in, err := svc.Settings.Instance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	in.SMTPEnabled = false
	if infra.Mailer.Current() != nil {
		t.Fatal("a mailer was installed before any settings were applied")
	}
	for _, apply := range infra.SettingsAppliers() {
		if err := apply(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	if infra.Mailer.Current() == nil {
		t.Fatal("settings appliers did not install a mailer")
	}
	assert.ErrorIs(t, svc.Mailer.Send("someone@example.com", nil, "error-notification.tmpl"), smtp.ErrDisabled)
}

func TestInfraSettingsAppliersSetLogLevelAndAccessLogs(t *testing.T) {
	deps := newTestDeps(t)
	logger, err := observability.NewLogger("text", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	deps.Logger = logger
	ctx := context.Background()
	if err := settings.InitializeInstanceBaseURL(ctx, deps.DB, "https://sqlwarden.example.com"); err != nil {
		t.Fatal(err)
	}
	svc, infra, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	in, err := svc.Settings.Instance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	in.SMTPEnabled = false
	in.LogLevel = "error"
	in.AccessLogsEnabled = true
	if err := settings.Apply(ctx, in, infra.SettingsAppliers()...); err != nil {
		t.Fatal(err)
	}
	if logger.Enabled(ctx, slog.LevelWarn) {
		t.Fatal("log level applier did not raise the level to error")
	}
	if !infra.AccessLogs.Enabled() {
		t.Fatal("access log applier did not enable access logs")
	}

	in.LogLevel = "verbose"
	in.AccessLogsEnabled = false
	if err := settings.Apply(ctx, in, infra.SettingsAppliers()...); err == nil {
		t.Fatal("an unsupported log level was applied without an error")
	}
	if infra.AccessLogs.Enabled() {
		t.Fatal("a rejected log level stopped the access log applier")
	}
}

func TestBuildRequiresEnforcer(t *testing.T) {
	deps := newTestDeps(t)
	deps.Enforcer = nil
	if _, _, err := Build(deps); err == nil {
		t.Fatal("Build without an enforcer returned no error")
	}
}

func TestBuildRequiresKeyring(t *testing.T) {
	deps := newTestDeps(t)
	deps.Keyring = nil
	if _, _, err := Build(deps); err == nil {
		t.Fatal("Build without a keyring returned no error")
	}
}

func TestBuildProjectsEffectiveSettingsOntoServicePolicies(t *testing.T) {
	deps := newTestDeps(t)
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	instance, _, err := deps.DB.GetInstanceSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	instance.BaseURL = "https://sqlwarden.example.com"
	instance.QueryMaxResultRows = 1000
	instance.ExportsSyncMaxBytes = 4096
	if _, err := deps.DB.UpsertInstanceSettings(ctx, instance); err != nil {
		t.Fatal(err)
	}
	org, err := deps.DB.InsertOrg(ctx, "acme", "Acme")
	if err != nil {
		t.Fatal(err)
	}
	rows, syncBytes := 25, int64(512)
	if _, err := deps.DB.UpsertOrganizationRuntimeSettings(ctx, database.OrganizationRuntimeSettings{
		OrgID: org.ID, QueryMaxResultRows: &rows, ExportsSyncMaxBytes: &syncBytes,
	}); err != nil {
		t.Fatal(err)
	}
	ws := access.Workspace{OwnerType: "org", OwnerID: org.ID}

	queryPolicy, err := queryPolicies{settings: svc.Settings}.ForWorkspace(ctx, ws)
	assert.Nil(t, err)
	assert.Equal(t, queryPolicy.MaxRows, 25)
	assert.Equal(t, queryPolicy.CursorPageSize, instance.QueryCursorPageSize)

	exportPolicy, err := exportPolicies{settings: svc.Settings}.ForWorkspace(ctx, ws)
	assert.Nil(t, err)
	assert.Equal(t, exportPolicy.SyncMaxBytes, int64(512))

	limits, err := probeLimits{settings: svc.Settings}.ForWorkspace(ctx, ws)
	assert.Nil(t, err)
	assert.Equal(t, limits.MaxRows, 25)
	assert.Equal(t, limits.MaxBytes, instance.QueryMaxResultBytes)
}

// Web receives Services, so an unexported field would carry infrastructure
// past the architecture test, which pins only the exported ones.
func TestServicesHoldsNoHiddenDependencies(t *testing.T) {
	for _, field := range reflect.VisibleFields(reflect.TypeFor[Services]()) {
		if !field.IsExported() {
			t.Errorf("Services has the unexported field %s; keep infrastructure on Infra", field.Name)
		}
	}
}

func accountPrincipal(id int64) access.Principal {
	return access.Principal{Subject: access.SubjectRef{Kind: access.SubjectAccount, ID: id}}
}

func TestBuildRequiresDatabase(t *testing.T) {
	deps := newTestDeps(t)
	deps.DB = nil
	if _, _, err := Build(deps); err == nil {
		t.Fatal("Build without a database returned no error")
	}
}

func TestBuildWiresRequirerOverDatabaseDirectory(t *testing.T) {
	deps := newTestDeps(t)
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, err := deps.DB.InsertOrg(ctx, "acme", "Acme")
	if err != nil {
		t.Fatal(err)
	}
	member, err := deps.DB.InsertAccount(ctx, "member@example.com", "Member", nil)
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := deps.DB.InsertAccount(ctx, "outsider@example.com", "Outsider", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.AddOrgMember(ctx, org.ID, member.ID); err != nil {
		t.Fatal(err)
	}

	got, err := svc.Orgs.Get(ctx, accountPrincipal(member.ID), orgs.GetInput{OrgID: org.ID})
	assert.Nil(t, err)
	assert.Equal(t, got.Slug, "acme")

	_, err = svc.Orgs.Get(ctx, accountPrincipal(outsider.ID), orgs.GetInput{OrgID: org.ID})
	assert.ErrorIs(t, err, access.ErrNotFound)
}

func TestBuildPassesPolicyToRequirer(t *testing.T) {
	deps := newTestDeps(t)
	policy := &recordingPolicy{}
	deps.Policy = policy
	svc, _, err := Build(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	org, err := deps.DB.InsertOrg(ctx, "acme", "Acme")
	if err != nil {
		t.Fatal(err)
	}
	account, err := deps.DB.InsertAccount(ctx, "member@example.com", "Member", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.DB.AddOrgMember(ctx, org.ID, account.ID); err != nil {
		t.Fatal(err)
	}
	ws, err := deps.DB.InsertWorkspace(ctx, &org.ID, "org", org.ID, "Engineering", "")
	if err != nil {
		t.Fatal(err)
	}

	_, err = svc.Catalog.UpdateWorkspace(ctx, accountPrincipal(account.ID), catalog.UpdateWorkspaceInput{ScopeOrgID: org.ID, WorkspaceID: ws.ID, Name: "Renamed"})
	assert.ErrorIs(t, err, access.ErrForbidden)
	assert.Equal(t, len(policy.calls), 1)
	assert.Equal(t, policy.calls[0], access.PermWsWrite)
}

type recordingDirectoryStore struct {
	getOrgID                int64
	isOrgMemberArgs         [2]int64
	isEffectiveMemberArgs   [3]int64
	getWorkspaceID          int64
	getConnectionID         int64
	workspaceOrganizationID int64
}

func (s *recordingDirectoryStore) GetOrg(_ context.Context, id int64) (database.Organization, bool, error) {
	s.getOrgID = id
	return database.Organization{ID: 11, Slug: "acme", Name: "Acme"}, true, nil
}

func (s *recordingDirectoryStore) IsOrgMember(_ context.Context, orgID, accountID int64) (bool, error) {
	s.isOrgMemberArgs = [2]int64{orgID, accountID}
	return true, nil
}

func (s *recordingDirectoryStore) IsEffectiveWorkspaceMember(_ context.Context, orgID, workspaceID, accountID int64) (bool, error) {
	s.isEffectiveMemberArgs = [3]int64{orgID, workspaceID, accountID}
	return true, nil
}

func (s *recordingDirectoryStore) GetWorkspace(_ context.Context, id int64) (database.Workspace, bool, error) {
	s.getWorkspaceID = id
	return database.Workspace{
		ID:        22,
		OrgID:     &s.workspaceOrganizationID,
		OwnerType: "org",
		OwnerID:   11,
		Name:      "Engineering",
	}, true, nil
}

func (s *recordingDirectoryStore) GetConnection(_ context.Context, id int64) (database.Connection, bool, error) {
	s.getConnectionID = id
	return database.Connection{
		ID:            33,
		WorkspaceID:   22,
		EnvironmentID: 44,
		Name:          "Primary",
		Driver:        "postgres",
	}, true, nil
}

func TestDirectoryAdapterForwards(t *testing.T) {
	store := &recordingDirectoryStore{workspaceOrganizationID: 11}
	adapter := directoryAdapter{store: store}
	ctx := context.Background()

	org, found, err := adapter.GetOrg(ctx, 101)
	assert.Nil(t, err)
	assert.True(t, found)
	assert.Equal(t, org, access.Org{ID: 11, Slug: "acme", Name: "Acme"})

	member, err := adapter.IsOrgMember(ctx, 102, 103)
	assert.Nil(t, err)
	assert.True(t, member)

	effectiveMember, err := adapter.IsEffectiveWorkspaceMember(ctx, 104, 105, 106)
	assert.Nil(t, err)
	assert.True(t, effectiveMember)

	workspace, found, err := adapter.GetWorkspace(ctx, 107)
	assert.Nil(t, err)
	assert.True(t, found)
	assert.Equal(t, workspace, access.Workspace{
		ID:        22,
		OrgID:     &store.workspaceOrganizationID,
		OwnerType: "org",
		OwnerID:   11,
		Name:      "Engineering",
	})

	connection, found, err := adapter.GetConnection(ctx, 108)
	assert.Nil(t, err)
	assert.True(t, found)
	assert.Equal(t, connection, access.Connection{
		ID:            33,
		WorkspaceID:   22,
		EnvironmentID: 44,
		Name:          "Primary",
		Driver:        "postgres",
	})

	assert.Equal(t, store.getOrgID, int64(101))
	assert.Equal(t, store.isOrgMemberArgs, [2]int64{102, 103})
	assert.Equal(t, store.isEffectiveMemberArgs, [3]int64{104, 105, 106})
	assert.Equal(t, store.getWorkspaceID, int64(107))
	assert.Equal(t, store.getConnectionID, int64(108))
}

func TestDirectoryAdapterRejectsNilStore(t *testing.T) {
	adapter := directoryAdapter{}
	ctx := context.Background()

	_, _, err := adapter.GetOrg(ctx, 1)
	assert.ErrorIs(t, err, errDirectoryStoreNotConfigured)
	_, err = adapter.IsOrgMember(ctx, 1, 2)
	assert.ErrorIs(t, err, errDirectoryStoreNotConfigured)
	_, err = adapter.IsEffectiveWorkspaceMember(ctx, 1, 2, 3)
	assert.ErrorIs(t, err, errDirectoryStoreNotConfigured)
	_, _, err = adapter.GetWorkspace(ctx, 1)
	assert.ErrorIs(t, err, errDirectoryStoreNotConfigured)
	_, _, err = adapter.GetConnection(ctx, 1)
	assert.ErrorIs(t, err, errDirectoryStoreNotConfigured)
}
