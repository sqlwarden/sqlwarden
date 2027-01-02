package architecture

import (
	"go/ast"
	"go/token"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestForbiddenProductionImports protects application, adapter, edition, and
// process-topology boundaries. Tests are excluded because external-package
// contract tests intentionally compose multiple layers.
func TestForbiddenProductionImports(t *testing.T) {
	walkProductionGo(t, func(_ string, rel string, file *ast.File, _ *token.FileSet) {
		for _, imported := range file.Imports {
			importPath, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			for _, violation := range importViolations(rel, importPath) {
				t.Errorf("%s imports %q; %s", rel, importPath, violation)
			}
		}
	})
}

// importViolations returns the reason for every boundary rule that the
// production file rel breaks by importing importPath.
func importViolations(rel, importPath string) []string {
	var violations []string
	reject := func(reason string) { violations = append(violations, reason) }

	owner := internalOwner(rel)
	command := strings.HasPrefix(rel, "cmd/")
	if owner == "mcp" {
		switch importPath {
		case modulePrefix + "internal/access", modulePrefix + "internal/catalog", modulePrefix + "internal/query", modulePrefix + "internal/identity",
			"github.com/modelcontextprotocol/go-sdk/mcp", "github.com/modelcontextprotocol/go-sdk/jsonrpc":
		default:
			if strings.Contains(strings.SplitN(importPath, "/", 2)[0], ".") || inTree(importPath, "database/sql") {
				reject("MCP transport may import only its services, identity, access and the MCP SDK")
			}
		}
	}
	if inTree(importPath, modulePrefix+"internal/mcp") && owner != "app" && owner != "mcp" {
		reject("only the composition root may import the MCP transport")
	}
	if (command || owner == "app" || owner == "web") && (strings.HasPrefix(importPath, "k8s.io/") || strings.HasPrefix(importPath, "sigs.k8s.io/")) {
		reject("process topology belongs in deployment manifests, not in Kubernetes API calls")
	}
	pkg, ok := strings.CutPrefix(importPath, modulePrefix)
	if !ok {
		return violations
	}

	if inTree(pkg, "ee") && !strings.HasPrefix(rel, "ee/") && rel != "cmd/sqlwarden/edition_ee.go" {
		reject("community code never imports the enterprise implementation")
	}
	if inTree(pkg, "internal/app") && !command {
		reject("only cmd/* may import the composition root")
	}
	if importsWebFromOutside(rel, importPath) {
		reject("outside internal/web, only the composition root internal/app may import the HTTP transport")
	}
	if authzServicePackages[owner] && inTree(pkg, "internal/web", "internal/app", "internal/profile") {
		reject("authorization services must not depend on adapters, the composition root, or profiles")
	}
	if owner == "services" && inTree(pkg, "internal/web", "internal/app", "internal/profile") {
		reject("the service graph is built below transports, the composition root, and profiles")
	}
	if owner == "web" && inTree(pkg, webForbiddenImports...) {
		reject("handlers reach metadata, secrets, and engines only through services")
	}
	if owner == "engine" && inTree(pkg, "internal/query") {
		reject("engines report metadata demands and never depend on the query layer that fulfills them")
	}
	// The trailing slash keeps internal/query/completion.go, the authorized
	// entrypoint, out of the coordinator's rule.
	if strings.HasPrefix(rel, "internal/query/completion/") && !inTree(pkg, "internal/engine") {
		reject("the completion coordinator depends only on engine packages, never on database sessions, principals, or its parent")
	}
	if (owner == "files" || owner == "jobs") && inTree(pkg, "internal/execution", "internal/connection") {
		reject("only query, exports, and execution reach database sessions")
	}
	// credentials adapts stored TLS/SSH documents into the connection
	// package's input types, so it is the only other legitimate importer.
	// Only the execution package itself qualifies: resultstream and the
	// contract suite are handed a driver or a runtime.
	if inTree(pkg, "internal/connection") && path.Dir(rel) != "internal/execution" && owner != "credentials" && owner != "connection" {
		reject("only internal/execution and internal/credentials may import the database session package")
	}
	if owner == "profile" && inTree(pkg, "internal/database") {
		reject("profiles depend on narrow store ports the composition root satisfies")
	}
	if owner == "credentials" && inTree(pkg, "internal/database") {
		reject("credentials must depend on metadata ports")
	}
	if owner == "platform" && inTree(pkg, "internal") && pkg != "internal/platform/version" {
		reject("platform packages are infrastructure and must not depend on application packages")
	}
	if owner == "config" && inTree(pkg, "internal") && pkg != "internal/validator" {
		reject("config must stay a leaf package")
	}
	if sharedLeafPackages[owner] {
		reject("packages shared by several domains must not depend on any of them")
	}
	return violations
}

// inTree reports whether the module-relative package path is one of roots or
// lies below one of them.
func inTree(pkg string, roots ...string) bool {
	for _, root := range roots {
		if pkg == root || strings.HasPrefix(pkg, root+"/") {
			return true
		}
	}
	return false
}

// TestImportViolations feeds each boundary rule an import it must reject and
// the closest imports it must allow. Every named package must exist, so moving
// a package fails here instead of leaving a rule that matches nothing.
func TestImportViolations(t *testing.T) {
	root := repoRoot(t)
	for _, tt := range importSamples() {
		for _, pkg := range []string{path.Dir(tt.rel), tt.imported} {
			if files, err := filepath.Glob(filepath.Join(root, pkg, "*.go")); err != nil || len(files) == 0 {
				t.Errorf("sample package %s does not exist; update the rule and sample that name it (%v)", pkg, err)
			}
		}
		got := importViolations(tt.rel, modulePrefix+tt.imported)
		if tt.reason == "" {
			if len(got) != 0 {
				t.Errorf("importViolations(%q, %q) = %q, want none", tt.rel, tt.imported, got)
			}
			continue
		}
		if !slices.ContainsFunc(got, func(reason string) bool { return strings.Contains(reason, tt.reason) }) {
			t.Errorf("importViolations(%q, %q) = %q, want a reason containing %q", tt.rel, tt.imported, got, tt.reason)
		}
	}

	for _, rel := range []string{"cmd/sqlwarden/main.go", "internal/app/build.go", "internal/web/app.go"} {
		for _, imported := range []string{"k8s.io/client-go/kubernetes", "sigs.k8s.io/controller-runtime"} {
			if len(importViolations(rel, imported)) == 0 {
				t.Errorf("importViolations(%q, %q) found nothing, want a rejected Kubernetes import", rel, imported)
			}
		}
	}
}

// importSample is an import and part of the reason for its rejection. An empty
// reason marks an allowed import.
type importSample struct{ rel, imported, reason string }

func importSamples() []importSample {
	samples := []importSample{
		{"internal/app/build.go", "ee", "enterprise implementation"},
		{"internal/edition/community/community.go", "ee", "enterprise implementation"},
		{"cmd/sqlwarden/main.go", "ee/assets", "enterprise implementation"},
		{"internal/web/app.go", "internal/app", "composition root"},
		{"internal/mcp/http.go", "internal/web", "MCP transport"},
		{"internal/mcp/http.go", "internal/database", "MCP transport"},
		{"internal/mcp/http.go", "internal/credentials", "MCP transport"},
		{"internal/mcp/http.go", "internal/engine", "MCP transport"},
		{"internal/mcp/http.go", "internal/execution", "MCP transport"},
		{"internal/mcp/http.go", "internal/connection", "MCP transport"},
		{"internal/catalog/delegated_list.go", "internal/mcp", "MCP transport"},
		{"internal/app/build.go", "internal/mcp", ""},
		{"ee/enterprise.go", "internal/app", "composition root"},
		{"internal/execution/local.go", "internal/web/response", "HTTP transport"},
		{"internal/database/orgs.go", "internal/web/request", "HTTP transport"},
		{"internal/pagination/pagination.go", "internal/web/clientip", "HTTP transport"},
		{"internal/engine/engines/postgres/driver.go", "internal/query", "query layer"},
		{"internal/engine/completion/core/postgres/completer.go", "internal/query/completion", "query layer"},
		{"internal/query/completion/coordinator.go", "internal/query", "completion coordinator"},
		{"internal/query/completion/coordinator.go", "internal/access", "completion coordinator"},
		{"internal/query/completion/coordinator.go", "internal/schema", "completion coordinator"},
		{"internal/files/service.go", "internal/execution", "reach database sessions"},
		{"internal/files/filestore/local.go", "internal/execution/resultstream", "reach database sessions"},
		{"internal/jobs/service.go", "internal/execution/resultstream", "reach database sessions"},
		{"internal/jobs/service.go", "internal/connection", "reach database sessions"},
		{"internal/query/service.go", "internal/connection", "import the database session package"},
		{"internal/exports/service.go", "internal/connection", "import the database session package"},
		{"internal/execution/resultstream/csv.go", "internal/connection", "import the database session package"},
		{"internal/profile/desktop/desktop.go", "internal/database", "store ports"},
		{"internal/credentials/provider.go", "internal/database", "metadata ports"},
		{"internal/platform/encrypt/keyring.go", "internal/credentials", "platform packages"},
		{"internal/platform/smtp/mailer.go", "internal/settings", "platform packages"},
		{"internal/platform/observability/logger.go", "internal/access", "platform packages"},
		{"internal/platform/version/version.go", "internal/pagination", "platform packages"},
		{"internal/config/load.go", "internal/platform/version", "config must stay a leaf"},

		{"cmd/sqlwarden/edition_ee.go", "ee", ""},
		{"ee/enterprise.go", "ee/assets", ""},
		{"cmd/sqlwarden/main.go", "internal/app", ""},
		{"internal/app/build.go", "internal/web", ""},
		{"internal/web/app.go", "internal/web/clientip", ""},
		{"internal/web/response/json.go", "internal/pagination", ""},
		{"internal/web/handlers.go", "internal/query", ""},
		{"internal/query/completion.go", "internal/query/completion", ""},
		{"internal/query/completion/coordinator.go", "internal/engine/metadata", ""},
		{"internal/engine/engines/postgres/driver.go", "internal/engine/result", ""},
		{"internal/execution/local.go", "internal/connection", ""},
		{"internal/execution/local.go", "internal/execution/resultstream", ""},
		{"internal/credentials/credentials.go", "internal/connection", ""},
		{"internal/exports/service.go", "internal/execution/resultstream", ""},
		{"internal/files/service.go", "internal/files/filestore", ""},
		{"internal/platform/observability/logger.go", "internal/platform/version", ""},
		{"internal/platform/smtp/mailer.go", "assets", ""},
		{"internal/config/validate.go", "internal/validator", ""},
		{"internal/orgs/service.go", "internal/pagination", ""},
	}
	for owner := range authzServicePackages {
		for _, imported := range []string{"internal/web", "internal/web/response", "internal/app", "internal/profile", "internal/profile/server"} {
			samples = append(samples, importSample{"internal/" + owner + "/service.go", imported, "authorization services"})
		}
	}
	for _, imported := range []string{"internal/web", "internal/web/response", "internal/app", "internal/profile"} {
		samples = append(samples, importSample{"internal/services/services.go", imported, "service graph"})
	}
	for _, imported := range append([]string{"internal/database/databasetest", "internal/engine/result", "internal/engine/engines/postgres"}, webForbiddenImports...) {
		for _, rel := range []string{"internal/web/handlers.go", "internal/web/request/json.go"} {
			samples = append(samples, importSample{rel, imported, "only through services"})
		}
	}
	for owner := range sharedLeafPackages {
		for _, imported := range []string{"internal/access", "internal/database", "internal/platform/observability"} {
			samples = append(samples, importSample{"internal/" + owner + "/shared.go", imported, "shared by several domains"})
		}
	}
	return samples
}

func TestImportsWebFromOutside(t *testing.T) {
	for _, tt := range []struct {
		rel, imported string
		want          bool
	}{
		{"internal/execution/runtime.go", "github.com/sqlwarden/internal/web", true},
		{"internal/edition/edition.go", "github.com/sqlwarden/internal/web/request", true},
		{"internal/orgs/service.go", "github.com/sqlwarden/internal/web/response", true},
		{"internal/platform/observability/logger.go", "github.com/sqlwarden/internal/web/clientip", true},
		{"internal/webhooks/sender.go", "github.com/sqlwarden/internal/web/response", true},
		{"cmd/sqlwarden/main.go", "github.com/sqlwarden/internal/web", true},
		{"ee/enterprise.go", "github.com/sqlwarden/internal/web/response", true},
		{"internal/app/app.go", "github.com/sqlwarden/internal/web", false},
		{"internal/web/app.go", "github.com/sqlwarden/internal/web/response", false},
		{"internal/orgs/service.go", "github.com/sqlwarden/internal/webhooks", false},
	} {
		if got := importsWebFromOutside(tt.rel, tt.imported); got != tt.want {
			t.Errorf("importsWebFromOutside(%q, %q) = %v, want %v", tt.rel, tt.imported, got, tt.want)
		}
	}
}

// importsWebFromOutside reports whether the production file rel imports
// internal/web or one of its subpackages from outside that tree. Only
// internal/app, which builds the HTTP process kind, may do so.
func importsWebFromOutside(rel, importPath string) bool {
	pkg, ok := strings.CutPrefix(importPath, modulePrefix)
	if !ok || (pkg != "internal/web" && !strings.HasPrefix(pkg, "internal/web/")) {
		return false
	}
	return path.Dir(rel) != "internal/app" && !strings.HasPrefix(rel, "internal/web/")
}

// TestProductionDoesNotImportTestSupport keeps test helpers and contract
// suites, which link the testing package, out of shipped binaries.
func TestProductionDoesNotImportTestSupport(t *testing.T) {
	walkProductionGo(t, func(_ string, rel string, file *ast.File, _ *token.FileSet) {
		for _, imported := range file.Imports {
			importPath, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if importsTestSupport(rel, importPath) {
				t.Errorf("%s imports test support %q; only tests and other test support packages may", rel, importPath)
			}
		}
	})
}

func TestImportsTestSupport(t *testing.T) {
	for _, tt := range []struct {
		rel, imported string
		want          bool
	}{
		{"internal/query/service.go", "github.com/sqlwarden/internal/assert", true},
		{"internal/files/service.go", "github.com/sqlwarden/internal/database/databasetest", true},
		{"internal/access/requirer.go", "github.com/sqlwarden/internal/access/accesstest", true},
		{"internal/edition/community/community.go", "github.com/sqlwarden/internal/edition/editiontest", true},
		{"cmd/sqlwarden/main.go", "github.com/sqlwarden/internal/assert", true},
		{"ee/enterprise.go", "github.com/sqlwarden/internal/edition/editiontest", true},
		{"internal/engine/enginetest/suite.go", "github.com/sqlwarden/internal/engine/metadata/metadatatest", false},
		{"internal/schema/schematest/live.go", "github.com/sqlwarden/internal/assert", false},
		{"internal/files/service.go", "github.com/sqlwarden/internal/database", false},
		{"internal/web/server.go", "net/http/httptest", false},
	} {
		if got := importsTestSupport(tt.rel, tt.imported); got != tt.want {
			t.Errorf("importsTestSupport(%q, %q) = %v, want %v", tt.rel, tt.imported, got, tt.want)
		}
	}
}

// importsTestSupport reports whether the production file rel, which is not
// itself test support, imports a test support package of this module.
func importsTestSupport(rel, importPath string) bool {
	pkg, ok := strings.CutPrefix(importPath, modulePrefix)
	return ok && isTestSupport(pkg) && !isTestSupport(path.Dir(rel))
}

// isTestSupport reports whether the module-relative package path is
// internal/assert or lies in a directory named with the "test" suffix, the
// convention for test support packages (accesstest, databasetest).
func isTestSupport(pkg string) bool {
	for _, segment := range strings.Split(pkg, "/") {
		if strings.HasSuffix(segment, "test") {
			return true
		}
	}
	return pkg == "internal/assert"
}

// authzServicePackages own the authorization decisions for their resources.
var authzServicePackages = map[string]bool{"query": true, "catalog": true, "files": true, "exports": true, "jobs": true, "settings": true, "orgs": true, "rbac": true, "identity": true, "keyrotation": true}

// sharedLeafPackages are top-level packages that several unrelated domains use.
// They import nothing from this module, so sharing one never couples its users
// to each other.
var sharedLeafPackages = map[string]bool{"pagination": true, "password": true, "revocation": true, "token": true, "validator": true}

// webForbiddenImports are the packages production web code must not import,
// each also banning its subpackages. Service packages own type aliases for
// the metadata and engine types handlers encode, so handlers never need these.
var webForbiddenImports = []string{
	"internal/database",
	"internal/platform/encrypt",
	"internal/connection",
	"internal/engine",
	"internal/schema",
	"internal/query/completion",
}

func repoRoot(t *testing.T) string {
	t.Helper()
	return filepath.Clean(filepath.Join(packageDir(t), "..", ".."))
}

func packageDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve architecture package directory")
	}
	return filepath.Dir(file)
}
