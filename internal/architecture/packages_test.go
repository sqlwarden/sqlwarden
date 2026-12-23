package architecture

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	architectureDoc = "docs/sqlwarden-architecture.md"
	packageHeading  = "### Go Packages"
	moduleHeading   = "### Go Dependencies"
)

// TestPackageList keeps the one list of Go packages complete. It reads
// directories without evaluating build constraints, so one run covers ee and
// packages that hold only tests.
func TestPackageList(t *testing.T) {
	root := repoRoot(t)
	seen := map[string]bool{}
	err := walkGoFiles(root, func(path string) error {
		rel, err := filepath.Rel(root, filepath.Dir(path))
		seen[filepath.ToSlash(rel)] = true
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var packages []string
	for dir := range seen {
		packages = append(packages, dir)
	}
	reportListGaps(t, packageHeading, packages)
}

// TestDependencyList keeps the list of direct dependencies equal to go.mod.
func TestDependencyList(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	reportListGaps(t, moduleHeading, directDependencies(string(data)))
}

func TestListGaps(t *testing.T) {
	const doc = "# Title\n\n### Go Packages\n\nText.\n\n| Package | Purpose |\n| --- | --- |\n" +
		"| `internal/a` | Does a. |\n| `internal/gone` | Was removed. |\n| `internal/twice` | One. |\n" +
		"| `internal/twice` | Two. |\n| `internal/silent` |  |\n\n### Next\n\n| `internal/elsewhere` | Other table. |\n"
	actual := []string{"internal/a", "internal/new", "internal/twice", "internal/silent"}
	want := []string{
		"internal/gone is listed but does not exist",
		"internal/new is missing",
		"internal/silent has no purpose",
		"internal/twice is listed twice",
	}
	assertFindings(t, listGaps(doc, packageHeading, actual), want)
	assertFindings(t, listGaps("# Title\n", packageHeading, []string{"internal/a"}), []string{"internal/a is missing"})
}

func TestDirectDependencies(t *testing.T) {
	const mod = "module example.com/m\n\ngo 1.26\n\nrequire example.com/single v1.0.0\n\n" +
		"require (\n\texample.com/direct/v2 v2.0.0\n\texample.com/indirect v1.0.0 // indirect\n)\n\n" +
		"replace (\n\texample.com/old v1.0.0 => example.com/new v1.0.0\n)\n"
	assertFindings(t, directDependencies(mod), []string{"example.com/direct/v2", "example.com/single"})
}

func reportListGaps(t *testing.T, heading string, actual []string) {
	t.Helper()
	doc, err := os.ReadFile(filepath.Join(repoRoot(t), architectureDoc))
	if err != nil {
		t.Fatal(err)
	}
	for _, gap := range listGaps(string(doc), heading, actual) {
		t.Errorf("%s, %q: %s", architectureDoc, heading, gap)
	}
}

// listGaps compares the table below heading, whose first column holds a name in
// backquotes and whose second column holds its purpose, with the actual names.
func listGaps(doc, heading string, actual []string) []string {
	var gaps []string
	listed := map[string]bool{}
	_, section, _ := strings.Cut(doc, heading+"\n")
	section, _, _ = strings.Cut(section, "\n#")
	for line := range strings.Lines(section) {
		cells := strings.Split(line, "|")
		if len(cells) < 4 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`") {
			continue
		}
		name := strings.Trim(strings.TrimSpace(cells[1]), "`")
		switch {
		case listed[name]:
			gaps = append(gaps, name+" is listed twice")
		case !slices.Contains(actual, name):
			gaps = append(gaps, name+" is listed but does not exist")
		case strings.TrimSpace(cells[2]) == "":
			gaps = append(gaps, name+" has no purpose")
		}
		listed[name] = true
	}
	for _, name := range actual {
		if !listed[name] {
			gaps = append(gaps, name+" is missing")
		}
	}
	slices.Sort(gaps)
	return gaps
}

// directDependencies returns the modules that the go.mod text mod requires
// without an "// indirect" comment.
func directDependencies(mod string) []string {
	var modules []string
	inBlock := false
	for line := range strings.Lines(mod) {
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0:
			continue
		case len(fields) == 2 && fields[1] == "(":
			inBlock = fields[0] == "require"
			continue
		case fields[0] == ")":
			inBlock = false
			continue
		case fields[0] == "require":
			fields = fields[1:]
		case !inBlock:
			continue
		}
		if !strings.Contains(line, "// indirect") {
			modules = append(modules, fields[0])
		}
	}
	return modules
}
