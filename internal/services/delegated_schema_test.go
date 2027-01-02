package services

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/revocation"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
)

// path builds a scope path from kind and name pairs.
func path(pairs ...string) metadata.ScopePath {
	var segments []metadata.ScopeSegment
	for i := 0; i < len(pairs); i += 2 {
		segments = append(segments, metadata.ScopeSegment{Kind: pairs[i], Name: pairs[i+1]})
	}
	return metadata.NewScopePath(segments...)
}

func (f *targetFixture) folder(ctx context.Context, p access.Principal, parent metadata.ScopePath, folder string) ([]string, error) {
	listing, err := f.svc.Query.SchemaNode(ctx, p, query.SchemaNodeInput{Ref: f.refs["x"], Parent: parent, Folder: folder})
	names := make([]string, len(listing.Items))
	for i, item := range listing.Items {
		names[i] = item.Name
	}
	return names, err
}

func (f *targetFixture) requireDetails(t *testing.T, scope metadata.ScopePath, setup ...string) {
	t.Helper()
	ctx, must, ref := t.Context(), mustFor(t), f.refs["x"]
	for _, stmt := range append([]string{
		"CREATE TABLE parents (id int PRIMARY KEY)",
		"ALTER TABLE edits ADD FOREIGN KEY (id) REFERENCES parents(id)",
		"ALTER TABLE edits ADD COLUMN parent_id int",
		"ALTER TABLE edits ADD FOREIGN KEY (parent_id) REFERENCES parents(id)",
		"CREATE VIEW visible_edits AS SELECT id FROM edits",
	}, setup...) {
		_, err := f.admin.ExecContext(ctx, stmt)
		must(err)
	}
	alice := accountPrincipal(f.alice)
	editor, err := f.svc.Query.Connect(ctx, alice, ref)
	must(err)
	_, err = f.runtime.SetMode(ctx, editor.Scope, editor.ID, execution.TxModeManual)
	must(err)
	p := f.delegate(t, access.CredentialAPIKey, access.PermConnRead)
	var refs []metadata.ObjectRef
	for _, obj := range []metadata.ObjectRef{
		{Scope: scope, Kind: "table", Name: "edits"},
		{Scope: scope, Kind: "view", Name: "visible_edits"},
		{Scope: scope, Kind: "function", Name: "noop"},
		{Scope: scope, Kind: "trigger", Name: "watch"},
		{Scope: scope, Kind: "function", Name: "absent"},
	} {
		in := query.ObjectDefinitionInput{Ref: ref, ID: editor.ID, Object: obj}
		want, err := f.svc.Query.ObjectDefinition(ctx, alice, in)
		must(err)
		if obj.Name != "absent" {
			refs = append(refs, obj)
		}
		for range 2 {
			got, err := f.svc.Query.ObjectDefinition(ctx, p, in)
			must(err)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s definition differs from the editor", obj.Kind)
			}
			rows := "0"
			if want != nil {
				rows = "1"
			}
			f.requireLookupEvent(t, rows)
		}
	}
	f.requireObjectSources(t, editor, p, refs)
	in := query.SchemaRelationshipsInput{Ref: ref, ID: editor.ID, Path: scope}
	graph, err := f.svc.Query.SchemaRelationships(ctx, p, in)
	must(err)
	f.requireLookupEvent(t, "2")
	fromEditor, err := f.runtime.InspectRelationships(ctx, editor.Scope, editor.ID, scope)
	must(err)
	f.runtime.Shutdown()
	again, err := f.svc.Query.SchemaRelationships(ctx, p, in)
	must(err)
	if len(graph.Relationships) != 2 || !reflect.DeepEqual(graph, fromEditor) || !reflect.DeepEqual(graph, again) {
		t.Error("expected the same two foreign keys on all reads")
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(ctx, 0)
	must(err)
	if len(events) != 12 {
		t.Errorf("got %d events, want ten definitions, one object lookup and one graph", len(events))
	}
}

