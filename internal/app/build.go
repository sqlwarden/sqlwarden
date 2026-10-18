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
	"github.com/sqlwarden/internal/encrypt"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/jobs"
	"github.com/sqlwarden/internal/keyrotation"
	"github.com/sqlwarden/internal/platform/invalidate"
	"github.com/sqlwarden/internal/services"
	"github.com/sqlwarden/internal/settings"
	"github.com/sqlwarden/internal/web"
)

// sessionIdleTimeout bounds how long an idle target session survives before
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
// file stores, keyring, the service graph and the initial instance settings,
// then, for a serving process, the web application (API processes only) and
// the process kinds. If a step
// fails, every resource already acquired is closed in reverse order.
func Build(ctx context.Context, opts Options) (*Application, error) {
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

	application := &Application{
		logger:           logger,
		resources:        &resourceStack{logger: logger},
		shutdownDeadline: cfg.ShutdownTimeout,
	}
	fail := func(err error) (*Application, error) {
		application.resources.closeAll(context.WithoutCancel(ctx))
		return nil, err
	}

	logger.Info("initializing database", slog.Group("database", "driver", cfg.DB.Driver, "automigrate", cfg.DB.Automigrate))
	db, err := database.New(cfg.DB.Driver, cfg.DB.DSN, logger)
	if err != nil {
		return nil, err
	}
	openDatabases.Add(1)
	application.resources.push("database", func(context.Context) error {
		db.Close()
		openDatabases.Add(-1)
		return nil
	})
	application.readiness = append(application.readiness, readinessCheck{name: "metadata database", check: db.PingContext})
	// The reveal policy reads organization settings, so the profile is
	// selected again now that the database exists.
	if prof, err = selectProfile(cfg.Profile, db); err != nil {
		return fail(err)
	}

	composition, err := edition.Compose(ctx, opts.Edition, edition.Dependencies{
		SQL: db.DB, AuditEvents: audit.NewSQLStore(db.DB), Logger: logger, Now: time.Now,
	})
	if err != nil {
		return fail(err)
	}
	if unwired := composition.Unwired(); len(unwired) > 0 {
		return fail(fmt.Errorf("edition %q registers contributions this build does not support: %s", composition.Name(), strings.Join(unwired, ", ")))
	}

	if opts.Command == CommandMigrate || cfg.DB.Automigrate {
		logger.Info("running database migrations", "lock_timeout_ms", cfg.DB.MigrationTimeout.Milliseconds())
		migrateCtx, cancel := context.WithTimeout(ctx, cfg.DB.MigrationTimeout)
		err := db.MigrateLocked(migrateCtx, func(migrationCtx context.Context) error {
			if err := db.MigrateUp(); err != nil {
				return err
			}
			return edition.Migrate(migrationCtx, db, composition.Migrations())
		})
		cancel()
		if err != nil {
			return fail(err)
		}
		logger.Info("database migrations complete")
	}
	if opts.Command == CommandMigrate {
		return application, nil
	}
	// rotate-keys runs the legacy split, so it tolerates legacy rows but not a
	// schema that predates the structured columns it writes.
	verify := func(ctx context.Context) error { return credentials.VerifyStartup(ctx, db) }
	if opts.Command == CommandRotateKeys {
		verify = func(ctx context.Context) error { return credentials.VerifySchema(ctx, db) }
	}
	if err := verify(ctx); err != nil {
		logger.Error(err.Error())
		return fail(err)
	}

	if err := settings.InitializeInstanceBaseURL(ctx, db, cfg.BootstrapBaseURL); err != nil {
		return fail(err)
	}
	if err := settings.ValidateInvariant(ctx, db); err != nil {
		return fail(err)
	}
	invalidator := invalidate.NewMemory(logger)
	enforcer, err := access.New(db.DB, access.WithInvalidator(invalidator), access.WithLogger(logger))
	if err != nil {
		return fail(fmt.Errorf("enforcer init: %w", err))
	}
	stores, err := NewFileStores(cfg)
	if err != nil {
		return fail(fmt.Errorf("file storage init: %w", err))
	}
	if err := validateReferencedFileStores(ctx, db, stores); err != nil {
		return fail(err)
	}
	logger.Info("file storage initialized", slog.Group("files", "storage_mode", cfg.Files.StorageMode, "active_backend", stores.ActiveBackendID()))
	keyring, err := encrypt.NewKeyring(cfg.Encryption.Key, cfg.Encryption.PreviousKeys...)
	if err != nil {
		return fail(fmt.Errorf("encryption keyring init: %w", err))
	}

	targetPolicy := settings.NewTargetPolicy(db)
	credentialCore := credentials.NewEncryptedColumnProvider(db, credentials.NewKeyringSealer(keyring), engine.ConnectionSpecFor)
	credentialProvider := composition.Credentials(credentialCore)
	runtime := execution.NewLocal(execution.LocalConfig{
		Credentials: credentialProvider,
		Policy:      targetPolicy,
		IdleTimeout: sessionIdleTimeout,
		Logger:      logger,
	})
	application.runtime = runtime
	application.resources.push("execution", func(context.Context) error { runtime.Shutdown(); return nil })

	if failWebConstruction != nil {
		return fail(failWebConstruction)
	}
	trustedProxies, err := config.ParseTrustedProxies(cfg.Server.TrustedProxies)
	if err != nil {
		return fail(err)
	}
	auditWriter := composition.Audit(audit.NewCoreWriter(audit.NewSQLStore(db.DB), time.Now))
	policy := composition.Policy(enforcer)
	capabilities := composition.Capabilities()
	webFeatures := make([]web.EditionFeature, 0, len(capabilities.Features))
	for _, feature := range capabilities.Features {
		webFeatures = append(webFeatures, web.EditionFeature{
			Key: feature.Key, Label: feature.Label, Description: feature.Description,
			DocsURL: feature.DocsURL, Navigation: feature.Navigation, State: string(feature.State),
		})
	}
	svc, infra, err := services.Build(services.Deps{
		Config:           cfg,
		DB:               db,
		Enforcer:         enforcer,
		Policy:           policy,
		Runtime:          runtime,
		Audit:            auditWriter,
		Logger:           logger,
		FileStores:       stores,
		Credentials:      credentialProvider,
		CredentialWriter: credentialCore,
		RevealPolicy:     prof.RevealPolicy(),
		TargetPolicy:     targetPolicy,
		SecretSealer:     keyring,
		Keyring:          keyring,
		Invitations:      prof.Invitations(),
		SignIn:           prof.SignIn(db),
		Setup:            prof.Setup(),
		Invalidator:      invalidator,
	})
	if err != nil {
		return fail(fmt.Errorf("services init: %w", err))
	}
	application.services = svc
	application.infra = infra
	initial, err := svc.Settings.Instance(ctx)
	if err != nil {
		return fail(fmt.Errorf("read instance settings: %w", err))
	}
	appliers := infra.SettingsAppliers()
	if err := settings.Apply(ctx, initial, appliers...); err != nil {
		return fail(fmt.Errorf("apply instance settings: %w", err))
	}

	if opts.Command != CommandServe {
		return application, nil
	}

	// Every serving process builds the registry, so a duplicate edition job
	// fails startup whichever process kinds are selected.
	registry, err := infra.JobRegistry(composition.Jobs()...)
	if err != nil {
		return fail(err)
	}
	health := NewHealth()
	serveAPI, runJobs := selectKinds(cfg)
	var api http.Handler
	if serveAPI {
		webApp, err := web.NewApplication(web.Dependencies{
			Config:                cfg,
			Logger:                logger,
			Services:              svc,
			AccessLogsEnabled:     infra.AccessLogs.Enabled,
			Edition:               web.EditionCapabilities{Name: capabilities.Edition, Features: webFeatures},
			EditionHandler:        composition.Handler(),
			Authenticators:        composition.Authenticators(),
			DecorateAuthenticator: composition.Authenticator,
			RequestPolicies:       composition.RequestPolicies(),
			PostureProviders:      composition.PostureProviders(),

			TrustedProxies: trustedProxies,

			Invitations: prof.Invitations(),
		})
		if err != nil {
			return fail(err)
		}
		application.resources.push("web", func(context.Context) error { webApp.Close(); return nil })
		api = webApp.Handler()
	}
	handler := httpHandler(api, health)
	application.handler = handler
	tls := web.TLSFiles{Enabled: cfg.TLS.Enabled, CertFile: cfg.TLS.CertFile, KeyFile: cfg.TLS.KeyFile}
	application.kinds = serveKinds(serveKindsPlan{
		runJobs:  runJobs,
		initial:  initial,
		appliers: appliers,
		workerID: jobs.NewWorkerID(),
		newJobs: func() (jobSupervisor, jobScheduler) {
			return jobs.NewSupervisor(infra.JobStore, registry, logger), jobs.NewScheduler(logger, infra.FileReapSchedule())
		},
		newWatcher: func(appliers []settings.Applier) settingsWatcher {
			return settings.NewWatcher(svc.Settings, infra.Invalidator, logger, appliers...)
		},
		http: newHTTPKind(web.NewServer(cfg.HTTPPort, handler, logger), tls, logger),
	})
	health.bind(application)
	logger.Info("process kinds built",
		"process_kinds", application.ProcessKindNames(),
		"serve_api", serveAPI,
		"run_jobs", runJobs,
	)
	return application, nil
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

func (a *Application) httpHandler() http.Handler { return a.handler }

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
