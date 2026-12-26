package services

import (
	"context"
	"database/sql"
	"errors"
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
	tccockroachdb "github.com/testcontainers/testcontainers-go/modules/cockroachdb"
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

func (f *targetFixture) startFolder(ctx context.Context, p access.Principal, parent metadata.ScopePath, folder string) <-chan readOutcome {
	done := make(chan readOutcome, 1)
	go func() {
		_, err := f.folder(ctx, p, parent, folder)
		done <- readOutcome{err: err}
	}()
	return done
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
	p := f.delegate(t, access.CredentialAPIKey, access.OperationSchemaRead)
	for round := range 2 {
		for _, l := range folders {
			if names, err := f.folder(t.Context(), p, l.parent, l.folder); err != nil || !slices.Contains(names, l.want) {
				t.Fatalf("round %d: %s = %q, %v, want %s", round, l.folder, names, err, l.want)
			}
		}
		objects, err := f.describe(t.Context(), p, metadata.ObjectRef{Scope: scope, Kind: "table", Name: "edits"})
		if err != nil || len(objects) != 1 || objects[0].Relational == nil || len(objects[0].Relational.Columns) != 1 || objects[0].Relational.Columns[0].Name != "id" {
			t.Fatalf("round %d: edits = %+v, %v", round, objects, err)
		}
		f.runtime.Shutdown()
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	lookups := 0
	for _, e := range events {
		if e.Action == "agent.action" && e.Metadata["operation"] == access.OperationSchemaRead && e.Outcome == audit.OutcomeSuccess {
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

// requireLookupStops stops a blocked lookup in each way. running checks how many
// catalog queries of lookups the target is running, and idle that it has no session.
func (f *targetFixture) requireLookupStops(t *testing.T, parent metadata.ScopePath, folder string, running func(want int), idle func()) {
	t.Helper()
	kind := access.CredentialAPIKey
	p := f.delegate(t, kind, access.OperationSchemaRead)

	request, cancel := context.WithCancel(t.Context())
	defer cancel()
	first, second := f.startFolder(request, p, parent, folder), f.startFolder(request, p, parent, folder)
	running(2)
	_, err := f.folder(t.Context(), p, parent, folder)
	requireAgentSessionLimit(t, err)
	running(2)
	cancel()
	requireConfirmedStop(t, awaitRead(t, first).err, context.Canceled)
	requireConfirmedStop(t, awaitRead(t, second).err, context.Canceled)
	running(0)
	idle()

	f.grants.change(string(kind), func(g *access.Grant) { g.MaxDuration = time.Second })
	_, err = f.folder(t.Context(), p, parent, folder)
	requireConfirmedStop(t, err, context.DeadlineExceeded)
	running(0)
	idle()

	f.grants.change(string(kind), func(g *access.Grant) { g.MaxDuration = time.Minute })
	revoked := f.startFolder(t.Context(), p, parent, folder)
	running(1)
	now := time.Now()
	f.grants.change(string(kind), func(g *access.Grant) { g.RevokedAt = &now })
	if status := revocation.Revoke(t.Context(), f.revoker, nil, revocation.Grant(string(kind))); status != (revocation.Status{Revoked: 1}) {
		t.Fatalf("Revoke = %+v, want 1", status)
	}
	requireConfirmedStop(t, awaitRead(t, revoked).err, context.Canceled)
	running(0)
	idle()
	if _, err := f.folder(t.Context(), p, parent, folder); !errors.Is(err, access.ErrForbidden) {
		t.Errorf("lookup after the revocation = %v, want ErrForbidden", err)
	}
	f.grants.change(string(kind), func(g *access.Grant) { g.RevokedAt = nil })
}

func TestSchemaLookupPostgres(t *testing.T) {
	dsn := startTarget(t)
	database, public := path("database", "target"), path("database", "target", "schema", "public")
	t.Run("browse", func(t *testing.T) {
		f := newTargetFixture(t, newTestDeps(t), dsn)
		f.requireLookups(t, public, lookupFolder{database, "schemas", "public"}, lookupFolder{public, "tables", "edits"})
		f.awaitSessions(t, 0)
	})
	t.Run("stops", func(t *testing.T) {
		f := newTargetFixture(t, newTestDeps(t), dsn)
		release := lock(t, f.admin, "BEGIN; LOCK TABLE pg_catalog.pg_trigger IN ACCESS EXCLUSIVE MODE")
		f.requireLookupStops(t, public.Child(metadata.ScopeSegment{Kind: "table", Name: "edits"}), "triggers",
			func(want int) { f.awaitRunning(t, "JOIN pg_catalog.pg_trigger", want) },
			func() { f.awaitSessions(t, 1) }) // the session that holds the lock
		release()
		f.awaitSessions(t, 0)
	})
	t.Run("source", func(t *testing.T) {
		f := newTargetFixture(t, newTestDeps(t), dsn)
		_, err := f.admin.ExecContext(t.Context(), "CREATE FUNCTION noop() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'")
		mustFor(t)(err)
		_, err = f.admin.ExecContext(t.Context(), "CREATE TRIGGER watch BEFORE INSERT ON edits FOR EACH ROW EXECUTE FUNCTION noop()")
		mustFor(t)(err)
		watch := metadata.ObjectRef{Scope: public, Kind: "trigger", Name: "watch"}
		kinds := func(p access.Principal) (kinds []string) {
			objects, err := f.describe(t.Context(), p, watch)
			if err != nil || len(objects) != 1 {
				t.Fatalf("trigger = %+v, %v", objects, err)
			}
			for _, d := range objects[0].Descriptors {
				kinds = append(kinds, d.Kind)
			}
			return kinds
		}
		p := f.delegate(t, access.CredentialAPIKey, access.OperationSchemaRead)
		for range 2 {
			if got := kinds(p); !slices.Equal(got, []string{"fields"}) {
				t.Errorf("descriptors of the agent = %q", got)
			}
			if got := kinds(accountPrincipal(f.alice)); !slices.Equal(got, []string{"fields", "source"}) {
				t.Errorf("descriptors of the account = %q", got)
			}
		}
	})
	t.Run("other databases", func(t *testing.T) { testSchemaLookupInOtherDatabases(t, newTargetFixture(t, newTestDeps(t), dsn), dsn) })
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
	p := f.delegate(t, access.CredentialAPIKey, access.OperationSchemaRead)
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
		f.requireLookupStops(t, "", "users",
			func(want int) { f.awaitMySQL(t, "AND INFO LIKE '%FROM mysql.user%'", want) },
			func() { f.awaitMySQL(t, "", 1) }) // the session that holds the lock
		release()
		f.awaitMySQL(t, "", 0)
	})
}

func TestSchemaLookupWithoutReadOnlySupport(t *testing.T) {
	ctx, must := t.Context(), mustFor(t)
	container, err := tccockroachdb.Run(ctx, "cockroachdb/cockroach:v23.2.20", tccockroachdb.WithInsecure())
	testcontainers.CleanupContainer(t, container)
	must(err)
	dsn, err := container.ConnectionString(ctx)
	must(err)
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"cockroachdb", dsn}, "pgx")
	f.useDriver(t, "cockroachdb")
	// A table without a primary key has an extra rowid column on CockroachDB.
	_, err = f.admin.ExecContext(ctx, "DROP TABLE edits")
	must(err)
	_, err = f.admin.ExecContext(ctx, "CREATE TABLE edits (id int PRIMARY KEY)")
	must(err)
	p := f.delegate(t, access.CredentialAPIKey)
	if err := f.run(t.Context(), p, "1", "SELECT 1").err; !errors.Is(err, execution.ErrReadOnlyUnsupported) {
		t.Errorf("read = %v, want ErrReadOnlyUnsupported", err)
	}
	var name string
	must(f.admin.QueryRowContext(ctx, "SELECT current_database()").Scan(&name))
	database, public := path("database", name), path("database", name, "schema", "public")
	f.requireLookups(t, public, lookupFolder{database, "schemas", "public"}, lookupFolder{public, "tables", "edits"})
}
