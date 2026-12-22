package architecture

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

const docFixtures = "internal/architecture/testdata/godoc"

// TestDocCommentsOutsideTheLinterRule checks the exported identifiers that the
// revive rule "exported" in .golangci.yml skips. It parses files without
// evaluating build constraints, so one run covers every edition.
func TestDocCommentsOutsideTheLinterRule(t *testing.T) {
	root := repoRoot(t)
	for _, finding := range docGaps(t, root, root) {
		t.Errorf("%s", finding)
	}
}

func TestDocGapFixtures(t *testing.T) {
	root := repoRoot(t)
	want := []string{
		"cmd/main.go: Undocumented has no comment",
		"lib/helpers_test.go: HelperType has no comment",
		"lib/helpers_test.go: HelperType.Close has no comment",
		"lib/helpers_test.go: HelperType.Reset has no comment",
		"lib/helpers_test.go: HelperValue has no comment",
		"lib/helpers_test.go: Testimony has no comment",
		"lib/helpers_test.go: UndocumentedHelper has no comment",
		"lib/helpers_test.go: the comment on WrongPrefixHelper must start with its name",
		"lib/invalid.go: Sink.Error has no comment",
		"lib/invalid.go: Sink.Write has no comment",
	}
	assertFindings(t, docGaps(t, filepath.Join(root, docFixtures), filepath.Join(root, docFixtures)), want)
}

// TestDocLintRules runs the linter named by SQLWARDEN_GOLANGCI_LINT, with the
// repository configuration, on the same fixtures. `make lint/go` sets the
// variable to the pinned version, so a changed configuration or linter that no
// longer finds these declarations fails there.
func TestDocLintRules(t *testing.T) {
	linter := strings.Fields(os.Getenv("SQLWARDEN_GOLANGCI_LINT"))
	if len(linter) == 0 {
		t.Skip("SQLWARDEN_GOLANGCI_LINT is not set; run make lint/go")
	}
	args := append(linter[1:], "run", "--enable-only", "revive",
		"--output.json.path", "stdout", "--show-stats=false", "./"+docFixtures+"/...")
	cmd := exec.CommandContext(t.Context(), linter[0], args...)
	cmd.Dir = repoRoot(t)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	var report struct {
		Issues []struct {
			Text string
			Pos  struct{ Filename string }
		}
	}
	if err := json.Unmarshal(output, &report); err != nil {
		t.Fatalf("decode linter report: %v\n%s", err, stderr.String())
	}
	var got []string
	for _, issue := range report.Issues {
		file := strings.TrimPrefix(filepath.ToSlash(issue.Pos.Filename), docFixtures+"/")
		got = append(got, file+": "+issue.Text)
	}
	want := []string{
		"lib/invalid.go: exported: comment on exported function WrongPrefix should be of the form \"WrongPrefix ...\"",
		"lib/invalid.go: exported: exported const GroupFirst should have comment (or a comment on this block) or be unexported",
		"lib/invalid.go: exported: exported function Undocumented should have comment or be unexported",
		"lib/invalid.go: exported: exported method First.Close should have comment or be unexported",
		"lib/invalid.go: exported: exported method Second.Close should have comment or be unexported",
		"lib/invalid.go: exported: exported method secret.Close should have comment or be unexported",
		"lib/invalid.go: exported: exported type Embedding should have comment or be unexported",
		"lib/invalid.go: exported: exported type GroupType should have comment or be unexported",
		"lib/invalid.go: exported: public interface method Embedding.Get should be commented",
	}
	assertFindings(t, got, want)
}

