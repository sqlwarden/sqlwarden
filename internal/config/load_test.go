package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	loaded, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loaded.Config

	if loaded.ShowVersion {
		t.Fatal("expected ShowVersion to be false")
	}

	if cfg.BootstrapBaseURL != defaultBaseURL {
		t.Fatalf("bootstrapBaseURL = %q, want %q", cfg.BootstrapBaseURL, defaultBaseURL)
	}
	if cfg.HTTPPort != defaultHTTPPort {
		t.Fatalf("httpPort = %d, want %d", cfg.HTTPPort, defaultHTTPPort)
	}
	if cfg.Profile != ProfileServer {
		t.Fatalf("profile = %q, want %q", cfg.Profile, ProfileServer)
	}
	if len(cfg.ProcessKinds) != 1 || cfg.ProcessKinds[0] != ProcessKindAll {
		t.Fatalf("processKinds = %v, want [%s]", cfg.ProcessKinds, ProcessKindAll)
	}
	if cfg.Log.Format != LogFormatJSON {
		t.Fatalf("unexpected log config: %+v", cfg.Log)
	}
	if cfg.DB.Driver != defaultDBDriver {
		t.Fatalf("db.driver = %q, want %q", cfg.DB.Driver, defaultDBDriver)
	}
	defaultDBDSN, err := expandHomePath(defaultDBDSN)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DB.DSN != defaultDBDSN {
		t.Fatalf("db.dsn = %q, want %q", cfg.DB.DSN, defaultDBDSN)
	}
	if !cfg.DB.Automigrate {
		t.Fatal("expected db.automigrate to default to true")
	}
	if cfg.Desktop.ActiveBackend != "local" {
		t.Fatalf("desktop.active_backend = %q, want local", cfg.Desktop.ActiveBackend)
	}
	if cfg.Files.StorageMode != FilesStorageModeObject || cfg.Files.ActiveStorageBackend != "local" {
		t.Fatalf("unexpected default file config: %+v", cfg.Files)
	}
	defaultFilesRoot, err := expandHomePath(defaultFilesRootDir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Files.StorageBackends["local"].Type != FilesStorageBackendFilesystem || cfg.Files.StorageBackends["local"].RootDir != defaultFilesRoot {
		t.Fatalf("unexpected default storage backends: %+v", cfg.Files.StorageBackends)
	}
	if len(cfg.Desktop.Backends) != 1 || cfg.Desktop.Backends[0].ID != "local" || cfg.Desktop.Backends[0].Kind != DesktopBackendKindLocal {
		t.Fatalf("unexpected default desktop backends: %+v", cfg.Desktop.Backends)
	}
}

func TestLoadDefaultsHaveNoPreviousEncryptionKeys(t *testing.T) {
	loaded, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Config.Encryption.PreviousKeys) != 0 {
		t.Fatalf("expected no previous keys by default, got %v", loaded.Config.Encryption.PreviousKeys)
	}
}

func TestLoadParsesPreviousEncryptionKeys(t *testing.T) {
	t.Setenv("ENCRYPTION_PREVIOUS_KEYS", " old-key-one , old-key-two ,, ")

	loaded, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"old-key-one", "old-key-two"}
	got := loaded.Config.Encryption.PreviousKeys
	if len(got) != len(want) {
		t.Fatalf("previous keys = %v, want %v", got, want)
	}
	for i, key := range want {
		if got[i] != key {
			t.Errorf("previous key %d = %q, want %q", i, got[i], key)
		}
	}
}