func (f *targetFixture) requireObjectSources(t *testing.T, editor execution.SessionInfo, p access.Principal, refs []metadata.ObjectRef) {
	t.Helper()
	want, err := f.runtime.InspectObjects(t.Context(), editor.Scope, editor.ID, refs)
	mustFor(t)(err)
	for _, principal := range []access.Principal{p, accountPrincipal(f.alice), p} {
		got, err := f.describe(t.Context(), principal, refs...)
		mustFor(t)(err)
		if !reflect.DeepEqual(got, want) || len(got) != len(refs) {
			t.Fatal("object details missing or different from the editor")
		}
		for _, obj := range got {
			if obj.Ref.Kind == "trigger" {
				d := obj.Descriptors
				if len(d) != 2 || d[0].Kind != "fields" || d[1].Kind != "source" || d[1].Source == nil || d[1].Source.Body == "" {
					t.Error("expected trigger fields and source")
				}
			}
		}
	}
}

func (f *targetFixture) requireLookupEvent(t *testing.T, rows string) {
	t.Helper()
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	if len(events) == 0 {
		t.Fatal("missing lookup event")
	}
	if e := events[len(events)-1]; e.Metadata["rows"] != rows || e.Outcome != audit.OutcomeSuccess || e.Metadata["operation"] != "schema:read" {
		t.Errorf("want a successful lookup with %s rows", rows)
	}
}

func (f *targetFixture) describe(ctx context.Context, p access.Principal, refs ...metadata.ObjectRef) ([]metadata.Object, error) {
	return f.svc.Query.SchemaObjects(ctx, p, query.SchemaObjectsInput{Ref: f.refs["x"], Refs: refs})
}

func (f *targetFixture) useDriver(t *testing.T, driver string) {
	t.Helper()
	_, err := f.deps.DB.DB.NewUpdate().Table("connections").Set("driver = ?", driver).Where("id = ?", f.refs["x"].ConnectionID).Exec(t.Context())
	mustFor(t)(err)
}

// lookupFolder is a folder on the way to the table edits, and the child it must have.
type lookupFolder struct {
	parent       metadata.ScopePath
	folder, want string
}

