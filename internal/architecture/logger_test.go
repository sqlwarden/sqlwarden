package architecture

import (
	"go/ast"
	"go/token"
	"strings"
	"testing"
)

// defaultLoggerAllowed names production paths that may read the process-wide
// slog default. Entry points install it; contract suites capture and restore it.
var defaultLoggerAllowed = []string{
	"cmd/",
	"internal/credentials/credentialstest/",
}

// TestComponentsDoNotFallBackToTheDefaultLogger keeps components on their
// injected logger. A nil logger falls back to slog.New(slog.DiscardHandler) so
// library code never writes through a global it does not own.
func TestComponentsDoNotFallBackToTheDefaultLogger(t *testing.T) {
	walkProductionGo(t, func(_ string, rel string, file *ast.File, fset *token.FileSet) {
		for _, prefix := range defaultLoggerAllowed {
			if strings.HasPrefix(rel, prefix) {
				return
			}
		}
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
				t.Errorf("%s:%d calls slog.Default(); use the injected logger or slog.New(slog.DiscardHandler)", rel, fset.Position(call.Pos()).Line)
			}
			return true
		})
	})
}
