package architecture

import (
	"go/ast"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// authzExemptMethods lists exported Service methods that run without a caller,
// each keyed by package, then "Receiver.Method", with the reason it is safe.
// Everything else on the Service type of every package in
// authzServicePackages must take (ctx, access.Principal).
//
// Other exported receivers (operator adapters such as files.ContentRotator or
// settings.SMTPRotation) are outside the contract: internal/web receives only
// the Service types pinned in bundle_test.go, so they are reachable only from
// the composition root.
var authzExemptMethods = map[string]map[string]string{
	"files": {
		"Service.ReapContentDeletionsOnce": "background reaper with no caller",
		"Service.RunContentDeletionReaper": "background reaper with no caller",
	},
	"exports": {
		"Service.RunJob": "job runner entry point; it derives the owner principal from the stored job input",
	},
	"settings": {
		"Service.Instance":              "instance settings consumed by middleware, startup, and runtime operations before any caller is known",
		"Service.EffectiveForOrg":       "callers outside the settings package pass a nil org and read instance-wide values only; org-scoped reads are made by settings methods that authorize the org first",
		"Service.EffectiveForWorkspace": "limits enforced on the caller's own requests; the owning service has already authorized the workspace",
		"Service.RotateSMTPPassword":    "stage of key rotation; keyrotation.Service authorizes the caller before invoking it",
	},
	"identity": {
		"Service.Register":      "public self-registration; it runs before the caller has an account",
		"Service.Login":         "public sign-in; the submitted credentials are what authenticate the caller",
		"Service.Refresh":       "public token refresh; the refresh token is the credential and there is no access token yet",
		"Service.Logout":        "public logout; the refresh token cookie is the credential, so it works after the access token expired",
		"Service.SignInEnabled": "profile capability checked before the sign-in request is decoded; it reads no account data",
		"Service.StartSession":  "issues a sign-in session for an account another service already verified, such as an accepted invitation",
		"Service.Setup":         "first-run bootstrap; it runs before any account exists and seals itself once an instance administrator exists",
		"Service.SetupStatus":   "public setup state read before anyone can sign in; it reveals only whether setup is done",
	},
	"orgs": {
		"Service.OnSchemaCachePurged": "wires the schema navigator cache observer at startup; it reads no organization data",
		"Service.GetInvitation":       "public invitation lookup; the invitation token is the credential and the caller may be anonymous",
		"Service.AcceptInvitation":    "public invitation acceptance; the invitation token is the credential and the caller may be anonymous or not yet have an account",
	},
}

func TestServiceMethodsTakeContextAndPrincipal(t *testing.T) {
	root := repoRoot(t)
	for pkg, methods := range authzExemptMethods {
		if !authzServicePackages[pkg] {
			t.Errorf("authzExemptMethods lists %q, which is not an authorization service package", pkg)
		}
		for name, reason := range methods {
			if strings.TrimSpace(reason) == "" {
				t.Errorf("exempt method %s.%s needs a reason", pkg, name)
			}
		}
	}
	pkgs := slices.Sorted(maps.Keys(authzServicePackages))
	for _, pkg := range pkgs {
		t.Run(pkg, func(t *testing.T) {
			fset := token.NewFileSet()
			dir := filepath.Join(root, "internal", pkg)
			checked := 0
			seenExempt := map[string]bool{}
			for _, file := range parseProductionDir(t, fset, dir, 0) {
				for _, decl := range file.Decls {
					fn, ok := decl.(*ast.FuncDecl)
					if !ok || fn.Recv == nil || !fn.Name.IsExported() || len(fn.Recv.List) != 1 || receiverName(fn.Recv.List[0].Type) != "Service" {
						continue
					}
					key := "Service." + fn.Name.Name
					if _, exempt := authzExemptMethods[pkg][key]; exempt {
						seenExempt[key] = true
						continue
					}
					checked++
					params := flattenParams(fn.Type.Params)
					if len(params) < 2 || !isSelector(params[0], "context", "Context") || !isSelector(params[1], "access", "Principal") {
						t.Errorf("%s.Service.%s must take (context.Context, access.Principal, ...)", pkg, fn.Name.Name)
					}
				}
			}
			if checked == 0 {
				t.Fatalf("no exported Service methods found in internal/%s", pkg)
			}
			for name := range authzExemptMethods[pkg] {
				if !seenExempt[name] {
					t.Errorf("exempt method %s.%s no longer exists; remove it from authzExemptMethods", pkg, name)
				}
			}
		})
	}
}

func flattenParams(fields *ast.FieldList) []ast.Expr {
	var out []ast.Expr
	if fields == nil {
		return out
	}
	for _, field := range fields.List {
		n := len(field.Names)
		if n == 0 {
			n = 1
		}
		for i := 0; i < n; i++ {
			out = append(out, field.Type)
		}
	}
	return out
}

func isSelector(expr ast.Expr, pkg, name string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	return ok && ident.Name == pkg
}