// requireLookups browses to the table edits and describes it, twice. The runtime is
// shut down before the second round, so only the cache can answer it.
func (f *targetFixture) requireLookups(t *testing.T, scope metadata.ScopePath, folders ...lookupFolder) {
	t.Helper()
	p := f.delegate(t, access.CredentialAPIKey, access.PermConnRead)
	for round := range 2 {
		for _, l := range folders {
			if names, err := f.folder(t.Context(), p, l.parent, l.folder); err != nil || !slices.Contains(names, l.want) {
				t.Fatalf("round %d: %s = %q, %v, want %s", round, l.folder, names, err, l.want)
			}
		}
		refs := []metadata.ObjectRef{{Scope: scope, Kind: "table", Name: "edits"}}
		if round == 0 {
			refs = append(refs, metadata.ObjectRef{Scope: scope, Kind: "table", Name: "absent"})
		}
		objects, err := f.describe(t.Context(), p, refs...)
		if err != nil || len(objects) != 1 || objects[0].Relational == nil || len(objects[0].Relational.Columns) != 1 || objects[0].Relational.Columns[0].Name != "id" {
			t.Fatalf("round %d: edits = %+v, %v", round, objects, err)
		}
		f.runtime.Shutdown()
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	if len(events) == 0 || events[0].Metadata["rows"] != "1" {
		t.Fatal("the object lookup must count only the returned table")
	}
	lookups := 0
	for _, e := range events {
		if e.Action == "agent.action" && e.Metadata["operation"] == "schema:read" && e.Outcome == audit.OutcomeSuccess {
			lookups++
		}
	}
	if lookups != len(folders)+1 {
		t.Errorf("recorded %d schema lookups, want one for each of the first round", lookups)
	}
}

// lock runs statement on a connection of its own and keeps it until release.
func lock(t *testing.T, db *sql.DB, statement string) (release func()) {
	t.Helper()
	gate, err := db.Conn(t.Context())
	mustFor(t)(err)
	t.Cleanup(func() { _ = gate.Close() })
	for part := range strings.SplitSeq(statement, ";") {
		_, err = gate.ExecContext(t.Context(), part)
		mustFor(t)(err)
	}
	return func() {
		_, err := gate.ExecContext(t.Context(), "ROLLBACK")
		mustFor(t)(err)
		mustFor(t)(gate.Close())
	}
}

func (f *targetFixture) detailLookup(name string, obj metadata.ObjectRef) func(context.Context, access.Principal) error {
	return func(ctx context.Context, p access.Principal) error {
		if name == "definition" {
			_, err := f.svc.Query.ObjectDefinition(ctx, p, query.ObjectDefinitionInput{Ref: f.refs["x"], Object: obj})
			return err
		}
		_, err := f.svc.Query.SchemaRelationships(ctx, p, query.SchemaRelationshipsInput{Ref: f.refs["x"], Path: obj.Scope})
		return err
	}
}

// requireLookupStops stops a blocked lookup in each way. running checks how many
// catalog queries of lookups the target is running, and idle that it has no session.
func (f *targetFixture) requireLookupStops(t *testing.T, lookup func(context.Context, access.Principal) error, running func(want int), idle func()) {
	t.Helper()
	kind := access.CredentialAPIKey
	p := f.delegate(t, kind, access.PermConnRead)
	start := func(ctx context.Context) <-chan readOutcome {
		done := make(chan readOutcome, 1)
		go func() { done <- readOutcome{err: lookup(ctx, p)} }()
		return done
	}

	request, cancel := context.WithCancel(t.Context())
	defer cancel()
	first, second := start(request), start(request)
	running(2)
	err := lookup(t.Context(), p)
	requireAgentSessionLimit(t, err)
	running(2)
	cancel()
	requireConfirmedStop(t, awaitRead(t, first).err, context.Canceled)
	requireConfirmedStop(t, awaitRead(t, second).err, context.Canceled)
	running(0)
	idle()

	f.grants.change(string(kind), func(g *access.Grant) { g.MaxDuration = time.Second })
	err = lookup(t.Context(), p)
	requireConfirmedStop(t, err, context.DeadlineExceeded)
	running(0)
	idle()

	f.grants.change(string(kind), func(g *access.Grant) { g.MaxDuration = time.Minute })
	revoked := start(t.Context())
	running(1)
	now := time.Now()
	f.grants.change(string(kind), func(g *access.Grant) { g.RevokedAt = &now })
	if status := revocation.Revoke(t.Context(), f.revoker, nil, revocation.Grant(string(kind))); status != (revocation.Status{Revoked: 1}) {
		t.Fatalf("Revoke = %+v, want 1", status)
	}
	requireConfirmedStop(t, awaitRead(t, revoked).err, context.Canceled)
	running(0)
	idle()
	if err := lookup(t.Context(), p); !errors.Is(err, access.ErrForbidden) {
		t.Errorf("lookup after the revocation = %v, want ErrForbidden", err)
	}
	f.grants.change(string(kind), func(g *access.Grant) { g.RevokedAt = nil })
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	var reasons []string
	for _, e := range events {
		if e.Action == "agent.action" {
			if e.Outcome != audit.OutcomeFailure || e.Metadata["rows"] != "0" || e.Metadata["operation"] != "schema:read" {
				t.Error("expected a failed schema lookup with no rows")
			}
			reasons = append(reasons, e.DecisionReason)
		}
	}
	if !slices.Equal(reasons, []string{"cancelled", "cancelled", "timed_out", "cancelled"}) {
		t.Errorf("lookup failures = %v", reasons)
	}
}

func testSchemaRates(t *testing.T, target targetCredentials, driver string, scope metadata.ScopePath) {
	for _, appDB := range []string{"sqlite", "postgres"} {
		t.Run("rates/"+appDB, func(t *testing.T) {
			var deps Deps
			if appDB == "postgres" {
				deps = postgresDeps(t)(t)
			} else {
				deps = newTestDeps(t)
			}
			deps.Config.MCP.SchemaRequestsPerMinute = 4
			deps.Config.MCP.SchemaLiveLoadsPerMinute = 1
			f := newActionFixture(t, deps, target, driver)
			f.useDriver(t, target.driver)
			p := f.delegate(t, access.CredentialAPIKey, access.PermConnRead)
			ctx := t.Context()
			obj := metadata.ObjectRef{Scope: scope, Kind: "table", Name: "edits"}
			cached := func() error {
				objects, err := f.describe(ctx, p, obj)
				if err == nil && len(objects) != 1 {
					t.Fatalf("got %d objects", len(objects))
				}
				return err
			}
			must := mustFor(t)
			_, err := f.list(t, p)
			must(err)
			must(cached())
			p.Credential.ID = "refreshed"
			var rate *query.AgentSchemaRateError
			_, err = f.svc.Query.ObjectDefinition(ctx, p, query.ObjectDefinitionInput{Ref: f.refs["v"], Object: obj})
			if !errors.As(err, &rate) || !rate.Live || rate.RetryAfter <= 0 {
				t.Fatalf("another connection: %v", err)
			}
			must(cached())
			must(f.inspect(t, p, "x"))
			if err := cached(); !errors.As(err, &rate) || rate.Live || rate.RetryAfter <= 0 {
				t.Fatalf("cache at request limit: %v", err)
			}
			events, err := audit.NewSQLStore(f.deps.DB.DB).Events(ctx, 0)
			must(err)
			if len(events) != 1 || events[0].Action != "agent.action" {
				t.Fatalf("want one action, got %+v", events)
			}
		})
	}
}

func TestSchemaLookupPostgres(t *testing.T) {
	dsn := startTarget(t)
	database, public := path("database", "target"), path("database", "target", "schema", "public")
	testSchemaRates(t, targetCredentials{"postgres", dsn}, "pgx", public)
	t.Run("MCP", func(t *testing.T) { testMCPReads(t, newTargetFixture(t, newTestDeps(t), dsn), "postgres") })
	t.Run("browse", func(t *testing.T) {
		f := newTargetFixture(t, newTestDeps(t), dsn)
		f.requireLookups(t, public, lookupFolder{database, "schemas", "public"}, lookupFolder{public, "tables", "edits"})
		f.awaitSessions(t, 0)
	})
	t.Run("stops", func(t *testing.T) {
		f := newTargetFixture(t, newTestDeps(t), dsn)
		release := lock(t, f.admin, "BEGIN; LOCK TABLE pg_catalog.pg_trigger IN ACCESS EXCLUSIVE MODE")
		f.requireLookupStops(t, func(ctx context.Context, p access.Principal) error {
			_, err := f.folder(ctx, p, public.Child(metadata.ScopeSegment{Kind: "table", Name: "edits"}), "triggers")
			return err
		},
			func(want int) { f.awaitRunning(t, "JOIN pg_catalog.pg_trigger", want) },
			func() { f.awaitSessions(t, 1) }) // the session that holds the lock
		release()
		f.awaitSessions(t, 0)
	})
	for name, tc := range map[string]struct{ lock, marker string }{
		"definition":    {"pg_catalog.pg_trigger", "pg_get_triggerdef"},
		"relationships": {"pg_catalog.pg_constraint", "information_schema.table_constraints"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTargetFixture(t, newTestDeps(t), dsn)
			release := lock(t, f.admin, "BEGIN; LOCK TABLE "+tc.lock+" IN ACCESS EXCLUSIVE MODE")
			f.requireLookupStops(t, f.detailLookup(name, metadata.ObjectRef{Scope: public, Kind: "trigger", Name: "watch"}),
				func(want int) { f.awaitRunning(t, tc.marker, want) },
				func() { f.awaitSessions(t, 1) })
			release()
			f.awaitSessions(t, 0)
		})
	}
	t.Run("other databases", func(t *testing.T) { testSchemaLookupInOtherDatabases(t, newTargetFixture(t, newTestDeps(t), dsn), dsn) })
	t.Run("source", func(t *testing.T) {
		f := newTargetFixture(t, newTestDeps(t), dsn)
		f.requireDetails(t, public,
			"CREATE FUNCTION noop() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'",
			"CREATE TRIGGER watch BEFORE INSERT ON edits FOR EACH ROW EXECUTE FUNCTION noop()")
	})
}

