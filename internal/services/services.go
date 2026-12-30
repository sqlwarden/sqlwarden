package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/exports"
	"github.com/sqlwarden/internal/files"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/jobs"
	"github.com/sqlwarden/internal/keyrotation"
	"github.com/sqlwarden/internal/orgs"
	"github.com/sqlwarden/internal/platform/invalidate"
	"github.com/sqlwarden/internal/platform/observability"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/rbac"
	"github.com/sqlwarden/internal/revocation"
	"github.com/sqlwarden/internal/schema"
	"github.com/sqlwarden/internal/settings"
)

// Deps are the stores and ports the service graph is built from. The caller
// owns their lifecycle.
type Deps struct {
	Config config.Config
	DB     *database.DB
	// Enforcer seeds builtin roles, writes roles and bindings, and drops cached
	// authorization state after changes.
	Enforcer *access.Enforcer
	// Policy is the edition-composed policy evaluator. It defaults to
	// Enforcer.
	Policy access.PolicyEvaluator
	// Runtime is the execution runtime. Revoker closes database sessions after
	// access changes and defaults to Runtime.
	Runtime execution.Runtime
	Revoker execution.Revoker
	// Audit defaults to audit.Discard and Logger to a discarding logger.
	Audit      audit.Writer
	Logger     *slog.Logger
	FileStores files.StoreResolver
	// Credentials is the edition-composed secret provider, CredentialWriter
	// stores secret changes, and RevealPolicy is the profile's reveal
	// decision.
	Credentials      credentials.Provider
	CredentialWriter credentials.Writer
	RevealPolicy     credentials.RevealPolicy
	// TargetPolicy vets target engines and DSNs. It defaults to the instance
	// settings policy over DB.
	TargetPolicy execution.TargetPolicy
	// Keyring seals and opens instance secrets such as the SMTP password, and
	// re-seals every application-encrypted value during key rotation.
	Keyring credentials.RotationKeyring
	// Invitations is the profile's organization invitation policy. It
	// defaults to orgs.InvitationsDisabled.
	Invitations orgs.InvitationPolicy
	// SignIn is the profile's sign-in strategy. It defaults to
	// identity.SignInUnavailable.
	SignIn identity.SignInStrategy
	// Setup is the profile's first-run setup strategy. It defaults to
	// identity.FormSetup.
	Setup identity.SetupStrategy
	// Invalidator is the process-wide cache-invalidation bus shared with the
	// enforcer. It defaults to a private in-process bus.
	Invalidator invalidate.Invalidator
}

// Services is the half of the service graph handed to transports: service
// types whose methods authorize the caller, plus narrow ports that cannot
// bypass authorization (send mail, build the authentication chain, redact a
// connect failure). It keeps no reference to Deps. Infra is the other half:
// what the composition root needs to run background process kinds and apply
// instance settings. Build returns both; transports never receive Infra.
// internal/architecture pins the exported fields of Services.
type Services struct {
	Settings *settings.Service
	Identity *identity.Service
	Catalog  *catalog.Service
	Orgs     *orgs.Service
	RBAC     *rbac.Service
	Query    *query.Service
	// Files resolves each workspace's effective file revision policy for
	// content writes.
	Files   *files.Service
	Exports *exports.Service
	Jobs    *jobs.Service
	// KeyRotation backs the rotate-keys endpoint and command.
	KeyRotation *keyrotation.Service
	// Mailer sends email through the mailer the current SMTP settings
	// describe.
	Mailer settings.Sender
	// Authentication builds the store-backed parts of the request
	// authentication chain.
	Authentication identity.Authentication
	// ConnectErrors redacts resolved connection secrets from connect
	// failures.
	ConnectErrors catalog.ConnectErrorRedactor
}

// Infra is the infrastructure half of the service graph. See Services.
type Infra struct {
	// Navigator is the schema metadata cache the query service reads through.
	Navigator *schema.Navigator
	JobStore  *jobs.DatabaseStore
	// Mailer is the live mailer behind Services.Mailer. SettingsAppliers
	// swaps it when the SMTP settings change.
	Mailer *settings.LiveMailer
	// AccessLogs reports whether HTTP access logs are written.
	// SettingsAppliers sets it from the instance settings.
	AccessLogs *observability.AccessLogSwitch

	// The settings appliers use db and mailKeys; the job handlers use
	// contents, exports, and revoker.
	db       *database.DB
	mailKeys settings.Decrypter
	contents contentReaper
	exports  exportRunner
	revoker  jobs.SessionRevoker
	logger   *slog.Logger
}

