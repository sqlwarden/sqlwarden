package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/edition"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/jobs"
	"github.com/sqlwarden/internal/keyrotation"
	"github.com/sqlwarden/internal/mcp"
	"github.com/sqlwarden/internal/platform/encrypt"
	"github.com/sqlwarden/internal/platform/invalidate"
	"github.com/sqlwarden/internal/profile"
	"github.com/sqlwarden/internal/services"
	"github.com/sqlwarden/internal/settings"
	"github.com/sqlwarden/internal/web"
)

// sessionIdleTimeout bounds how long an idle database session survives before
// its reaper closes it.
const sessionIdleTimeout = 30 * time.Minute

// Options configures Build. Config and Edition are required.
type Options struct {
	Config  config.Config
	Logger  *slog.Logger
	Edition edition.Edition
	// Command selects a one-shot command. One-shot commands build no process
	// kinds, so they never listen or start background work.
	Command Command
}

// Command selects what the process does after Build.
type Command int

// The subcommands an application can be built for.
const (
	CommandServe Command = iota
	CommandMigrate
	CommandRotateKeys
)

var (
	// failWebConstruction and openDatabases let tests check cleanup on a
	// failed Build without a real construction failure.
	failWebConstruction error
	openDatabases       atomic.Int32
)

// Build constructs the process in dependency order: configuration, database,
// edition composition, migrations, database-backed startup checks, enforcer,
// file stores, keyring, execution runtime, the service graph and the initial
// instance settings, then, for a serving process, the web application (API
// processes only) and the process kinds. If a step fails, every resource
// already acquired is closed in reverse order.
func Build(ctx context.Context, opts Options) (*Application, error) {
	b, err := newBuilder(opts)
	if err != nil {
		return nil, err
	}
	if err := b.build(ctx); err != nil {
		b.app.resources.closeAll(context.WithoutCancel(ctx))
		return nil, err
	}
	return b.app, nil
}

// builder carries what one Build step makes for the later ones. Resources
// that need closing are pushed on app as soon as they are acquired.
type builder struct {
	command Command
	edition edition.Edition
	cfg     config.Config
	logger  *slog.Logger
	app     *Application

	profile     profile.Profile
	db          *database.DB
	composition *edition.Composition
	// invalidator is the bus shared by the enforcer, the services, and the
	// settings watcher.
	invalidator invalidate.Invalidator
	enforcer    *access.Enforcer
	stores      *FileStores
	keyring     *encrypt.Keyring
	initial     settings.Instance
	appliers    []settings.Applier
}

// newBuilder resolves and checks the configuration. It acquires nothing that
// needs closing.
func newBuilder(opts Options) (*builder, error) {
	logger := opts.Logger
	if logger == nil {
		logger = discardLogger()
	}
	cfg := opts.Config
	if opts.Edition == nil {
		return nil, errors.New("edition is required")
	}
	prof, err := selectProfile(cfg.Profile, nil)
	if err != nil {
		return nil, err
	}
	// Profile defaults may introduce home-relative paths, so Normalize runs
	// again after them.
	prof.Defaults(&cfg)
	if err := config.Normalize(&cfg); err != nil {
		return nil, err
	}
	if err := config.Validate(cfg); err != nil {
		return nil, err
	}
	if err := prof.Validate(cfg); err != nil {
		return nil, err
	}
	if err := ensureSQLiteParentDir(cfg); err != nil {
		return nil, err
	}
	logConfiguration(logger, cfg)
	return &builder{
		command: opts.Command,
		edition: opts.Edition,
		cfg:     cfg,
		logger:  logger,
		app: &Application{
			logger:           logger,
			resources:        &resourceStack{logger: logger},
			shutdownDeadline: cfg.ShutdownTimeout,
		},
	}, nil
}

func (b *builder) build(ctx context.Context) error {
	if err := b.openDatabase(); err != nil {
		return err
	}
	if err := b.composeEdition(ctx); err != nil {
		return err
	}
	if b.command == CommandMigrate || b.cfg.DB.Automigrate {
		if err := b.migrate(ctx); err != nil {
			return err
		}
	}
	if b.command == CommandMigrate {
		return nil
	}
	if err := b.checkMetadata(ctx); err != nil {
		return err
	}
	if b.command == CommandServe {
		reportForeignKeyViolations(ctx, b.logger, b.db)
		reportOwnerLevelCustomRoles(ctx, b.logger, b.db)
	}
	if err := b.openStores(ctx); err != nil {
		return err
	}
	if err := b.buildServices(ctx); err != nil {
		return err
	}
	if b.command != CommandServe {
		return nil
	}
	return b.buildProcessKinds(ctx)
}