// PostgreSQL needs a connection for each database, so one lookup can hold several.
func testSchemaLookupInOtherDatabases(t *testing.T, f *targetFixture, dsn string) {
	must, ctx := mustFor(t), t.Context()
	const total = "SELECT count(*) FROM pg_stat_activity WHERE datname IN ('target', 'other_a', 'other_b') AND pid <> pg_backend_pid()"
	const waiting = "SELECT count(*) FROM pg_stat_activity WHERE datname = $1 AND wait_event_type = 'Lock' AND query LIKE '%pg_inherits%'"
	await := func(what, query string, want int, args ...any) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); f.count(t, query, args...) != want; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s = %d, want %d", what, f.count(t, query, args...), want)
			}
		}
	}
	release := map[string]func(){}
	var refs []metadata.ObjectRef
	for _, name := range []string{"other_a", "other_b"} {
		_, err := f.admin.ExecContext(ctx, "CREATE DATABASE "+name)
		must(err)
		other, err := sql.Open("pgx", strings.Replace(dsn, "/target?", "/"+name+"?", 1))
		must(err)
		t.Cleanup(func() { _ = other.Close() })
		other.SetMaxIdleConns(-1)
		_, err = other.ExecContext(ctx, "CREATE TABLE edits (id int)")
		must(err)
		release[name] = lock(t, other, "BEGIN; LOCK TABLE pg_catalog.pg_inherits IN ACCESS EXCLUSIVE MODE")
		refs = append(refs, metadata.ObjectRef{Scope: path("database", name, "schema", "public"), Kind: "table", Name: "edits"})
	}
	p := f.delegate(t, access.CredentialAPIKey, access.PermConnRead)
	request, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan readOutcome, 1)
	go func() {
		_, err := f.describe(request, p, refs...)
		done <- readOutcome{err: err}
	}()
	await("blocked catalog queries", strings.Replace(waiting, "= $1", "= ANY($1)", 1), 1, []string{"other_a", "other_b"})
	first, last := "other_a", "other_b"
	if f.count(t, waiting, first) == 0 {
		first, last = last, first
	}
	release[first]()
	await("blocked catalog queries of the last database", waiting, 1, last)
	await("connections of the lookup and one lock", total, 4)
	t.Log("pg_stat_activity: one lookup in two other databases holds 3 connections")
	cancel()
	requireConfirmedStop(t, awaitRead(t, done).err, context.Canceled)
	await("blocked catalog queries after the cancel", waiting, 0, last)
	await("connections after the cancel", total, 1)
	release[last]()
	await("connections at the end", total, 0)
}

