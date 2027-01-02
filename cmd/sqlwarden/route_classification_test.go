package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/sqlwarden/internal/app"
	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/edition"
	"github.com/sqlwarden/internal/edition/community"
)

const (
	apiSupportDoc  = "../../docs/api-support.md"
	enterpriseRoot = "/api/v1/ee"
)

// TestRouteClassificationMatchesServer compares the routes of the server this build
// starts with the class tables in docs/api-support.md. The test needs both
// build tags: only the enterprise build can see enterprise module routes.
//
//	go test ./cmd/sqlwarden -run RouteClass
//	go test -tags enterprise ./cmd/sqlwarden -run RouteClass
func TestRouteClassificationMatchesServer(t *testing.T) {
	selected, err := selectedEdition(config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile(apiSupportDoc)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range classificationProblems(string(doc), registeredRoutes(t, selected), selected.Name()) {
		t.Errorf("docs/api-support.md: %s", problem)
	}
}

// registeredRoutes builds the server for an edition and returns every route it
// serves as "METHOD /path".
func registeredRoutes(t *testing.T, selected edition.Edition) []string {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	cfg := config.Default()
	cfg.HTTPPort = 0
	cfg.DB.DSN = filepath.Join(t.TempDir(), "app.db")
	cfg.Files.StorageBackends = map[string]config.FileStorageBackend{
		config.DefaultFilesActiveBackend: {Type: config.FilesStorageBackendFilesystem, RootDir: t.TempDir()},
	}
	built, err := app.Build(context.Background(), app.Options{Config: cfg, Logger: logger, Edition: selected})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = built.Close(context.Background()) })

	composition, err := edition.Compose(context.Background(), selected, edition.Dependencies{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	modules, err := moduleRoutes(composition.Routes())
	if err != nil {
		t.Fatal(err)
	}
	served, err := walkRoutes("", built.Handler())
	if err != nil {
		t.Fatal(err)
	}
	mounted := false
	served = slices.DeleteFunc(served, func(route string) bool {
		_, path, _ := strings.Cut(route, " ")
		inMount := path == enterpriseRoot || strings.HasPrefix(path, enterpriseRoot+"/")
		mounted = mounted || inMount
		return inMount
	})
	if mounted != (len(modules) > 0) {
		t.Fatalf("%s mounted = %t, but the edition's modules contribute %d routes", enterpriseRoot, mounted, len(modules))
	}
	return append(served, modules...)
}

// moduleRoutes lists enterprise module routes, which the server hides behind
// one opaque mount.
func moduleRoutes(contributed []edition.Route) ([]string, error) {
	var routes []string
	for _, route := range contributed {
		found, err := walkRoutes(enterpriseRoot+"/"+route.Module, route.Handler)
		if err != nil {
			return nil, fmt.Errorf("enterprise module %q: %w", route.Module, err)
		}
		if len(found) == 0 {
			return nil, fmt.Errorf("enterprise module %q contributes a router without routes", route.Module)
		}
		routes = append(routes, found...)
	}
	return routes, nil
}

func walkRoutes(prefix string, handler http.Handler) ([]string, error) {
	router, ok := handler.(chi.Routes)
	if !ok {
		return nil, fmt.Errorf("handler %T is not a chi router, so its routes cannot be listed", handler)
	}
	var routes []string
	err := chi.Walk(router, func(method, pattern string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		routes = append(routes, method+" "+normalizePath(prefix+pattern))
		return nil
	})
	return routes, err
}

// normalizePath drops the trailing slash that chi reports for the root of a
// nested router; the documentation omits it.
func normalizePath(path string) string {
	if len(path) > 1 {
		return strings.TrimSuffix(path, "/")
	}
	return path
}

var (
	basePathLine = regexp.MustCompile("^Base path: (?:`([^`]+)`|(none))")
	codeCell     = regexp.MustCompile("^`([^`]+)`$")
	knownMethods = []string{"CONNECT", "DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT", "QUERY", "TRACE"}
)

// classificationProblems reports every difference between the registered routes
// and the document. Classes come from the table headed "Class | Meaning".
// Routes come from every table with Method and Path columns; a path is relative
// to the "Base path:" line of its section, and "(base)" is that path itself.
func classificationProblems(doc string, registered []string, editionName string) []string {
	var problems []string
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	entries, classes := parseRouteTables(doc, report)

	live := map[string]bool{}
	for _, route := range registered {
		live[route] = true
	}
	first := map[string]int{}
	for _, e := range entries {
		if !classes[e.class] {
			report("line %d: %s has unknown class %q", e.line, e.route, e.class)
		}
		if line, ok := first[e.route]; ok {
			report("line %d: %s is a duplicate of line %d", e.line, e.route, line)
			continue
		}
		first[e.route] = e.line
		_, path, _ := strings.Cut(e.route, " ")
		if strings.HasPrefix(path, enterpriseRoot+"/") && editionName != edition.EnterpriseName {
			// Only the enterprise build can tell whether this entry is stale.
			continue
		}
		if !live[e.route] {
			report("line %d: %s is stale; the server does not register it", e.line, e.route)
		}
	}
	missing := make([]string, 0)
	for route := range live {
		if _, ok := first[route]; !ok {
			missing = append(missing, route)
		}
	}
	slices.Sort(missing)
	for _, route := range missing {
		report("%s is unclassified; add a row with its class", route)
	}
	return problems
}

type routeEntry struct {
	line         int
	route, class string
}

// parseRouteTables returns the rows of every route table in doc and the class
// names that doc defines. It reports a malformed row and skips it.
func parseRouteTables(doc string, report func(format string, args ...any)) ([]routeEntry, map[string]bool) {
	var entries []routeEntry
	classes := map[string]bool{}

	var header []string
	base, hasBase := "", false
	for index, text := range strings.Split(doc, "\n") {
		line := index + 1
		text = strings.TrimSpace(text)
		if strings.HasPrefix(text, "#") {
			base, hasBase = "", false
		}
		if match := basePathLine.FindStringSubmatch(text); match != nil {
			base, hasBase = strings.TrimSuffix(match[1], "/"), true
		}
		if !strings.HasPrefix(text, "|") {
			header = nil
			continue
		}
		cells := strings.Split(strings.Trim(text, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if header == nil {
			header = cells
			continue
		}
		if strings.Trim(strings.Join(cells, ""), "-:") == "" {
			continue
		}
		if len(header) >= 2 && header[0] == "Class" && header[1] == "Meaning" {
			classes[cells[0]] = true
			continue
		}
		method, path, class := slices.Index(header, "Method"), slices.Index(header, "Path"), slices.Index(header, "Class")
		if method < 0 || path < 0 {
			continue
		}
		if class < 0 {
			report("line %d: route table has no Class column", line)
			continue
		}
		if len(cells) != len(header) {
			report("line %d: row has %d cells; the table has %d columns", line, len(cells), len(header))
			continue
		}
		if !hasBase {
			report("line %d: route table has no \"Base path:\" line in its section", line)
			continue
		}
		code := codeCell.FindStringSubmatch(cells[path])
		if code == nil || !slices.Contains(knownMethods, cells[method]) {
			report("line %d: want one HTTP method and one path in backticks, got %q %q", line, cells[method], cells[path])
			continue
		}
		full := base + code[1]
		if code[1] == "(base)" {
			full = base
		}
		entries = append(entries, routeEntry{line: line, route: cells[method] + " " + normalizePath(full), class: cells[class]})
	}
	return entries, classes
}

const classificationSample = `
## Classes

| Class | Meaning |
|---|---|
| internal | Used by the web app |
| probe | Health probe |

## Health

Base path: none (full paths).

| Method | Path | Class |
|---|---|---|
| GET | ` + "`/livez`" + ` | probe |

## Things

Base path: ` + "`/api/v1/things`" + `. Owner: nobody.

| Method | Path | Client | Class |
|---|---|---|---|
| GET | ` + "`(base)`" + ` | none | internal |
| GET | ` + "`/{id}`" + ` | none | internal |
`

func TestRouteClassificationSamples(t *testing.T) {
	routes := []string{"GET /livez", "GET /api/v1/things", "GET /api/v1/things/{id}"}
	itemRow := "| GET | `/{id}` | none | internal |\n"
	enterpriseSection := "\n## Audit\n\nBase path: `/api/v1/ee/audit`.\n\n| Method | Path | Class |\n|---|---|---|\n| GET | `/reports` | internal |\n"
	replace := func(old, replacement string) string {
		if !strings.Contains(classificationSample, old) {
			t.Fatalf("sample does not contain %q", old)
		}
		return strings.Replace(classificationSample, old, replacement, 1)
	}
	tests := []struct {
		name       string
		doc        string
		registered []string
		edition    string
		want       []string
	}{
		{"accurate", classificationSample, routes, edition.CommunityName, nil},
		{"unclassified route", classificationSample, append(slices.Clone(routes), "POST /api/v1/things"), edition.CommunityName,
			[]string{"POST /api/v1/things is unclassified"}},
		{"stale entry", classificationSample, routes[:2], edition.CommunityName,
			[]string{"GET /api/v1/things/{id} is stale"}},
		{"renamed path parameter", replace("`/{id}`", "`/{thing_id}`"), routes, edition.CommunityName,
			[]string{"GET /api/v1/things/{thing_id} is stale", "GET /api/v1/things/{id} is unclassified"}},
		{"duplicate", replace(itemRow, itemRow+itemRow), routes, edition.CommunityName,
			[]string{"GET /api/v1/things/{id} is a duplicate"}},
		{"duplicate with another class", replace(itemRow, itemRow+strings.Replace(itemRow, "internal", "probe", 1)), routes, edition.CommunityName,
			[]string{"GET /api/v1/things/{id} is a duplicate"}},
		{"unknown class", replace("none | internal |\n| GET | `/{id}`", "none | public |\n| GET | `/{id}`"), routes, edition.CommunityName,
			[]string{`GET /api/v1/things has unknown class "public"`}},
		{"empty class", replace(itemRow, "| GET | `/{id}` | none | |\n"), routes, edition.CommunityName,
			[]string{`GET /api/v1/things/{id} has unknown class ""`}},
		{"no class column", replace("| Method | Path | Class |\n|---|---|---|", "| Method | Path | Kind |\n|---|---|---|"), routes, edition.CommunityName,
			[]string{"has no Class column", "GET /livez is unclassified"}},
		{"no base path", replace("Base path: none (full paths).", ""), routes, edition.CommunityName,
			[]string{`has no "Base path:" line`, "GET /livez is unclassified"}},
		{"missing cell", replace(itemRow, "| GET | `/{id}` | internal |\n"), routes, edition.CommunityName,
			[]string{"row has 3 cells", "GET /api/v1/things/{id} is unclassified"}},
		{"several methods in one row", replace(itemRow, "| GET, PUT | `/{id}` | none | internal |\n"), routes, edition.CommunityName,
			[]string{"want one HTTP method", "GET /api/v1/things/{id} is unclassified"}},
		{"empty document", "", routes[:1], edition.CommunityName,
			[]string{"GET /livez is unclassified"}},
		{"community build cannot judge an enterprise entry", classificationSample + enterpriseSection, routes, edition.CommunityName, nil},
		{"stale enterprise entry", classificationSample + enterpriseSection, routes, edition.EnterpriseName,
			[]string{"GET /api/v1/ee/audit/reports is stale"}},
		{"accurate enterprise entry", classificationSample + enterpriseSection, append(slices.Clone(routes), "GET /api/v1/ee/audit/reports"), edition.EnterpriseName, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := classificationProblems(tt.doc, tt.registered, tt.edition)
			if len(got) != len(tt.want) {
				t.Fatalf("problems = %q, want %q", got, tt.want)
			}
			for i, want := range tt.want {
				if !strings.Contains(got[i], want) {
					t.Errorf("problem %d = %q, want it to contain %q", i, got[i], want)
				}
			}
		})
	}
}

// TestRouteClassificationSeesModuleRoutes proves that a route contributed by an
// edition module of a real server reaches the comparison.
func TestRouteClassificationSeesModuleRoutes(t *testing.T) {
	module := chi.NewRouter()
	module.Get("/reports", func(http.ResponseWriter, *http.Request) {})
	registered := registeredRoutes(t, routeEdition{Edition: community.New(), handler: module})
	for _, want := range []string{"GET /livez", "GET /*", "GET /api/v1/account", "GET /api/v1/ee/sample/reports"} {
		if !slices.Contains(registered, want) {
			t.Errorf("registered routes do not contain %s", want)
		}
	}
	doc, err := os.ReadFile(apiSupportDoc)
	if err != nil {
		t.Fatal(err)
	}
	want := "GET /api/v1/ee/sample/reports is unclassified"
	if problems := classificationProblems(string(doc), registered, edition.CommunityName); !slices.ContainsFunc(problems, func(problem string) bool {
		return strings.Contains(problem, want)
	}) {
		t.Errorf("problems = %q, want one that contains %q", problems, want)
	}
}

func TestRouteClassificationRejectsUnlistableModules(t *testing.T) {
	for name, handler := range map[string]http.Handler{
		"opaque handler": http.NewServeMux(),
		"empty router":   chi.NewRouter(),
	} {
		if routes, err := moduleRoutes([]edition.Route{{Module: "sample", Handler: handler}}); err == nil {
			t.Errorf("%s: moduleRoutes = %q, want an error", name, routes)
		}
	}
}

// routeEdition is an edition whose single module contributes handler.
type routeEdition struct {
	edition.Edition
	handler http.Handler
}

func (e routeEdition) Modules() []edition.Module { return []edition.Module{routeModule{e.handler}} }

type routeModule struct{ handler http.Handler }

func (routeModule) Name() string    { return "sample" }
func (routeModule) Feature() string { return edition.Catalog[0].Key }
func (m routeModule) Register(registrar *edition.Registrar) error {
	return registrar.Route(m.handler)
}