func (b *builder) openDatabase() error {
	b.logger.Info("initializing database", slog.Group("database", "driver", b.cfg.DB.Driver, "automigrate", b.cfg.DB.Automigrate))
	db, err := database.New(b.cfg.DB.Driver, b.cfg.DB.DSN, b.logger)
	if err != nil {
		return err
	}
	openDatabases.Add(1)
	b.app.resources.push("database", func(context.Context) error {
		openDatabases.Add(-1)
		return db.Close()
	})
	b.app.readiness = append(b.app.readiness, readinessCheck{name: "application database", check: db.PingContext})
	b.db = db
	// The reveal policy reads organization settings, so the profile is
	// selected again now that the database exists.
	b.profile, err = selectProfile(b.cfg.Profile, db)
	return err
}

func (b *builder) composeEdition(ctx context.Context) error {
	composition, err := edition.Compose(ctx, b.edition, edition.Dependencies{
		SQL: b.db.DB, AuditEvents: audit.NewSQLStore(b.db.DB), Logger: b.logger, Now: time.Now,
	})
	if err != nil {
		return err
	}
	if unwired := composition.Unwired(); len(unwired) > 0 {
		return fmt.Errorf("edition %q registers contributions this build does not support: %s", composition.Name(), strings.Join(unwired, ", "))
	}
	b.composition = composition
	return nil
}

func (b *builder) migrate(ctx context.Context) error {
	b.logger.Info("running database migrations", "lock_timeout_ms", b.cfg.DB.MigrationTimeout.Milliseconds())
	ctx, cancel := context.WithTimeout(ctx, b.cfg.DB.MigrationTimeout)
	defer cancel()
	err := b.db.MigrateLocked(ctx, func(ctx context.Context) error {
		if err := b.db.MigrateUp(); err != nil {
			return err
		}
		return edition.Migrate(ctx, b.db, b.composition.Migrations())
	})
	if err != nil {
		return err
	}
	b.logger.Info("database migrations complete")
	return nil
}

// checkMetadata refuses an outdated schema, then initializes and validates
// the instance settings row.
func (b *builder) checkMetadata(ctx context.Context) error {
	if err := credentials.VerifySchema(ctx, b.db); err != nil {
		b.logger.Error(err.Error())
		return err
	}
	if err := settings.InitializeInstanceBaseURL(ctx, b.db, b.cfg.BootstrapBaseURL); err != nil {
		return err
	}
	return settings.ValidateInvariant(ctx, b.db)
}

// openStores builds the enforcer, file stores, and keyring. A serving process
// then converts the legacy connection rows the keyring can read.
func (b *builder) openStores(ctx context.Context) error {
	b.invalidator = invalidate.NewMemory(b.logger)
	var err error
	if b.enforcer, err = access.New(b.db.DB, access.WithInvalidator(b.invalidator), access.WithLogger(b.logger)); err != nil {
		return fmt.Errorf("enforcer init: %w", err)
	}
	if b.stores, err = NewFileStores(b.cfg); err != nil {
		return fmt.Errorf("file storage init: %w", err)
	}
	if err := validateReferencedFileStores(ctx, b.db, b.stores); err != nil {
		return err
	}
	b.logger.Info("file storage initialized", slog.Group("files", "storage_mode", b.cfg.Files.StorageMode, "active_backend", b.stores.ActiveBackendID()))
	if b.keyring, err = encrypt.NewKeyring(b.cfg.Encryption.Key, b.cfg.Encryption.PreviousKeys...); err != nil {
		return fmt.Errorf("encryption keyring init: %w", err)
	}
	if b.command == CommandServe {
		convertLegacyConnections(ctx, b.logger, credentials.NewRotator(b.db, b.keyring, engine.ConnectionSpecFor))
	}
	return nil
}