func TestLoadMCPSchemaLimits(t *testing.T) {
	check := func(requests, live, search int, args ...string) {
		t.Helper()
		loaded, err := Load(args)
		if err != nil {
			t.Fatal(err)
		}
		m := loaded.Config.MCP
		if m.SchemaRequestsPerMinute != requests || m.SchemaLiveLoadsPerMinute != live || m.SearchLiveLoads != search {
			t.Fatalf("MCP = %+v, want %d requests and %d live loads", m, requests, live)
		}
	}
	check(120, 30, 8)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("mcp:\n  schema_requests_per_minute: 9\n  schema_live_loads_per_minute: 3\n  search_live_loads: 6\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(9, 3, 6, "--config", path)
	t.Setenv("MCP_SCHEMA_REQUESTS_PER_MINUTE", "8")
	t.Setenv("MCP_SCHEMA_LIVE_LOADS_PER_MINUTE", "2")
	t.Setenv("MCP_SEARCH_LIVE_LOADS", "5")
	check(8, 2, 5, "--config", path)
	check(7, 1, 4, "--mcp-search-live-loads=4", "--config", path, "--mcp-schema-requests-per-minute=7", "--mcp-schema-live-loads-per-minute=1")
	for _, flag := range []string{"--mcp-schema-requests-per-minute", "--mcp-schema-live-loads-per-minute", "--mcp-search-live-loads"} {
		for _, value := range []string{"0", "-1"} {
			if _, err := Load([]string{flag, value}); err == nil {
				t.Errorf("accepted %s %s", flag, value)
			}
		}
	}
}

func TestLoadFromExplicitFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := []byte(`
base_url: https://cfg.example.com
http_port: 7000
log:
  format: text
tls:
  enabled: true
  cert_file: /etc/sqlwarden/tls.crt
  key_file: /etc/sqlwarden/tls.key
db:
  driver: postgres
  dsn: cfg-dsn
  automigrate: false
files:
  root_dir: /tmp/sqlwarden-files
`)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load([]string{"--config", path})
	if err != nil {
		t.Fatal(err)
	}
	cfg := loaded.Config

	if loaded.ShowVersion {
		t.Fatal("expected ShowVersion to be false")
	}
	if cfg.BootstrapBaseURL != "https://cfg.example.com" {
		t.Fatalf("bootstrapBaseURL = %q", cfg.BootstrapBaseURL)
	}
	if cfg.HTTPPort != 7000 {
		t.Fatalf("httpPort = %d", cfg.HTTPPort)
	}
	if cfg.Log.Format != LogFormatText {
		t.Fatalf("unexpected log config: %+v", cfg.Log)
	}
	if !cfg.TLS.Enabled || cfg.TLS.CertFile != "/etc/sqlwarden/tls.crt" || cfg.TLS.KeyFile != "/etc/sqlwarden/tls.key" {
		t.Fatalf("unexpected tls config: %+v", cfg.TLS)
	}
	if cfg.DB.Driver != "postgres" || cfg.DB.DSN != "cfg-dsn" || cfg.DB.Automigrate {
		t.Fatalf("unexpected db config: %+v", cfg.DB)
	}
	if cfg.Files.StorageMode != FilesStorageModeObject || cfg.Files.ActiveStorageBackend != "local" {
		t.Fatalf("unexpected file storage config: %+v", cfg.Files)
	}
	if cfg.Files.StorageBackends["local"].RootDir != "/tmp/sqlwarden-files" {
		t.Fatalf("unexpected local storage backend: %+v", cfg.Files.StorageBackends["local"])
	}
}

func TestLoadEnvOverridesFile(t *testing.T) {
	t.Setenv("DB_DRIVER", "sqlite")
	t.Setenv("HTTP_PORT", "8123")
	t.Setenv("FILES_ROOT_DIR", "/env/sqlwarden-files")
	t.Setenv("LOG_FORMAT", "text")
	t.Setenv("TLS_ENABLED", "true")
	t.Setenv("TLS_CERT_FILE", "/env/tls.crt")
	t.Setenv("TLS_KEY_FILE", "/env/tls.key")

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := []byte(`
http_port: 7000
db:
  driver: postgres
`)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load([]string{"--config", path})
	if err != nil {
		t.Fatal(err)
	}
	cfg := loaded.Config

	if cfg.HTTPPort != 8123 {
		t.Fatalf("httpPort = %d, want 8123", cfg.HTTPPort)
	}
	if cfg.DB.Driver != "sqlite" {
		t.Fatalf("db.driver = %q, want sqlite", cfg.DB.Driver)
	}
	if cfg.Log.Format != LogFormatText {
		t.Fatalf("unexpected log config: %+v", cfg.Log)
	}
	if cfg.Files.StorageBackends["local"].RootDir != "/env/sqlwarden-files" {
		t.Fatalf("files.root_dir = %q, want /env/sqlwarden-files", cfg.Files.StorageBackends["local"].RootDir)
	}
	if !cfg.TLS.Enabled || cfg.TLS.CertFile != "/env/tls.crt" || cfg.TLS.KeyFile != "/env/tls.key" {
		t.Fatalf("unexpected tls config: %+v", cfg.TLS)
	}
}

