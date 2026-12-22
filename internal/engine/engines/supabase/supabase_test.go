package supabase

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/connectionspectest"

	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

var testDSN string

func TestMain(m *testing.M) {
	if connectionspectest.OnlyRequested() {
		os.Exit(m.Run())
	}
	ctx := context.Background()

	pgContainer, err := tcpostgres.Run(ctx,
		"postgres:16-alpine",
		tcpostgres.WithDatabase("testdb"),
		tcpostgres.WithUsername("testuser"),
		tcpostgres.WithPassword("testpass"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to start postgres container: %v\n", err)
		os.Exit(1)
	}

	connStr, err := pgContainer.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to get connection string: %v\n", err)
		_ = pgContainer.Terminate(ctx)
		os.Exit(1)
	}

	testDSN = connStr

	code := m.Run()

	_ = pgContainer.Terminate(ctx)
	os.Exit(code)
}

func connect(t *testing.T) *driver {
	t.Helper()
	d := &driver{}
	if err := d.Connect(context.Background(), engine.ConnectionConfig{DSN: testDSN, Driver: "supabase"}); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { assert.Close(t, d) })
	return d
}

func TestRegistered(t *testing.T) {
	d, err := engine.New("supabase")
	if err != nil {
		t.Fatalf("engine.New(supabase): %v", err)
	}
	if _, ok := d.(*driver); !ok {
		t.Fatalf("engine.New(supabase) returned %T, want *driver", d)
	}
}

func TestDescribeReportsOwnIdentityAndInheritedCapabilities(t *testing.T) {
	caps, ok := engine.Describe("supabase")
	if !ok {
		t.Fatal("supabase not registered")
	}
	if caps.Engine.ID != "supabase" || caps.Engine.DisplayName != "Supabase" || caps.Engine.Dialect != engine.DialectPostgres {
		t.Fatalf("unexpected identity: %+v", caps.Engine)
	}
	postgresCaps, _ := engine.Describe("postgres")
	for _, capID := range []engine.Capability{
		engine.CapabilitySchemaNavigator, engine.CapabilitySchemaObjects, engine.CapabilityDDL,
		engine.CapabilitySQLClassify, engine.CapabilitySQLComplete, engine.CapabilitySQLSafetyCheck,
		engine.CapabilitySQLExplain, engine.CapabilityTLS, engine.CapabilitySSHTunnel,
	} {
		if caps.Capabilities[capID] != postgresCaps.Capabilities[capID] {
			t.Errorf("capability %q: supabase=%v postgres=%v", capID, caps.Capabilities[capID], postgresCaps.Capabilities[capID])
		}
	}
}

func TestDialect(t *testing.T) {
	d := &driver{}
	if got := d.Dialect(); got != engine.DialectPostgres {
		t.Errorf("Dialect() = %q, want %q", got, engine.DialectPostgres)
	}
}

func TestConnect(t *testing.T) {
	d := connect(t)
	if err := d.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}