// buildServices starts the execution runtime, builds the service graph over
// it, and applies the stored instance settings to this process.
func (b *builder) buildServices(ctx context.Context) error {
	targetPolicy := settings.NewTargetPolicy(b.db)
	credentialCore := credentials.NewEncryptedColumnProvider(b.db, credentials.NewKeyringSealer(b.keyring), engine.ConnectionSpecFor)
	credentialProvider := b.composition.Credentials(credentialCore)
	runtime := execution.NewLocal(execution.LocalConfig{
		Credentials: credentialProvider,
		Policy:      targetPolicy,
		IdleTimeout: sessionIdleTimeout,
		Logger:      b.logger,
	})
	b.app.runtime = runtime
	b.app.resources.push("execution", func(context.Context) error { runtime.Shutdown(); return nil })

	if failWebConstruction != nil {
		return failWebConstruction
	}
	svc, infra, err := services.Build(services.Deps{
		Config:           b.cfg,
		DB:               b.db,
		Enforcer:         b.enforcer,
		Policy:           b.composition.Policy(b.enforcer),
		Runtime:          runtime,
		Audit:            b.composition.Audit(audit.NewCoreWriter(audit.NewSQLStore(b.db.DB), time.Now)),
		Logger:           b.logger,
		FileStores:       b.stores,
		Credentials:      credentialProvider,
		CredentialWriter: credentialCore,
		RevealPolicy:     b.profile.RevealPolicy(),
		TargetPolicy:     targetPolicy,
		Keyring:          b.keyring,
		Invitations:      b.profile.Invitations(),
		SignIn:           b.profile.SignIn(b.db),
		Setup:            b.profile.Setup(),
		Invalidator:      b.invalidator,
	})
	if err != nil {
		return fmt.Errorf("services init: %w", err)
	}
	b.app.services = svc
	b.app.infra = infra
	if b.initial, err = svc.Settings.Instance(ctx); err != nil {
		return fmt.Errorf("read instance settings: %w", err)
	}
	b.appliers = infra.SettingsAppliers()
	if err := settings.Apply(ctx, b.initial, b.appliers...); err != nil {
		return fmt.Errorf("apply instance settings: %w", err)
	}
	return nil
}

func (b *builder) buildProcessKinds(ctx context.Context) error {
	svc, infra := b.app.services, b.app.infra
	// Every serving process builds the registry, so a duplicate edition job
	// fails startup whichever process kinds are selected.
	registry, err := infra.JobRegistry(b.composition.Jobs()...)
	if err != nil {
		return err
	}
	health := NewHealth()
	serveAPI, runJobs := selectKinds(b.cfg)
	var api http.Handler
	if serveAPI {
		if api, err = b.buildWeb(ctx); err != nil {
			return err
		}
	}
	handler := httpHandler(api, health)
	b.app.handler = handler
	tls := web.TLSFiles{Enabled: b.cfg.TLS.Enabled, CertFile: b.cfg.TLS.CertFile, KeyFile: b.cfg.TLS.KeyFile}
	b.app.kinds = serveKinds(serveKindsPlan{
		runJobs:  runJobs,
		initial:  b.initial,
		appliers: b.appliers,
		workerID: jobs.NewWorkerID(),
		newJobs: func() (jobSupervisor, jobScheduler) {
			return jobs.NewSupervisor(infra.JobStore, registry, b.logger), jobs.NewScheduler(b.logger, infra.FileReapSchedule())
		},
		newWatcher: func(appliers []settings.Applier) settingsWatcher {
			return settings.NewWatcher(svc.Settings, b.invalidator, b.logger, appliers...)
		},
		http: newHTTPKind(web.NewServer(b.cfg.HTTPPort, handler, b.logger), tls, b.logger),
	})
	health.bind(b.app)
	b.logger.Info("process kinds built",
		"process_kinds", b.app.ProcessKindNames(),
		"serve_api", serveAPI,
		"run_jobs", runJobs,
	)
	return nil
}