// Build wires the service graph from deps.
func Build(deps Deps) (*Services, *Infra, error) {
	deps, err := deps.withDefaults()
	if err != nil {
		return nil, nil, err
	}
	g := newGraph(deps)
	s := &Services{
		Settings:       g.settings,
		Identity:       g.newIdentity(),
		Catalog:        g.newCatalog(),
		Orgs:           g.newOrgs(),
		RBAC:           g.newRBAC(),
		Query:          g.newQuery(),
		Files:          g.newFiles(),
		Jobs:           jobs.New(jobs.Deps{Store: g.jobStore, Requirer: g.requirer, Logger: deps.Logger}),
		KeyRotation:    g.newKeyRotation(),
		Mailer:         g.mailer,
		Authentication: identity.NewAuthentication(deps.DB, deps.Invalidator),
		ConnectErrors:  catalog.NewConnectErrorRedactor(deps.Credentials, g.requirer),
	}
	s.Exports = g.newExports(s.Files)
	forgetSchemaOnPurge(s.Orgs, g.navigator, deps.Runtime)
	return s, &Infra{
		Navigator:  g.navigator,
		JobStore:   g.jobStore,
		Mailer:     g.mailer,
		AccessLogs: &observability.AccessLogSwitch{},
		db:         deps.DB,
		mailKeys:   deps.Keyring,
		contents:   s.Files,
		exports:    s.Exports,
		revoker:    deps.Revoker,
		logger:     deps.Logger,
	}, nil
}

// withDefaults rejects deps without a required collaborator and fills in the
// optional ones.
func (d Deps) withDefaults() (Deps, error) {
	switch {
	case d.DB == nil:
		return Deps{}, errors.New("services: database is required")
	case d.Enforcer == nil:
		return Deps{}, errors.New("services: enforcer is required")
	case d.Runtime == nil:
		return Deps{}, errors.New("services: execution runtime is required")
	case d.Credentials == nil || d.CredentialWriter == nil || d.RevealPolicy == nil:
		return Deps{}, errors.New("services: credential provider, credential writer, and reveal policy are required")
	case d.Keyring == nil:
		return Deps{}, errors.New("services: keyring is required")
	}
	if d.Policy == nil {
		d.Policy = d.Enforcer
	}
	if d.Revoker == nil {
		d.Revoker = d.Runtime
	}
	if d.Audit == nil {
		d.Audit = audit.Discard
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.TargetPolicy == nil {
		d.TargetPolicy = settings.NewTargetPolicy(d.DB)
	}
	if d.Invitations == nil {
		d.Invitations = orgs.InvitationsDisabled
	}
	if d.Invalidator == nil {
		d.Invalidator = invalidate.NewMemory(d.Logger)
	}
	return d, nil
}

// graph holds the collaborators that several services share while Build
// constructs them.
type graph struct {
	deps      Deps
	requirer  *access.Requirer
	settings  *settings.Service
	jobStore  *jobs.DatabaseStore
	navigator *schema.Navigator
	mailer    *settings.LiveMailer
	revoker   queuedRevoker
}

func stopNativeAgents(deps Deps) func(context.Context, string) revocation.Status {
	return func(ctx context.Context, orgID string) revocation.Status {
		runtime, ok := deps.Runtime.(execution.NativeRuntime)
		if !ok {
			return revocation.Status{}
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobs.SessionRevokeSyncTimeout)
		defer cancel()
		n, err := runtime.RevokeNativeAgents(ctx, orgID)
		if err != nil {
			deps.Logger.WarnContext(ctx, "native agent cleanup pending", "org_id", orgID)
		}
		return revocation.Status{Revoked: n, Pending: err != nil}
	}
}

func newGraph(deps Deps) graph {
	requirer := access.NewRequirer(directoryAdapter{store: deps.DB}, deps.Policy,
		access.WithDenialRecorder(audit.NewDenialRecorder(deps.Audit, deps.Logger)),
		access.WithGrants(deps.DB), access.WithOrgSessions(orgSessionsAdapter{store: deps.DB}))
	jobStore := jobs.NewStore(deps.DB)
	return graph{
		deps:     deps,
		requirer: requirer,
		settings: settings.New(settings.Deps{
			StopAgents: func(ctx context.Context, orgID string, changesOnly bool) revocation.Status {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobs.SessionRevokeSyncTimeout)
				defer cancel()
				n, err := deps.Runtime.RevokeAgents(ctx, orgID, changesOnly)
				if err != nil {
					deps.Logger.WarnContext(ctx, "agent cleanup pending", "org_id", orgID, "changes_only", changesOnly)
				}
				return revocation.Status{Revoked: n, Pending: err != nil}
			},
			StopNativeAgents: stopNativeAgents(deps),
			Store:            deps.DB,
			Requirer:         requirer,
			Sealer:           deps.Keyring,
			FileStorageMode:  deps.Config.Files.StorageMode,
			Invalidator:      deps.Invalidator,
			Audit:            deps.Audit,
			Logger:           deps.Logger,
		}),
		jobStore:  jobStore,
		navigator: schema.NewNavigator(deps.DB, deps.Logger, schema.WithInvalidator(deps.Invalidator)),
		mailer:    settings.NewLiveMailer(),
		revoker:   queuedRevoker{revoker: deps.Revoker, queue: jobStore, logger: deps.Logger},
	}
}