func assertFindings(t *testing.T, got, want []string) {
	t.Helper()
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// docGaps returns the documentation findings of the Go files below dir that the
// linter rule does not report, with paths relative to base.
func docGaps(t *testing.T, dir, base string) []string {
	t.Helper()
	var findings []string
	err := walkGoFiles(dir, func(path string) error {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		if ast.IsGenerated(file) {
			return nil
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		skippedFile := strings.HasSuffix(path, "_test.go") || file.Name.Name == "main"
		for _, finding := range fileDocGaps(file, skippedFile) {
			findings = append(findings, filepath.ToSlash(rel)+": "+finding)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return findings
}

// fileDocGaps checks every exported identifier of a file that the linter
// skips as a whole, and otherwise only the methods whose names it exempts. In
// skipped files a method counts only when its receiver type is exported too: a
// private fake implements an interface that is documented where it is declared.
func fileDocGaps(file *ast.File, skippedFile bool) []string {
	var findings []string
	check := func(name, label string, docs ...*ast.CommentGroup) {
		if !ast.IsExported(name) {
			return
		}
		if finding := docFinding(name, label, docs...); finding != "" {
			findings = append(findings, finding)
		}
	}
	for _, declaration := range file.Decls {
		switch decl := declaration.(type) {
		case *ast.FuncDecl:
			name := decl.Name.Name
			if decl.Recv == nil {
				if skippedFile && !isTestEntrypoint(name) {
					check(name, name, decl.Doc)
				}
				continue
			}
			receiver := receiverName(decl.Recv.List[0].Type)
			if skippedFile && ast.IsExported(receiver) && !implementsStandardContract(decl) ||
				!skippedFile && lintExemptMethods[name] != "" && !implementsStandardContract(decl) {
				check(name, receiver+"."+name, decl.Doc)
			}
		case *ast.GenDecl:
			if !skippedFile {
				continue
			}
			for _, spec := range decl.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					check(spec.Name.Name, spec.Name.Name, spec.Doc, decl.Doc)
				case *ast.ValueSpec:
					if spec.Doc != nil || decl.Doc != nil {
						continue
					}
					for _, name := range spec.Names {
						check(name.Name, name.Name)
					}
				}
			}
		}
	}
	return findings
}

func docFinding(name, label string, docs ...*ast.CommentGroup) string {
	for _, doc := range docs {
		if doc.Text() == "" {
			continue
		}
		text := doc.Text()
		for _, article := range []string{"A ", "An ", "The "} {
			text = strings.TrimPrefix(text, article)
		}
		rest, found := strings.CutPrefix(text, name)
		next, _ := utf8.DecodeRuneInString(rest)
		if !found || unicode.IsLetter(next) || unicode.IsDigit(next) {
			return "the comment on " + label + " must start with its name"
		}
		return ""
	}
	return label + " has no comment"
}

// lintExemptMethods maps the method names that the linter rule never checks to
// the standard library signature the exemption is meant for.
var lintExemptMethods = map[string]string{
	"Error":     "func() string",
	"Read":      "func([]byte) (int, error)",
	"ServeHTTP": "func(http.ResponseWriter, *http.Request)",
	"String":    "func() string",
	"Unwrap":    "func() error",
	"Write":     "func([]byte) (int, error)",
}

// implementsStandardContract reports whether the method has one of those
// signatures. Its contract is then documented in the standard library.
func implementsStandardContract(decl *ast.FuncDecl) bool {
	signature, exempt := lintExemptMethods[decl.Name.Name]
	if !exempt {
		return false
	}
	got := "func(" + strings.Join(fieldTypes(decl.Type.Params), ", ") + ")"
	switch results := fieldTypes(decl.Type.Results); len(results) {
	case 0:
	case 1:
		got += " " + results[0]
	default:
		got += " (" + strings.Join(results, ", ") + ")"
	}
	return got == signature || decl.Name.Name == "Unwrap" && got == "func() []error"
}

// fieldTypes returns the type of every parameter, repeated for parameters that
// share one.
func fieldTypes(fields *ast.FieldList) []string {
	if fields == nil {
		return nil
	}
	var out []string
	for _, field := range fields.List {
		for range max(1, len(field.Names)) {
			out = append(out, types.ExprString(field.Type))
		}
	}
	return out
}

// isTestEntrypoint reports whether go test runs a function with this name.
func isTestEntrypoint(name string) bool {
	for _, prefix := range []string{"Test", "Benchmark", "Fuzz", "Example"} {
		if rest, ok := strings.CutPrefix(name, prefix); ok {
			first, _ := utf8.DecodeRuneInString(rest)
			return rest == "" || !unicode.IsLower(first)
		}
	}
	return false
}