func TestLoadFlagsOverrideEnvAndFile(t *testing.T) {
	t.Setenv("DB_DRIVER", "postgres")
	t.Setenv("HTTP_PORT", "8123")

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := []byte(`
http_port: 7000
db:
  driver: sqlite
`)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load([]string{
		"--config", path,
		"--http-port", "9200",
		"--db-driver", "sqlite",
		"--base-url", "https://flags.example.com",
		"--log-format", "json",
		"--tls-enabled",
		"--tls-cert-file", "/flag/tls.crt",
		"--tls-key-file", "/flag/tls.key",
		"--files-root-dir", "/flag/sqlwarden-files",
		"--files-storage-mode", FilesStorageModeFile,
		"--files-active-storage-backend", "local",
		"--desktop-app-dir", "/flag/desktop",
		"--desktop-active-backend", "local",
		"--desktop-allow-user-backends=false",
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := loaded.Config

	if cfg.HTTPPort != 9200 {
		t.Fatalf("httpPort = %d, want 9200", cfg.HTTPPort)
	}
	if cfg.DB.Driver != "sqlite" {
		t.Fatalf("db.driver = %q, want sqlite", cfg.DB.Driver)
	}
	if cfg.BootstrapBaseURL != "https://flags.example.com" {
		t.Fatalf("bootstrapBaseURL = %q", cfg.BootstrapBaseURL)
	}
	if cfg.Log.Format != LogFormatJSON {
		t.Fatalf("unexpected log config: %+v", cfg.Log)
	}
	if !cfg.TLS.Enabled || cfg.TLS.CertFile != "/flag/tls.crt" || cfg.TLS.KeyFile != "/flag/tls.key" {
		t.Fatalf("unexpected tls config: %+v", cfg.TLS)
	}
	if cfg.Files.StorageBackends["local"].RootDir != "/flag/sqlwarden-files" {
		t.Fatalf("files.root_dir = %q, want /flag/sqlwarden-files", cfg.Files.StorageBackends["local"].RootDir)
	}
	if cfg.Files.StorageMode != FilesStorageModeFile || cfg.Files.ActiveStorageBackend != "local" {
		t.Fatalf("unexpected file storage selection: %+v", cfg.Files)
	}
	if cfg.Desktop.AppDir != "/flag/desktop" || cfg.Desktop.ActiveBackend != "local" || cfg.Desktop.AllowUserBackends {
		t.Fatalf("unexpected desktop config: %+v", cfg.Desktop)
	}
}

func TestLoadRejectsInternalRuntimeFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--desktop-mode"},
		{"--deployment-mode", ProfileDesktop},
		{"--access-mode", "single_user"},
		{"--files-storage-backends-local-type", FilesStorageBackendFilesystem},
		{"--files-storage-backends-local-root-dir", "/tmp/sqlwarden-files"},
		{"--log-level", "debug"},
		{"--db-log-queries"},
		{"--jobs-worker-count", "2"},
		{"--jobs-poll-interval", "2s"},
		{"--jobs-claim-lease", "1m"},
		{"--jobs-completed-retention", "24h"},
		{"--smtp-enabled"},
		{"--smtp-host", "smtp.example.com"},
	} {
		if _, err := Load(args); err == nil {
			t.Fatalf("expected internal runtime flag %v to fail", args)
		}
	}
}

func TestLoadRejectsUnsupportedFileConfiguration(t *testing.T) {
	for _, args := range [][]string{
		{"--personal-spaces-enabled=false"},
		{"--jwt-access-token-ttl", "2h"},
		{"--sessions-revocation-enabled=false"},
		{"--query-max-result-rows", "100"},
		{"--query-max-result-bytes", "1000"},
		{"--exports-sync-max-bytes", "1000"},
		{"--schema-snapshot-freshness", "1h"},
		{"--files-revisions-enabled=false"},
		{"--files-revisions-keep-latest", "10"},
		{"--notifications-email", "errors@example.com"},
	} {
		if _, err := Load(args); err == nil {
			t.Fatalf("expected removed runtime flag %v to fail", args)
		}
	}
}

func TestLoadRejectsUnsupportedLogConfiguration(t *testing.T) {
	if _, err := Load([]string{"--log-level", "verbose"}); err == nil {
		t.Fatal("expected unsupported log level to fail")
	}
	if _, err := Load([]string{"--log-format", "xml"}); err == nil {
		t.Fatal("expected unsupported log format to fail")
	}
}