func (g graph) newIdentity() *identity.Service {
	return identity.New(identity.Deps{
		Store:       g.deps.DB,
		SignIn:      g.deps.SignIn,
		Setup:       g.deps.Setup,
		FirstRun:    firstRunStore{db: g.deps.DB, enforcer: g.deps.Enforcer},
		Requirer:    g.requirer,
		Tokens:      accessTokenPolicy{settings: g.settings},
		Revoker:     g.revoker,
		Secret:      g.deps.Config.JWT.SecretKey,
		Cache:       g.deps.Enforcer,
		Invalidator: g.deps.Invalidator,
		Audit:       g.deps.Audit,
		Logger:      g.deps.Logger,
	})
}

func (g graph) newFiles() *files.Service {
	return files.New(files.Deps{
		DB:        g.deps.DB,
		Stores:    g.deps.FileStores,
		Requirer:  g.requirer,
		Revisions: fileRevisions{settings: g.settings},
		Audit:     g.deps.Audit,
		Logger:    g.deps.Logger,
		Config: files.Config{
			StorageMode:            g.deps.Config.Files.StorageMode,
			ActiveStorageBackendID: g.deps.Config.Files.ActiveStorageBackend,
		},
		Locks: &sync.Map{},
	})
}

func (g graph) newQuery() *query.Service {
	return query.New(query.Deps{
		Store:                    g.deps.DB,
		Settings:                 queryPolicies{settings: g.settings},
		Requirer:                 g.requirer,
		Runtime:                  g.deps.Runtime,
		SchemaStore:              g.deps.DB,
		Navigator:                g.navigator,
		SearchLiveLoads:          g.deps.Config.MCP.SearchLiveLoads,
		SchemaRequestsPerMinute:  g.deps.Config.MCP.SchemaRequestsPerMinute,
		SchemaLiveLoadsPerMinute: g.deps.Config.MCP.SchemaLiveLoadsPerMinute,
		Audit:                    g.deps.Audit,
		Logger:                   g.deps.Logger,
	})
}

func (g graph) newExports(writer exports.FileWriter) *exports.Service {
	return exports.New(exports.Deps{
		Requirer: g.requirer,
		Queue:    g.jobStore,
		Runtime:  g.deps.Runtime,
		Settings: exportPolicies{settings: g.settings},
		Files:    writer,
		Audit:    g.deps.Audit,
		Logger:   g.deps.Logger,
	})
}

