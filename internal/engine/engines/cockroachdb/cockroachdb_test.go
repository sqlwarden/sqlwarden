package cockroachdb

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/connectionspectest"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/engine/metadata"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	tccockroachdb "github.com/testcontainers/testcontainers-go/modules/cockroachdb"
)

var testDSN string

// testImage is the oldest version under test. SQLWARDEN_COCKROACHDB_IMAGE runs
// the same tests on another one.
func testImage() string {
	if image := os.Getenv("SQLWARDEN_COCKROACHDB_IMAGE"); image != "" {
		return image
	}
	return "cockroachdb/cockroach:v23.2.20"
}

func TestMain(m *testing.M) {
	if connectionspectest.OnlyRequested() {
		os.Exit(m.Run())
	}
	ctx := context.Background()

	target, err := tccockroachdb.Run(ctx,
		testImage(),
		tccockroachdb.WithInsecure(),
		tccockroachdb.WithStoreSize("640MiB"),
		testcontainers.WithCmdArgs("--cache=128MiB", "--max-sql-memory=128MiB"),
		testcontainers.WithHostConfigModifier(func(c *container.HostConfig) { c.Memory = 2 << 30 }),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to start cockroachdb container: %v\n", err)
		os.Exit(1)
	}

	testDSN, err = target.ConnectionString(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to get connection string: %v\n", err)
		_ = target.Terminate(ctx)
		os.Exit(1)
	}

	code := m.Run()

	_ = target.Terminate(ctx)
	os.Exit(code)
}

