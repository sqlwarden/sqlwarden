package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"strings"
	"testing"
)

// webDatabaseUseCeiling is the number of .db selector expressions in
// production web code, on any receiver. Every handler goes through a service,
// so it must stay 0. Counting every receiver keeps a renamed or aliased
// application value from hiding direct metadata access.
const webDatabaseUseCeiling = 0

func TestWebDatabaseUseOnlyDecreases(t *testing.T) {
	var uses []string
	walkWebProductionGo(t, func(_ string, file *ast.File, fset *token.FileSet) {
		for _, pos := range databaseUses(file) {
			uses = append(uses, fset.Position(pos).String())
		}
	})
	if len(uses) > webDatabaseUseCeiling {
		t.Fatalf("internal/web has %d .db uses, ceiling is %d; route data access through a service:\n%s", len(uses), webDatabaseUseCeiling, strings.Join(uses, "\n"))
	}
	if len(uses) < webDatabaseUseCeiling {
		t.Fatalf("internal/web has %d .db uses, ceiling is %d; lower webDatabaseUseCeiling to %d", len(uses), webDatabaseUseCeiling, len(uses))
	}
}

func TestWebNeverReferencesServiceInfrastructure(t *testing.T) {
	walkWebProductionGo(t, func(_ string, file *ast.File, fset *token.FileSet) {
		for _, pos := range infrastructureUses(file) {
			t.Errorf("%s: web references services.Infra; infrastructure stays with the composition root", fset.Position(pos))
		}
	})
}

// TestWebWalkCoversSubpackages keeps the two guards above on the whole
// internal/web tree, not only its top directory.
func TestWebWalkCoversSubpackages(t *testing.T) {
	seen := map[string]bool{}
	walkWebProductionGo(t, func(rel string, _ *ast.File, _ *token.FileSet) { seen[path.Dir(rel)] = true })
	if !seen["internal/web"] {
		t.Error("the walk skipped internal/web")
	}
	for pkg := range webSubpackageAllowedImports {
		if !seen[pkg] {
			t.Errorf("the walk skipped %s", pkg)
		}
	}
}

func TestWebUsesAreDetected(t *testing.T) {
	for _, tt := range []struct {
		name, source string
		db, infra    int
	}{
		{"database field", `package web; func f(app *application) { app.db.Ping() }`, 1, 0},
		{"database field on another receiver", `package response; func f(h holder) { use(h.inner.db) }`, 1, 0},
		{"infrastructure", `package web; import "github.com/sqlwarden/internal/services"; var i *services.Infra`, 0, 1},
		{"renamed infrastructure import", `package web; import svc "github.com/sqlwarden/internal/services"; var i svc.Infra`, 0, 1},
		{"service bundle", `package web; import "github.com/sqlwarden/internal/services"; var s *services.Services`, 0, 0},
		{"unrelated names", `package web; import "example.com/services"; var db, i = 1, services.Infra{}`, 0, 0},
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "sample.go", tt.source, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(databaseUses(file)); got != tt.db {
			t.Errorf("%s: databaseUses found %d, want %d", tt.name, got, tt.db)
		}
		if got := len(infrastructureUses(file)); got != tt.infra {
			t.Errorf("%s: infrastructureUses found %d, want %d", tt.name, got, tt.infra)
		}
	}
}

func databaseUses(file *ast.File) []token.Pos {
	return selectorUses(file, func(sel *ast.SelectorExpr) bool { return sel.Sel.Name == "db" })
}

func infrastructureUses(file *ast.File) []token.Pos {
	name := importName(file, modulePrefix+"internal/services", "services")
	if name == "" {
		return nil
	}
	return selectorUses(file, func(sel *ast.SelectorExpr) bool { return isSelector(sel, name, "Infra") })
}

func selectorUses(file *ast.File, match func(*ast.SelectorExpr) bool) []token.Pos {
	var uses []token.Pos
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && match(sel) {
			uses = append(uses, sel.Sel.Pos())
		}
		return true
	})
	return uses
}