func (g graph) newCatalog() *catalog.Service {
	return catalog.New(catalog.Deps{
		Store:        g.deps.DB,
		Workspaces:   workspaceStore{DB: g.deps.DB, enforcer: g.deps.Enforcer},
		Requirer:     g.requirer,
		Credentials:  g.deps.Credentials,
		Writer:       g.deps.CredentialWriter,
		RevealPolicy: g.deps.RevealPolicy,
		Audit:        g.deps.Audit,
		Logger:       g.deps.Logger,
		TargetPolicy: g.deps.TargetPolicy,
		Prober:       g.deps.Runtime,
		ProbeLimits:  probeLimits{settings: g.settings},
		Revoker:      g.revoker,
		Schema:       g.navigator,
		Ancestry:     g.deps.Enforcer,
		Cache:        g.deps.Enforcer,
	})
}

func (g graph) newOrgs() *orgs.Service {
	store := orgStore{DB: g.deps.DB, enforcer: g.deps.Enforcer}
	return orgs.New(orgs.Deps{
		Store:            store,
		Teams:            g.deps.DB,
		Requirer:         g.requirer,
		Revoker:          g.revoker,
		Cache:            g.deps.Enforcer,
		Invitations:      store,
		InvitationPolicy: g.deps.Invitations,
		Mailer:           invitationMailer{live: g.mailer},
		BaseURL:          instanceBaseURL{settings: g.settings},
		Audit:            g.deps.Audit,
		Logger:           g.deps.Logger,
	})
}

func (g graph) newRBAC() *rbac.Service {
	return rbac.New(rbac.Deps{
		Store:    rbacStore{DB: g.deps.DB, enforcer: g.deps.Enforcer},
		Requirer: g.requirer,
		Revoker:  g.revoker,
		Audit:    g.deps.Audit,
		Logger:   g.deps.Logger,
	})
}

func (g graph) newKeyRotation() *keyrotation.Service {
	return keyrotation.New(keyrotation.Deps{
		Connections: credentials.NewRotator(g.deps.DB, g.deps.Keyring, engine.ConnectionSpecFor),
		SMTP:        settings.NewSMTPRotation(g.settings, g.deps.Keyring),
		Files:       files.NewContentRotator(g.deps.DB, g.deps.FileStores, g.deps.Keyring),
		Audit:       g.deps.Audit,
		Logger:      g.deps.Logger,
	})
}

// connectionEmptyNotifier is implemented by runtimes that can report when the
// last database session of a connection closes.
type connectionEmptyNotifier interface {
	OnConnectionEmpty(func(connectionID string))
}

// forgetSchemaOnPurge drops a connection's in-memory schema cache when its
// persisted snapshots are purged or its last database session closes, so the
// next read reloads from the store or a new session.
func forgetSchemaOnPurge(o *orgs.Service, navigator *schema.Navigator, runtime execution.Runtime) {
	o.OnSchemaCachePurged(navigator.PurgeConnection)
	notifier, ok := runtime.(connectionEmptyNotifier)
	if !ok {
		return
	}
	notifier.OnConnectionEmpty(func(connectionID string) {
		if id, err := strconv.ParseInt(connectionID, 10, 64); err == nil {
			navigator.ForgetConnection(id)
		}
	})
}

// SettingsAppliers returns the appliers that put instance settings into
// effect in this process: the live mailer, metadata query tracing, the log
// level, and access logging. Run them with settings.Apply.
func (i *Infra) SettingsAppliers() []settings.Applier {
	return []settings.Applier{i.applyMailer, i.applyQueryTracing, i.applyLogLevel, i.applyAccessLogs}
}

func (i *Infra) applyLogLevel(_ context.Context, in settings.Instance) error {
	if err := observability.SetLevel(i.logger, in.LogLevel); err != nil {
		return fmt.Errorf("apply runtime log level: %w", err)
	}
	return nil
}

func (i *Infra) applyAccessLogs(_ context.Context, in settings.Instance) error {
	i.AccessLogs.Set(in.AccessLogsEnabled)
	return nil
}

func (i *Infra) applyMailer(_ context.Context, in settings.Instance) error {
	mailer, err := settings.NewMailer(in, i.mailKeys)
	if err != nil {
		return err
	}
	i.Mailer.Set(mailer)
	return nil
}

func (i *Infra) applyQueryTracing(_ context.Context, in settings.Instance) error {
	i.db.SetQueryTracing(in.DatabaseQueryTracingEnabled)
	return nil
}