func TestSchemaLookupMySQL(t *testing.T) {
	container, err := tcmysql.Run(t.Context(), "mysql:8.0.36", tcmysql.WithUsername("root"), tcmysql.WithPassword("test"), tcmysql.WithDatabase("target"))
	testcontainers.CleanupContainer(t, container)
	mustFor(t)(err)
	dsn, err := container.ConnectionString(t.Context())
	mustFor(t)(err)
	target := targetCredentials{"mysql", dsn}
	database := path("database", "target")
	testSchemaRates(t, target, "mysql", database)
	t.Run("MCP", func(t *testing.T) {
		f := newActionFixture(t, postgresDeps(t)(t), target, "mysql")
		f.useDriver(t, "mysql")
		testMCPReads(t, f, "mysql")
	})
	t.Run("browse", func(t *testing.T) {
		f := newActionFixture(t, newTestDeps(t), target, "mysql")
		f.useDriver(t, "mysql")
		f.requireLookups(t, database, lookupFolder{"", "databases", "target"}, lookupFolder{database, "tables", "edits"})
		f.awaitMySQL(t, "", 0)
	})
	t.Run("stops", func(t *testing.T) {
		f := newActionFixture(t, newTestDeps(t), target, "mysql")
		f.useDriver(t, "mysql")
		release := lock(t, f.admin, "LOCK TABLES mysql.user WRITE")
		f.requireLookupStops(t, func(ctx context.Context, p access.Principal) error {
			_, err := f.folder(ctx, p, "", "users")
			return err
		},
			func(want int) { f.awaitMySQL(t, "AND INFO LIKE '%FROM mysql.user%'", want) },
			func() { f.awaitMySQL(t, "", 1) }) // the session that holds the lock
		release()
		f.awaitMySQL(t, "", 0)
	})
	// MySQL's information_schema views do not wait for a lock on the tables
	// they describe. Have the server join a locked table to each catalog query.
	code, _, err := container.Exec(t.Context(), []string{"sh", "-c", `mysql -uroot -p"$MYSQL_ROOT_PASSWORD" < /usr/share/mysql-8.0/install_rewriter.sql`})
	mustFor(t)(err)
	if code != 0 {
		t.Fatal("could not install the MySQL query rewriter")
	}
	for name, pattern := range map[string]string{
		"definition": `SELECT table_name, non_unique, index_type, column_name, sub_part, collation, expression AS expression, seq_in_index
			FROM information_schema.statistics
			WHERE table_schema = ? AND index_name = ? AND index_name <> 'PRIMARY' AND (? = '' OR table_name = ?)
			ORDER BY table_name, seq_in_index`,
		"relationships": `SELECT table_schema, table_name, constraint_name, column_name,
			referenced_table_schema, referenced_table_name, referenced_column_name
			FROM information_schema.key_column_usage
			WHERE referenced_table_name IS NOT NULL AND table_schema = ?
			ORDER BY table_schema, table_name, constraint_name, ordinal_position`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newActionFixture(t, newTestDeps(t), target, "mysql")
			f.useDriver(t, "mysql")
			replacement := strings.Replace(pattern, "WHERE", "CROSS JOIN target.edits WHERE", 1)
			_, err := f.admin.ExecContext(t.Context(), "INSERT INTO query_rewrite.rewrite_rules (pattern, pattern_database, replacement) VALUES (?, 'target', ?)", pattern, replacement)
			mustFor(t)(err)
			_, err = f.admin.ExecContext(t.Context(), "CALL query_rewrite.flush_rewrite_rules()")
			mustFor(t)(err)
			release := lock(t, f.admin, "LOCK TABLES edits WRITE")
			f.requireLookupStops(t, f.detailLookup(name, metadata.ObjectRef{Scope: database, Kind: "index", Name: "idx"}),
				func(want int) { f.awaitMySQL(t, "AND INFO LIKE '%FROM information_schema.%'", want) },
				func() { f.awaitMySQL(t, "", 1) })
			release()
			f.awaitMySQL(t, "", 0)
		})
	}
	t.Run("source", func(t *testing.T) {
		f := newActionFixture(t, newTestDeps(t), target, "mysql")
		f.useDriver(t, "mysql")
		_, err := f.admin.ExecContext(t.Context(), "SET GLOBAL rewriter_enabled = OFF")
		mustFor(t)(err)
		f.requireDetails(t, database,
			"CREATE FUNCTION noop() RETURNS INT DETERMINISTIC RETURN 1",
			"CREATE TRIGGER watch BEFORE INSERT ON edits FOR EACH ROW SET NEW.id = 1")
	})
}

