package architecture

import (
	"go/ast"
	"go/token"
	"path"
	"testing"
)

// defaultLoggerAllowed names the packages that may read the process-wide slog
// default, each with the reason.
var defaultLoggerAllowed = map[string]string{
	"internal/credentials/credentialstest": "the contract suite captures the default logger and restores it",
}

// TestComponentsDoNotFallBackToTheDefaultLogger keeps components on their
// injected logger. A nil logger falls back to slog.New(slog.DiscardHandler) so
// library code never writes through a global it does not own.
func TestComponentsDoNotFallBackToTheDefaultLogger(t *testing.T) {
	used := map[string]bool{}
	walkProductionGo(t, func(_ string, rel string, file *ast.File, fset *token.FileSet) {
		slogName := ""
		for _, imported := range file.Imports {
			if imported.Path.Value != `"log/slog"` {
				continue
			}
			slogName = "slog"
			if imported.Name != nil {
				slogName = imported.Name.Name
			}
		}
		if slogName == "" {
			return
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "Default" {
				return true
			}
			if pkg, ok := selector.X.(*ast.Ident); ok && pkg.Name == slogName {
				if _, allowed := defaultLoggerAllowed[path.Dir(rel)]; allowed {
					used[path.Dir(rel)] = true
					return true
				}
				t.Errorf("%s:%d calls slog.Default(); use the injected logger or slog.New(slog.DiscardHandler)", rel, fset.Position(call.Pos()).Line)
			}
			return true
		})
	})
	for pkg := range defaultLoggerAllowed {
		if !used[pkg] {
			t.Errorf("defaultLoggerAllowed lists %s, which no longer calls slog.Default(); remove it", pkg)
		}
	}
}
