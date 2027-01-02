package config

// Category groups configuration keys by who owns them and when they may change.
type Category string

// Configuration categories. Runtime settings live in the application database
// and are not loadable here; the category exists so vocabulary shared with
// runtime settings can be labelled correctly in diagnostics.
const (
	CategoryBootstrap Category = "bootstrap"
	CategoryRuntime   Category = "runtime"
	CategorySecrets   Category = "secrets"
)

// option describes one loadable configuration key and how it is exposed to
// operators. Keys marked sensitive never have their value printed in a
// diagnostic, regardless of category.
type option struct {
	key          string
	env          string
	flagName     string
	defaultValue any
	usage        string
	category     Category
	sensitive    bool
}

// options is the canonical registry of loadable bootstrap configuration. Every
// key here is settable from a config file, an environment variable, a CLI flag,
// and (for sensitive keys) a mounted secret file.
var options = []option{
	{key: "base_url", env: "BASE_URL", flagName: "base-url", defaultValue: defaultBaseURL, category: CategoryBootstrap, usage: "Initial instance base URL used only when bootstrapping runtime settings"},
	{key: "http_port", env: "HTTP_PORT", flagName: "http-port", defaultValue: defaultHTTPPort, category: CategoryBootstrap, usage: "HTTP server port"},
	{key: "profile", env: "PROFILE", flagName: "profile", defaultValue: defaultProfile, category: CategoryBootstrap, usage: "Product profile (server or desktop)"},
	{key: "license", env: "LICENSE", flagName: "license", defaultValue: defaultLicense, category: CategorySecrets, sensitive: true, usage: "Enterprise license material"},
	{key: "server.trusted_proxies", env: "SERVER_TRUSTED_PROXIES", flagName: "server-trusted-proxies", defaultValue: []string{}, category: CategoryBootstrap, usage: "Comma-separated CIDRs or IPs trusted to set X-Forwarded-For"},
	{key: "mcp.search_live_loads", env: "MCP_SEARCH_LIVE_LOADS", flagName: "mcp-search-live-loads", defaultValue: DefaultSearchLiveLoads, category: CategoryBootstrap, usage: "Maximum database loads per table search"},
	{key: "mcp.schema_requests_per_minute", env: "MCP_SCHEMA_REQUESTS_PER_MINUTE", flagName: "mcp-schema-requests-per-minute", defaultValue: DefaultSchemaRequestsPerMinute, category: CategoryBootstrap, usage: "Maximum schema requests per grant per minute, including cached answers and denials"},
	{key: "mcp.schema_live_loads_per_minute", env: "MCP_SCHEMA_LIVE_LOADS_PER_MINUTE", flagName: "mcp-schema-live-loads-per-minute", defaultValue: DefaultSchemaLiveLoadsPerMinute, category: CategoryBootstrap, usage: "Maximum schema loads requiring a database session per grant per minute"},
	{key: "process_kinds", env: "PROCESS_KINDS", flagName: "process-kinds", defaultValue: []string{ProcessKindAll}, category: CategoryBootstrap, usage: "Comma-separated runtime process kinds this process serves"},
	{key: "log.format", env: "LOG_FORMAT", flagName: "log-format", defaultValue: defaultLogFormat, category: CategoryBootstrap, usage: "Log format (json or text)"},
	{key: "cookie.secret_key", env: "COOKIE_SECRET_KEY", flagName: "cookie-secret-key", defaultValue: defaultCookieSecretKey, category: CategorySecrets, sensitive: true, usage: "Cookie signing secret"},
	{key: "db.driver", env: "DB_DRIVER", flagName: "db-driver", defaultValue: defaultDBDriver, category: CategoryBootstrap, usage: "Database driver (sqlite or postgres)"},
	{key: "db.dsn", env: "DB_DSN", flagName: "db-dsn", defaultValue: defaultDBDSN, category: CategoryBootstrap, sensitive: true, usage: "Database DSN"},
	{key: "db.automigrate", env: "DB_AUTOMIGRATE", flagName: "db-automigrate", defaultValue: defaultDBAutomigrate, category: CategoryBootstrap, usage: "Run database migrations at startup"},
	{key: "db.migration_timeout", env: "DB_MIGRATION_TIMEOUT", flagName: "db-migration-timeout", defaultValue: defaultMigrationTimeout, category: CategoryBootstrap, usage: "Maximum time to wait for the migration lock; a migration that holds the lock runs to completion with no time limit"},
	{key: "shutdown_timeout", env: "SHUTDOWN_TIMEOUT", flagName: "shutdown-timeout", defaultValue: defaultShutdownTimeout, category: CategoryBootstrap, usage: "Maximum time graceful shutdown may take after a termination signal"},
	{key: "encryption.key", env: "ENCRYPTION_KEY", flagName: "encryption-key", defaultValue: defaultEncryptionKey, category: CategorySecrets, sensitive: true, usage: "Application encryption key"},
	{key: "encryption.previous_keys", env: "ENCRYPTION_PREVIOUS_KEYS", flagName: "encryption-previous-keys", defaultValue: "", category: CategorySecrets, sensitive: true, usage: "Comma-separated retired encryption keys retained for decryption during rotation"},
	{key: "jwt.secret_key", env: "JWT_SECRET_KEY", flagName: "jwt-secret-key", defaultValue: defaultJWTSecretKey, category: CategorySecrets, sensitive: true, usage: "JWT signing secret"},
	{key: "tls.enabled", env: "TLS_ENABLED", flagName: "tls-enabled", defaultValue: defaultTLSEnabled, category: CategoryBootstrap, usage: "Serve HTTPS using configured TLS certificate and key files"},
	{key: "tls.cert_file", env: "TLS_CERT_FILE", flagName: "tls-cert-file", defaultValue: defaultTLSCertFile, category: CategoryBootstrap, usage: "Path to PEM encoded TLS certificate file"},
	{key: "tls.key_file", env: "TLS_KEY_FILE", flagName: "tls-key-file", defaultValue: defaultTLSKeyFile, category: CategoryBootstrap, usage: "Path to PEM encoded TLS private key file"},
	{key: "files.storage_mode", env: "FILES_STORAGE_MODE", flagName: "files-storage-mode", defaultValue: defaultFilesStorageMode, category: CategoryBootstrap, usage: "Workspace file storage mode (file or object)"},
	{key: "files.active_storage_backend", env: "FILES_ACTIVE_STORAGE_BACKEND", flagName: "files-active-storage-backend", defaultValue: defaultFilesActiveBackend, category: CategoryBootstrap, usage: "Backend ID used for new workspace file content"},
	{key: "files.root_dir", env: "FILES_ROOT_DIR", flagName: "files-root-dir", defaultValue: defaultFilesRootDir, category: CategoryBootstrap, usage: "Filesystem root directory for stored workspace files"},
	{key: "desktop.app_dir", env: "DESKTOP_APP_DIR", flagName: "desktop-app-dir", defaultValue: defaultDesktopAppDir, category: CategoryBootstrap, usage: "Desktop application data directory"},
	{key: "desktop.active_backend", env: "DESKTOP_ACTIVE_BACKEND", flagName: "desktop-active-backend", defaultValue: defaultDesktopActiveBackend, category: CategoryBootstrap, usage: "Desktop backend selected at startup"},
	{key: "desktop.allow_user_backends", env: "DESKTOP_ALLOW_USER_BACKENDS", flagName: "desktop-allow-user-backends", defaultValue: defaultAllowUserBackends, category: CategoryBootstrap, usage: "Allow desktop users to add backend definitions"},
	{key: "secrets.dir", env: "SECRETS_DIR", flagName: "secrets-dir", defaultValue: defaultSecretsDir, category: CategoryBootstrap, usage: "Directory of mounted secret files, one file per configuration key"},
}

// EnvVars returns the environment variable name of every loadable
// configuration key. Deployment artefacts that set configuration through the
// environment check their variable names against this list.
func EnvVars() []string {
	names := make([]string, 0, len(options))
	for _, opt := range options {
		names = append(names, opt.env)
	}
	return names
}