func TestLoadRejectsEnabledTLSWithoutCertOrKey(t *testing.T) {
	if _, err := Load([]string{"--tls-enabled"}); err == nil {
		t.Fatal("expected tls.enabled without cert/key to fail")
	}
	if _, err := Load([]string{"--tls-enabled", "--tls-cert-file", "/tmp/tls.crt"}); err == nil {
		t.Fatal("expected tls.enabled without key to fail")
	}
	if _, err := Load([]string{"--tls-enabled", "--tls-key-file", "/tmp/tls.key"}); err == nil {
		t.Fatal("expected tls.enabled without cert to fail")
	}
}

func TestLoadVersionFlag(t *testing.T) {
	loaded, err := Load([]string{"--version"})
	if err != nil {
		t.Fatal(err)
	}

	if !loaded.ShowVersion {
		t.Fatal("expected ShowVersion to be true")
	}
	if loaded.Config.BootstrapBaseURL != defaultBaseURL {
		t.Fatalf("bootstrapBaseURL = %q, want %q", loaded.Config.BootstrapBaseURL, defaultBaseURL)
	}
}

func TestLoadConventionalFileLookup(t *testing.T) {
	chdirTemp(t)

	content := []byte(`
base_url: https://discovered.example.com
db:
  dsn: discovered.db
`)
	if err := os.WriteFile("sqlwarden.yaml", content, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}

	if loaded.Config.BootstrapBaseURL != "https://discovered.example.com" {
		t.Fatalf("bootstrapBaseURL = %q", loaded.Config.BootstrapBaseURL)
	}
	if loaded.Config.DB.DSN != "discovered.db" {
		t.Fatalf("db.dsn = %q", loaded.Config.DB.DSN)
	}
}

// chdirTemp moves the test into an empty directory so conventional config file
// discovery cannot pick up a file from the repository.
func chdirTemp(t *testing.T) string {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(cwd); err != nil {
			t.Fatal(err)
		}
	})
	return dir
}

func TestLoadKeepsMainConfigurationKeys(t *testing.T) {
	t.Setenv("HTTP_PORT", "7010")
	t.Setenv("LOG_FORMAT", "text")
	t.Setenv("DB_AUTOMIGRATE", "false")
	t.Setenv("FILES_ROOT_DIR", t.TempDir())
	loaded, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loaded.Config
	if cfg.HTTPPort != 7010 || cfg.Log.Format != LogFormatText || cfg.DB.Automigrate {
		t.Fatalf("env keys not applied: port=%d format=%q automigrate=%v", cfg.HTTPPort, cfg.Log.Format, cfg.DB.Automigrate)
	}
	if got := cfg.ProcessKinds; len(got) != 1 || got[0] != ProcessKindAll {
		t.Fatalf("ProcessKinds = %v, want [all]", got)
	}
}

func TestLoadExposesPositionalArguments(t *testing.T) {
	loaded, err := Load([]string{"--http-port", "7000", "migrate"})
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Args) != 1 || loaded.Args[0] != "migrate" {
		t.Fatalf("Args = %v, want [migrate]", loaded.Args)
	}
}

func TestLoadProfileAndTrustedProxiesFromEnv(t *testing.T) {
	t.Setenv("PROFILE", "desktop")
	t.Setenv("SERVER_TRUSTED_PROXIES", "10.0.0.0/8,127.0.0.1")

	loaded, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loaded.Config
	if cfg.Profile != "desktop" {
		t.Fatalf("profile = %q", cfg.Profile)
	}
	want := []string{"10.0.0.0/8", "127.0.0.1"}
	if len(cfg.Server.TrustedProxies) != 2 || cfg.Server.TrustedProxies[0] != want[0] || cfg.Server.TrustedProxies[1] != want[1] {
		t.Fatalf("trusted proxies = %v", cfg.Server.TrustedProxies)
	}
}

func TestLoadIgnoresRemovedModeKeysInFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("access_mode: single_user\ndeployment_mode: desktop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load([]string{"--config", path})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Config.Profile != ProfileServer {
		t.Fatalf("profile = %q, want %q", loaded.Config.Profile, ProfileServer)
	}
}