func TestSchemaLookupSQLite(t *testing.T) {
	target := targetCredentials{"sqlite", filepath.Join(t.TempDir(), "target.db")}
	f := newActionFixture(t, newTestDeps(t), target, "sqlite")
	f.useDriver(t, "sqlite")
	ctx, must := t.Context(), mustFor(t)
	const ddl = "CREATE TABLE changes (id INTEGER REFERENCES edits(id))"
	_, err := f.admin.ExecContext(ctx, ddl)
	must(err)
	p := f.delegate(t, access.CredentialAPIKey, access.PermConnRead)
	obj := metadata.ObjectRef{Scope: path("database", "main"), Kind: "table", Name: "changes"}
	def, err := f.svc.Query.ObjectDefinition(ctx, p, query.ObjectDefinitionInput{Ref: f.refs["x"], Object: obj})
	must(err)
	if def == nil || def.Source == nil || def.Source.Body != ddl {
		t.Error("missing or incorrect table definition")
	}
	graph, err := f.svc.Query.SchemaRelationships(ctx, p, query.SchemaRelationshipsInput{Ref: f.refs["x"], Path: obj.Scope})
	must(err)
	if len(graph.Relationships) != 1 || graph.Relationships[0].Source != obj || graph.Relationships[0].References.Name != "edits" {
		t.Error("expected a foreign key from changes to edits")
	}
}

func TestSchemaLookupWithoutReadOnlySupport(t *testing.T) {
	ctx, must := t.Context(), mustFor(t)
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"neon", startTarget(t)}, "pgx")
	f.useDriver(t, "neon")
	p := f.delegate(t, access.CredentialAPIKey)
	// An attempted open would return a connection error instead of a capability refusal.
	gate, err := f.admin.Conn(ctx)
	must(err)
	defer func() { _ = gate.Close() }()
	_, err = gate.ExecContext(ctx, "ALTER ROLE test NOLOGIN")
	must(err)
	if err := f.run(ctx, p, "1", "SELECT 1").err; !errors.Is(err, execution.ErrReadOnlyUnsupported) {
		t.Errorf("read = %T, want ErrReadOnlyUnsupported", err)
	}
	_, err = gate.ExecContext(ctx, "ALTER ROLE test LOGIN")
	must(err)
	database, public := path("database", "target"), path("database", "target", "schema", "public")
	f.requireLookups(t, public, lookupFolder{database, "schemas", "public"}, lookupFolder{public, "tables", "edits"})
}