func (b *builder) buildWeb(ctx context.Context) (http.Handler, error) {
	resource, err := b.db.MCPResource(ctx)
	if err != nil {
		return nil, fmt.Errorf("load MCP audience: %w", err)
	}
	store := identity.PersonalAccessTokens{DB: b.db, Now: time.Now}
	auth := identity.MCPAuthentication{Resource: resource, Accounts: b.db, Grants: store, Now: store.Now, Verifiers: []identity.TokenVerifier{store}}
	trustedProxies, err := config.ParseTrustedProxies(b.cfg.Server.TrustedProxies)
	if err != nil {
		return nil, err
	}
	capabilities := b.composition.Capabilities()
	features := make([]web.EditionFeature, 0, len(capabilities.Features))
	for _, feature := range capabilities.Features {
		features = append(features, web.EditionFeature{
			Key: feature.Key, Label: feature.Label, Description: feature.Description,
			DocsURL: feature.DocsURL, Navigation: feature.Navigation, State: string(feature.State),
		})
	}
	webApp, err := web.NewApplication(web.Dependencies{
		Config:            b.cfg,
		Logger:            b.logger,
		Services:          b.app.services,
		AccessLogsEnabled: b.app.infra.AccessLogs.Enabled,
		Edition:           web.EditionCapabilities{Name: capabilities.Edition, Features: features},
		EditionHandler:    b.composition.Handler(),
		MCPHandler: func(chain identity.Chain, attributes func(*http.Request) access.RequestAttributes) http.Handler {
			return b.buildMCP(auth, chain, attributes)
		},
		Authenticators:        b.composition.Authenticators(),
		DecorateAuthenticator: b.composition.Authenticator,
		RequestPolicies:       b.composition.RequestPolicies(),
		PostureProviders:      b.composition.PostureProviders(),
		TrustedProxies:        trustedProxies,
		Invitations:           b.profile.Invitations(),
	})
	if err != nil {
		return nil, err
	}
	b.app.resources.push("web", func(context.Context) error { webApp.Close(); return nil })
	return webApp.Handler(), nil
}

func (b *builder) buildMCP(auth identity.MCPAuthentication, chain identity.Chain, attributes func(*http.Request) access.RequestAttributes) http.Handler {
	svc := b.app.services
	return mcp.NewHandler(mcp.Config{
		Authentication: auth, Chain: chain, Attributes: attributes, Permissions: svc.Catalog.DelegatedPermissions,
		BaseURL: func(ctx context.Context) (string, error) {
			in, err := svc.Settings.Instance(ctx)
			return in.BaseURL, err
		},
	}, mcp.ListConnections(svc.Catalog.ListDelegatedConnections))
}

// RotateEncryptionKeys re-encrypts application-encrypted data with the
// primary key as the rotate-keys operator. It is available only on an
// application built for CommandRotateKeys or CommandServe.
func (a *Application) RotateEncryptionKeys(ctx context.Context) (keyrotation.Report, error) {
	if a.services == nil {
		return keyrotation.Report{}, fmt.Errorf("application was built without the service graph")
	}
	return a.services.KeyRotation.Rotate(ctx, keyrotation.OperatorPrincipal(), keyrotation.Options{})
}

// Handler returns the complete HTTP surface of the process: health probes, the
// API, edition routes, and the embedded web app.
func (a *Application) Handler() http.Handler { return a.handler }

func logConfiguration(logger *slog.Logger, cfg config.Config) {
	logger.Info("application configuration loaded",
		slog.Group("config",
			"profile", cfg.Profile,
			"log_format", cfg.Log.Format,
			"bootstrap_base_url_configured", strings.TrimSpace(cfg.BootstrapBaseURL) != "",
			"tls_enabled", cfg.TLS.Enabled,
			"process_kinds", cfg.ProcessKinds,
		),
		slog.Group("database", "driver", cfg.DB.Driver, "automigrate", cfg.DB.Automigrate),
		slog.Group("files", "storage_mode", cfg.Files.StorageMode, "active_backend", cfg.Files.ActiveStorageBackend),
	)
}

// ensureSQLiteParentDir creates the directory that holds a file-backed SQLite
// database, so a first run on an empty volume can open it.
func ensureSQLiteParentDir(cfg config.Config) error {
	if cfg.DB.Driver != "sqlite" || cfg.DB.DSN == ":memory:" || strings.HasPrefix(cfg.DB.DSN, "file:") {
		return nil
	}
	dir := filepath.Dir(cfg.DB.DSN)
	if dir == "." || dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create sqlite database directory: %w", err)
	}
	return nil
}

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }
