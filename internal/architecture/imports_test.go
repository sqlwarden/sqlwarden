package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestForbiddenProductionImports protects application, adapter, edition, and
// process-topology boundaries. Tests are excluded because external-package
// contract tests intentionally compose multiple layers.
func TestForbiddenProductionImports(t *testing.T) {
	repositoryRoot := repoRoot(t)
	fset := token.NewFileSet()

	err := walkProductionFiles(repositoryRoot, func(path string) error {
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(repositoryRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		parts := strings.Split(rel, "/")
		owner := ""
		if len(parts) > 1 && parts[0] == "internal" {
			owner = parts[1]
		}
		processKindLayer := owner == "app" || owner == "web" || parts[0] == "cmd"

		for _, imported := range file.Imports {
			importPath, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				return err
			}
			if parts[0] != "ee" && rel != "cmd/sqlwarden/edition_ee.go" && (importPath == "github.com/sqlwarden/ee" || strings.HasPrefix(importPath, "github.com/sqlwarden/ee/")) {
				t.Errorf("%s imports enterprise implementation %q", rel, importPath)
			}
			if importsWebFromOutside(rel, importPath) {
				t.Errorf("%s imports %q; outside internal/web, only the composition root internal/app may import the HTTP transport", rel, importPath)
			}
			if authzServicePackages[owner] {
				for _, forbidden := range []string{"internal/web", "internal/app", "internal/profile"} {
					full := "github.com/sqlwarden/" + forbidden
					if importPath == full || strings.HasPrefix(importPath, full+"/") {
						t.Errorf("%s imports %q; authorization services must not depend on adapters, the composition root, or profiles", rel, importPath)
					}
				}
			}
			if owner == "services" {
				for _, forbidden := range []string{"internal/web", "internal/app", "internal/profile"} {
					full := "github.com/sqlwarden/" + forbidden
					if importPath == full || strings.HasPrefix(importPath, full+"/") {
						t.Errorf("%s imports %q; the service graph is built below transports, the composition root, and profiles", rel, importPath)
					}
				}
			}
			if owner == "web" {
				for _, forbidden := range webForbiddenImports {
					full := "github.com/sqlwarden/" + forbidden
					if importPath == full || strings.HasPrefix(importPath, full+"/") {
						t.Errorf("%s imports %q; handlers reach metadata, secrets, and engines only through services", rel, importPath)
					}
				}
			}
			if owner == "engine" && (importPath == "github.com/sqlwarden/internal/query" || strings.HasPrefix(importPath, "github.com/sqlwarden/internal/query/")) {
				t.Errorf("%s imports %q; engines report metadata demands and never depend on the query layer that fulfills them", rel, importPath)
			}
			// The trailing slash keeps internal/query/completion.go, the
			// authorized entrypoint, out of the coordinator's rule.
			if strings.HasPrefix(rel, "internal/query/completion/") && strings.HasPrefix(importPath, "github.com/sqlwarden/") &&
				importPath != "github.com/sqlwarden/internal/engine" && !strings.HasPrefix(importPath, "github.com/sqlwarden/internal/engine/") {
				t.Errorf("%s imports %q; the completion coordinator depends only on engine packages, never on sessions, principals, or its parent", rel, importPath)
			}
			if (owner == "files" || owner == "jobs") && (importPath == "github.com/sqlwarden/internal/execution" || strings.HasPrefix(importPath, "github.com/sqlwarden/internal/execution/") || importPath == "github.com/sqlwarden/internal/connection") {
				t.Errorf("%s imports %q; only query, exports, and execution reach live sessions", rel, importPath)
			}
			// credentials adapts stored TLS/SSH documents into the connection
			// package's input types, so it is the only other legitimate importer.
			// Only the execution package itself qualifies: resultstream and the
			// contract suite are handed a driver or a runtime.
			if importPath == "github.com/sqlwarden/internal/connection" && filepath.ToSlash(filepath.Dir(rel)) != "internal/execution" && owner != "credentials" && owner != "connection" {
				t.Errorf("%s imports internal/connection; only internal/execution and internal/credentials may", rel)
			}
			if owner == "profile" && (importPath == "github.com/sqlwarden/internal/database" || strings.HasPrefix(importPath, "github.com/sqlwarden/internal/database/")) {
				t.Errorf("%s imports internal/database; profiles depend on narrow store ports the composition root satisfies", rel)
			}
			if owner == "credentials" && importPath == "github.com/sqlwarden/internal/database" {
				t.Errorf("%s imports internal/database; credentials must depend on metadata ports", rel)
			}
			if processKindLayer && (strings.HasPrefix(importPath, "k8s.io/") || strings.HasPrefix(importPath, "sigs.k8s.io/")) {
				t.Errorf("%s imports Kubernetes API %q; process topology belongs in deployment manifests", rel, importPath)
			}
			if importPath == "github.com/sqlwarden/internal/app" && parts[0] != "cmd" {
				t.Errorf("%s imports the composition root; only cmd/* may", rel)
			}
			if (owner == "platform" || owner == "config") && strings.HasPrefix(importPath, "github.com/sqlwarden/internal/") {
				allowed := owner == "config" && importPath == "github.com/sqlwarden/internal/validator"
				allowed = allowed || owner == "platform" && importPath == "github.com/sqlwarden/internal/platform/version"
				if !allowed {
					t.Errorf("%s imports %q; %s must stay a leaf package", rel, importPath, owner)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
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