func connect(t *testing.T) *driver {
	t.Helper()
	d := &driver{}
	if err := d.Connect(context.Background(), engine.ConnectionConfig{DSN: testDSN, Driver: "cockroachdb"}); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestRegistered(t *testing.T) {
	d, err := engine.New("cockroachdb")
	if err != nil {
		t.Fatalf("engine.New(cockroachdb): %v", err)
	}
	if _, ok := d.(*driver); !ok {
		t.Fatalf("engine.New(cockroachdb) returned %T, want *driver", d)
	}
}

func TestDialect(t *testing.T) {
	d := &driver{}
	if got := d.Dialect(); got != engine.DialectCockroachDB {
		t.Errorf("Dialect() = %q, want %q", got, engine.DialectCockroachDB)
	}
}

func TestDescribeReportsOwnIdentityAndInheritedCapabilities(t *testing.T) {
	caps, ok := engine.Describe("cockroachdb")
	if !ok {
		t.Fatal("cockroachdb not registered")
	}
	if caps.Engine.ID != "cockroachdb" || caps.Engine.DisplayName != "CockroachDB" || caps.Engine.Dialect != engine.DialectCockroachDB {
		t.Fatalf("unexpected identity: %+v", caps.Engine)
	}
	postgresCaps, _ := engine.Describe("postgres")
	for _, capID := range []engine.Capability{
		engine.CapabilitySchemaNavigator, engine.CapabilitySchemaObjects, engine.CapabilityDDL,
		engine.CapabilitySQLParse, engine.CapabilitySQLClassify, engine.CapabilitySQLComplete,
		engine.CapabilitySQLSafetyCheck, engine.CapabilityTLS, engine.CapabilitySSHTunnel,
	} {
		if caps.Capabilities[capID] != postgresCaps.Capabilities[capID] {
			t.Errorf("capability %q: cockroachdb=%v postgres=%v", capID, caps.Capabilities[capID], postgresCaps.Capabilities[capID])
		}
	}
}

func TestConnect(t *testing.T) {
	d := connect(t)
	if err := d.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}

func TestInspectObjectsForFunction(t *testing.T) {
	d := connect(t)
	ctx := context.Background()
	scope := metadata.NewScopePath(metadata.ScopeSegment{Kind: "database", Name: "defaultdb"}).
		Child(metadata.ScopeSegment{Kind: "schema", Name: "public"})
	exec := func(stmt string) {
		t.Helper()
		if _, err := d.Execute(ctx, stmt); err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	exec("DROP FUNCTION IF EXISTS crdb_fn_test")
	t.Cleanup(func() { exec("DROP FUNCTION IF EXISTS crdb_fn_test") })
	exec("CREATE FUNCTION crdb_fn_test(a INT, b INT) RETURNS INT AS $$ SELECT a + b $$ LANGUAGE SQL")

	ref := metadata.ObjectRef{Scope: scope, Kind: "function", Name: "crdb_fn_test"}
	objects, err := d.InspectObjects(ctx, []metadata.ObjectRef{ref})
	if err != nil {
		t.Fatalf("InspectObjects: %v", err)
	}
	if len(objects) != 1 {
		t.Fatalf("expected one function object, got %+v", objects)
	}

	desc, err := d.InspectDefinition(ctx, ref)
	if err != nil {
		t.Fatalf("InspectDefinition: %v", err)
	}
	if desc == nil || desc.Kind != "source" || desc.Source.Language != "sql" {
		t.Fatalf("function definition descriptor = %+v", desc)
	}
	if !strings.Contains(strings.ToUpper(desc.Source.Body), "LANGUAGE SQL") {
		t.Fatalf("function definition body missing LANGUAGE SQL: %q", desc.Source.Body)
	}
}

func TestInspectObjectsAndDefinitionForTable(t *testing.T) {
	d := connect(t)
	ctx := context.Background()
	scope := metadata.NewScopePath(metadata.ScopeSegment{Kind: "database", Name: "defaultdb"}).
		Child(metadata.ScopeSegment{Kind: "schema", Name: "public"})
	exec := func(stmt string) {
		t.Helper()
		if _, err := d.Execute(ctx, stmt); err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	exec("DROP TABLE IF EXISTS crdb_object_test")
	t.Cleanup(func() { exec("DROP TABLE IF EXISTS crdb_object_test") })
	exec("CREATE TABLE crdb_object_test (id INT PRIMARY KEY, label TEXT NOT NULL)")

	ref := metadata.ObjectRef{Scope: scope, Kind: "table", Name: "crdb_object_test"}
	objects, err := d.InspectObjects(ctx, []metadata.ObjectRef{ref})
	if err != nil {
		t.Fatalf("InspectObjects: %v", err)
	}
	if len(objects) != 1 || objects[0].Relational == nil {
		t.Fatalf("expected one table object, got %+v", objects)
	}
	if got := len(objects[0].Relational.Columns); got != 2 {
		t.Fatalf("expected two columns, got %d: %+v", got, objects[0].Relational.Columns)
	}

	desc, err := d.InspectDefinition(ctx, ref)
	if err != nil {
		t.Fatalf("InspectDefinition: %v", err)
	}
	if desc == nil || desc.Kind != "source" || !strings.Contains(strings.ToUpper(desc.Source.Body), "CREATE TABLE") {
		t.Fatalf("table definition descriptor = %+v", desc)
	}
}

func TestExplainUsesCockroachDBGrammar(t *testing.T) {
	d := &driver{}
	plain, err := d.Explain("SELECT 1", explain.ModePlain)
	if err != nil {
		t.Fatalf("Explain plain: %v", err)
	}
	if plain.Statement != "EXPLAIN SELECT 1" {
		t.Fatalf("plain statement = %q, want %q", plain.Statement, "EXPLAIN SELECT 1")
	}
	analyze, err := d.Explain("SELECT 1", explain.ModeAnalyze)
	if err != nil {
		t.Fatalf("Explain analyze: %v", err)
	}
	if analyze.Statement != "EXPLAIN ANALYZE SELECT 1" {
		t.Fatalf("analyze statement = %q, want %q", analyze.Statement, "EXPLAIN ANALYZE SELECT 1")
	}
}

func TestExplainRejectsMultipleStatements(t *testing.T) {
	d := &driver{}
	if _, err := d.Explain("SELECT 1; SELECT 2", explain.ModePlain); err != explain.ErrMultipleStatements {
		t.Fatalf("Explain multi-statement error = %v, want %v", err, explain.ErrMultipleStatements)
	}
}

func TestExplainRejectsAlreadyExplained(t *testing.T) {
	d := &driver{}
	if _, err := d.Explain("EXPLAIN SELECT 1", explain.ModePlain); err != explain.ErrAlreadyExplained {
		t.Fatalf("Explain already-explained error = %v, want %v", err, explain.ErrAlreadyExplained)
	}
}

func TestConnectionContract(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d := &driver{}
	if err := d.Connect(ctx, engine.ConnectionConfig{DSN: testDSN, Driver: "cockroachdb"}); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer assert.Close(t, d)
	if err := d.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if _, err := d.Query(ctx, "SELECT 1"); err != nil {
		t.Fatalf("Query: %v", err)
	}
	rs, err := d.Query(ctx, "SELECT 'NaN'::float8, 'Infinity'::float8, '-Infinity'::float8")
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"NaN", "Infinity", "-Infinity"} {
		if got := rs.Rows[0][i]; got.Type != "text" || got.Text != want {
			t.Errorf("column %d = %+v, want text %q", i, got, want)
		}
	}
}

func TestMalformedDSNRejected(t *testing.T) {
	d := &driver{}
	if err := d.Connect(context.Background(), engine.ConnectionConfig{DSN: "not a dsn", Driver: "cockroachdb"}); err == nil {
		t.Fatal("expected Connect to reject a malformed DSN")
	}
}
