package architecture

import (
	"go/ast"
	"go/token"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestServicesDoNotImportTransportResponses keeps HTTP envelope types out of
// service and store signatures. Services return domain types and errors; web
// owns the response encoding.
func TestServicesDoNotImportTransportResponses(t *testing.T) {
	walkProductionGo(t, func(_ string, rel string, file *ast.File, _ *token.FileSet) {
		owner := internalOwner(rel)
		if !authzServicePackages[owner] && owner != "services" {
			return
		}
		for _, imported := range file.Imports {
			path, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if path == "github.com/sqlwarden/internal/web/response" {
				t.Errorf("%s imports internal/web/response; services and their store ports return domain types", rel)
			}
		}
	})
}

// TestPolicyEvaluatorIsCalledOnlyThroughTheRequirer keeps every permission
// check on the Requirer, which applies org membership, the principal ceiling
// and org binding, and denial recording. Only access, which implements the
// evaluator, edition, which composes it, and the edition contract suite call
// Can on an evaluator. Other packages under edition, such as community, are
// not exempt. The check is syntactic: a Can call elsewhere must be made on a
// value named Requirer or returned by a requirer() accessor.
func TestPolicyEvaluatorIsCalledOnlyThroughTheRequirer(t *testing.T) {
	walkProductionGo(t, func(_ string, rel string, file *ast.File, fset *token.FileSet) {
		dir := path.Dir(rel)
		if internalOwner(rel) == "access" || dir == "internal/edition" || dir == "internal/edition/editiontest" {
			return
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "Can" {
				return true
			}
			if !isRequirerExpr(selector.X) {
				t.Errorf("%s:%d calls Can on %s; authorize through access.Requirer", rel, fset.Position(call.Pos()).Line, exprName(selector.X))
			}
			return true
		})
	})
}

// TestOperationsBeginOnlyInReadingServices limits who may reuse loaded
// authorization facts. Transport and background work span several operations, and
// services that change roles or memberships must check against fresh facts.
func TestOperationsBeginOnlyInReadingServices(t *testing.T) {
	allowed := map[string]bool{"internal/access": true, "internal/catalog": true, "internal/query": true}
	walkProductionGo(t, func(_ string, rel string, file *ast.File, fset *token.FileSet) {
		dir := path.Dir(rel)
		if allowed[dir] {
			return
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if selector, ok := node.(*ast.SelectorExpr); ok && selector.Sel.Name == "BeginOperation" {
				t.Errorf("%s:%d begins an authorization operation; only %v may", rel, fset.Position(selector.Pos()).Line, slices.Sorted(maps.Keys(allowed)))
			}
			return true
		})
	})
}

// TestAccessErrorsAreMappedOnlyBySharedServiceError keeps the 403 and 404
// envelopes for access.ErrForbidden and access.ErrNotFound in one place.
// Domain mappers fall back to serviceError instead of matching them again.
func TestAccessErrorsAreMappedOnlyBySharedServiceError(t *testing.T) {
	walkWebProductionGo(t, func(rel string, file *ast.File, fset *token.FileSet) {
		accessName := importName(file, "github.com/sqlwarden/internal/access", "access")
		if accessName == "" {
			return
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Name.Name == "sharedServiceError" {
				continue
			}
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				selector, ok := node.(*ast.SelectorExpr)
				if !ok || (selector.Sel.Name != "ErrForbidden" && selector.Sel.Name != "ErrNotFound") {
					return true
				}
				if pkg, ok := selector.X.(*ast.Ident); ok && pkg.Name == accessName {
					t.Errorf("%s:%d %s matches access.%s; let serviceError map access errors", rel, fset.Position(selector.Pos()).Line, fn.Name.Name, selector.Sel.Name)
				}
				return true
			})
		}
	})
}

// TestHandlersResolveThePrincipalBeforeDecoding enforces the principal-first
// handler order: a handler that needs a principal fetches it before it reads
// the request body or list query, so an unauthenticated caller never learns
// whether its input was well formed.
func TestHandlersResolveThePrincipalBeforeDecoding(t *testing.T) {
	walkWebProductionGo(t, func(rel string, file *ast.File, fset *token.FileSet) {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Recv == nil {
				continue
			}
			principalAt, inputAt := token.NoPos, token.NoPos
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				name := callName(call)
				switch {
				case name == "requestPrincipal" && principalAt == token.NoPos:
					principalAt = call.Pos()
				case (name == "DecodeJSON" || name == "readListQuery") && inputAt == token.NoPos:
					inputAt = call.Pos()
				}
				return true
			})
			if principalAt != token.NoPos && inputAt != token.NoPos && inputAt < principalAt {
				t.Errorf("%s:%d %s reads request input before requestPrincipal", rel, fset.Position(inputAt).Line, fn.Name.Name)
			}
		}
	})
}

func internalOwner(rel string) string {
	parts := strings.Split(rel, "/")
	if len(parts) > 1 && parts[0] == "internal" {
		return parts[1]
	}
	return ""
}

func importName(file *ast.File, path, defaultName string) string {
	for _, imported := range file.Imports {
		if imported.Path.Value != strconv.Quote(path) {
			continue
		}
		if imported.Name != nil {
			return imported.Name.Name
		}
		return defaultName
	}
	return ""
}

func isRequirerExpr(expression ast.Expr) bool {
	switch receiver := expression.(type) {
	case *ast.Ident:
		return strings.EqualFold(receiver.Name, "requirer")
	case *ast.SelectorExpr:
		return strings.EqualFold(receiver.Sel.Name, "requirer")
	case *ast.CallExpr:
		return callName(receiver) == "requirer"
	}
	return false
}

func callName(call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return fun.Name
	case *ast.SelectorExpr:
		return fun.Sel.Name
	}
	return ""
}

func exprName(expression ast.Expr) string {
	switch value := expression.(type) {
	case *ast.Ident:
		return value.Name
	case *ast.SelectorExpr:
		return exprName(value.X) + "." + value.Sel.Name
	case *ast.CallExpr:
		return exprName(value.Fun) + "()"
	}
	return "expression"
}