// fileRevisions projects each workspace's effective settings onto the file
// revision policy.
type fileRevisions struct{ settings *settings.Service }

// WorkspaceRevisions implements [files.RevisionSource].
func (r fileRevisions) WorkspaceRevisions(ctx context.Context, ws access.Workspace) (files.Revisions, error) {
	e, err := r.settings.EffectiveForWorkspace(ctx, ws)
	if err != nil {
		return files.Revisions{}, err
	}
	policy := files.RevisionPolicyDisabled
	if e.FileRevisionsEnabled {
		policy = files.RevisionPolicyVersioned
	}
	return files.Revisions{Policy: policy, KeepLatest: e.FileRevisionsKeepLatest}, nil
}

// queryPolicies projects each workspace's effective settings onto the query
// policy.
type queryPolicies struct{ settings *settings.Service }

// ForWorkspace implements [query.Settings].
func (q queryPolicies) ForWorkspace(ctx context.Context, ws access.Workspace) (query.Policy, error) {
	e, err := q.settings.EffectiveForWorkspace(ctx, ws)
	if err != nil {
		return query.Policy{}, err
	}
	return query.Policy{
		HistoryMode:      e.QueryHistoryMode,
		HistoryRetention: e.QueryHistoryRetentionCount,
		FavoritesMode:    e.QueryFavoritesMode,
		MaxRows:          e.QueryMaxResultRows,
		MaxBytes:         e.QueryMaxResultBytes,
		CursorPageSize:   e.QueryCursorPageSize,

		AgentMaxDuration:         time.Duration(e.AgentMaxActionSeconds) * time.Second,
		AgentSessionIdle:         time.Duration(e.AgentSessionIdleSeconds) * time.Second,
		AgentTransactionIdle:     time.Duration(e.AgentTransactionIdleSeconds) * time.Second,
		AgentMaxRows:             e.AgentMaxResultRows,
		AgentMaxBytes:            e.AgentMaxResultBytes,
		AgentMaxActionsPerMinute: e.AgentMaxActionsPerMinute,
		AgentLimits: execution.AgentSessionLimits{
			PerGrant:      e.AgentMaxSessionsPerGrant,
			PerAccount:    e.AgentMaxSessionsPerAccount,
			PerConnection: e.AgentMaxSessionsPerConnection,
		},
	}, nil
}

// probeLimits projects each workspace's effective settings onto the result
// limits of a connection test probe.
type probeLimits struct{ settings *settings.Service }

// ForWorkspace implements [catalog.ProbeLimits].
func (l probeLimits) ForWorkspace(ctx context.Context, ws access.Workspace) (execution.Limits, error) {
	e, err := l.settings.EffectiveForWorkspace(ctx, ws)
	if err != nil {
		return execution.Limits{}, err
	}
	return execution.Limits{MaxRows: e.QueryMaxResultRows, MaxBytes: e.QueryMaxResultBytes}, nil
}

// accessTokenPolicy reads the access token lifetime from the instance-wide
// effective settings.
type accessTokenPolicy struct{ settings *settings.Service }

// AccessTokenTTL implements [identity.TokenPolicy].
func (p accessTokenPolicy) AccessTokenTTL(ctx context.Context) (time.Duration, error) {
	e, err := p.settings.EffectiveForOrg(ctx, nil)
	if err != nil {
		return 0, err
	}
	return e.JWTAccessTokenTTL, nil
}

// exportPolicies projects each workspace's effective settings onto the
// export policy.
type exportPolicies struct{ settings *settings.Service }

// ForWorkspace implements [exports.Settings].
func (p exportPolicies) ForWorkspace(ctx context.Context, ws access.Workspace) (exports.Policy, error) {
	e, err := p.settings.EffectiveForWorkspace(ctx, ws)
	if err != nil {
		return exports.Policy{}, err
	}
	return exports.Policy{SyncMaxBytes: e.ExportsSyncMaxBytes, BackgroundMaxBytes: e.ExportsBackgroundMaxBytes}, nil
}

// queuedRevoker revokes database sessions after an access change. A failed
// revocation is queued for retry instead of failing the change that already
// committed, and is reported to the caller as pending.
type queuedRevoker struct {
	revoker execution.Revoker
	queue   *jobs.DatabaseStore
	logger  *slog.Logger
}

