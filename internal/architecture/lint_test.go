package architecture

import (
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const funlenFixtures = "internal/architecture/testdata/funlen"

// TestFuncLengthLintRules checks that 80 lines and 50 statements pass, that one
// more of either fails, also in a method of a test file, and that only a named,
// explained and needed directive suppresses a finding.
func TestFuncLengthLintRules(t *testing.T) {
	want := []string{
		"directives.go: directive `//nolint // no linter is named` should mention specific linter such as `//nolint:my-linter`",
		"directives.go: directive `//nolint:funlen // the function is short, so nothing is suppressed` is unused for linter \"funlen\"",
		"directives.go: directive `//nolint:funlen` should provide explanation such as `//nolint:funlen // this is why`",
		"limits.go: Function 'lines81' is too long (81 > 80)",
		"limits.go: Function 'statements51' has too many statements (51 > 50)",
		"method_test.go: Function 'TestOversized' has too many statements (51 > 50)",
	}
	assertFindings(t, lintFindings(t, funlenFixtures, "funlen,nolintlint"), want)
}

// TestNoFileWideNolint rejects a nolint directive that applies to a whole file.
// The linter accepts one if it names a linter and has an explanation.
func TestNoFileWideNolint(t *testing.T) {
	root := repoRoot(t)
	err := walkGoFiles(root, func(path string) error {
		found, err := hasFileWideNolint(path)
		if found {
			t.Errorf("%s has a file-wide nolint directive; put it on the declaration that needs it", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]bool{"filewide/filewide.go": true, "directives.go": false} {
		found, err := hasFileWideNolint(filepath.Join(root, funlenFixtures, name))
		if err != nil {
			t.Fatal(err)
		}
		if found != want {
			t.Errorf("fixture %s: file-wide directive found = %v, want %v", name, found, want)
		}
	}
}

func hasFileWideNolint(path string) (bool, error) {
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, path, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return false, err
	}
	packageLine := files.Position(file.Package).Line
	for _, group := range file.Comments {
		for _, comment := range group.List {
			text := strings.TrimSpace(strings.TrimPrefix(comment.Text, "//"))
			if files.Position(comment.Pos()).Line <= packageLine && strings.HasPrefix(text, "nolint") {
				return true, nil
			}
		}
	}
	return false, nil
}

// lintFindings runs the linter named by SQLWARDEN_GOLANGCI_LINT, with the
// repository configuration but only the given rules, on the packages below dir.
// It returns "file: message" with paths relative to dir. `make lint/go` sets the
// variable to the pinned version, so a changed configuration or linter that no
// longer finds the violations in a fixture fails there. Without the variable,
// it skips the test.
func lintFindings(t *testing.T, dir, linters string) []string {
	t.Helper()
	linter := strings.Fields(os.Getenv("SQLWARDEN_GOLANGCI_LINT"))
	if len(linter) == 0 {
		t.Skip("SQLWARDEN_GOLANGCI_LINT is not set; run make lint/go")
	}
	args := append(linter[1:], "run", "--enable-only", linters,
		"--output.json.path", "stdout", "--show-stats=false", "./"+dir+"/...")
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
		file := strings.TrimPrefix(filepath.ToSlash(issue.Pos.Filename), dir+"/")
		got = append(got, file+": "+issue.Text)
	}
	return got
}