// CountForConnection implements [catalog.SessionRevoker].
func (r queuedRevoker) CountForConnection(ctx context.Context, connectionID string) (int, error) {
	return r.revoker.CountForConnection(ctx, connectionID)
}

// RevokeConnection implements [revocation.Revoker].
func (r queuedRevoker) RevokeConnection(ctx context.Context, connectionID string) (revocation.Status, error) {
	in := jobs.SessionRevokeInput{Kind: jobs.SessionRevokeConnection, ConnectionID: connectionID}
	return r.revoke(ctx, in, func(ctx context.Context) (int, error) {
		return r.revoker.RevokeConnection(ctx, connectionID)
	})
}

// RevokeWorkspaceAccount implements [revocation.Revoker].
func (r queuedRevoker) RevokeWorkspaceAccount(ctx context.Context, workspaceID, accountID string) (revocation.Status, error) {
	in := jobs.SessionRevokeInput{Kind: jobs.SessionRevokeWorkspaceAccount, WorkspaceID: workspaceID, AccountID: accountID}
	return r.revoke(ctx, in, func(ctx context.Context) (int, error) {
		return r.revoker.RevokeWorkspaceAccount(ctx, workspaceID, accountID)
	})
}

// RevokeOrgAccount implements [revocation.Revoker].
func (r queuedRevoker) RevokeOrgAccount(ctx context.Context, orgID, accountID string) (revocation.Status, error) {
	in := jobs.SessionRevokeInput{Kind: jobs.SessionRevokeOrgAccount, OrgID: orgID, AccountID: accountID}
	return r.revoke(ctx, in, func(ctx context.Context) (int, error) {
		return r.revoker.RevokeOrgAccount(ctx, orgID, accountID)
	})
}

// RevokeGrant implements [revocation.Revoker].
func (r queuedRevoker) RevokeGrant(ctx context.Context, grantID string) (revocation.Status, error) {
	in := jobs.SessionRevokeInput{Kind: jobs.SessionRevokeGrant, GrantID: grantID}
	return r.revoke(ctx, in, func(ctx context.Context) (int, error) {
		return r.revoker.RevokeGrant(ctx, grantID)
	})
}

// revoke runs after the access change committed, so a caller's cancellation
// must neither skip the revocation nor lose the retry. An already queued retry
// for the same target covers this one, so it is still pending, not failed.
func (r queuedRevoker) revoke(ctx context.Context, in jobs.SessionRevokeInput, apply func(context.Context) (int, error)) (revocation.Status, error) {
	syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobs.SessionRevokeSyncTimeout)
	defer cancel()
	revoked, err := apply(syncCtx)
	if err == nil {
		return revocation.Status{Revoked: revoked}, nil
	}
	// These sessions end without help. A retry would only close the sessions that
	// were opened since, by accounts that still have access.
	if errors.Is(err, execution.ErrStillClosing) {
		r.logger.Warn("revoked database sessions are still closing", attrsToAny(in.LogAttrs())...)
		return revocation.Status{Revoked: revoked, Pending: true}, nil
	}
	r.logger.Warn("session revocation failed; queueing retry", attrsToAny(append(in.LogAttrs(), slog.String("error", err.Error())))...)
	_, _, enqueueErr := r.queue.EnqueueSingleton(context.WithoutCancel(ctx), jobs.EnqueueInput{
		Type:         jobs.TypeSessionRevoke,
		SingletonKey: in.UniqueKey(),
		Visibility:   jobs.VisibilityInternal,
		Priority:     jobs.PriorityHigh,
		MaxAttempts:  jobs.SessionRevokeMaxAttempts,
		Input:        in,
	})
	if enqueueErr != nil && !errors.Is(enqueueErr, jobs.ErrActiveExists) {
		return revocation.Status{Pending: true}, fmt.Errorf("queue session revocation retry: %w", enqueueErr)
	}
	return revocation.Status{Pending: true}, nil
}

func attrsToAny(attrs []slog.Attr) []any {
	out := make([]any, len(attrs))
	for i, attr := range attrs {
		out[i] = attr
	}
	return out
}
