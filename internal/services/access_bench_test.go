package services

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/uptrace/bun"
)

// BenchmarkAccess measures what authorization and connection discovery cost
// the metadata database. The execution runtime is a stub, so no target
// database time is included. SQLite needs no setup; PostgreSQL needs Docker.
//
//	go test ./internal/services -run '^$' -bench 'BenchmarkAccess/engine=sqlite' -benchmem -benchtime=200x
//	go test ./internal/services -run '^$' -bench 'BenchmarkAccess/engine=postgres' -benchmem -benchtime=200x
//
// Rechecking a list through a restricting policy takes seconds for the large
// organization; select grant=restricted on its own with a smaller -benchtime.
//
// Besides the standard columns it reports, per operation, the metadata
// queries, the rows they returned, and the time spent in them, and the
// latency percentiles of the individual operations. p99 is omitted below 100
// samples. ns/op, B/op, and allocs/op include the query-counting hook.

const benchPageSize = 25

// benchWorkspaceConnections is how many connections each workspace holds in
// the spread layout, so the listed workspace stays the same size while the
// organization grows.
const benchWorkspaceConnections = 25

type benchGrant string

const (
	// grantInherited is one binding on the workspace.
	grantInherited benchGrant = "inherited"
	// grantDirect and grantTeam bind every connection to the account or to
	// its team.
	grantDirect benchGrant = "direct"
	grantTeam   benchGrant = "team"
	// grantExpired is grantDirect with every second binding expired.
	grantExpired benchGrant = "expired"
	// grantSpread is grantDirect with the connections spread over workspaces.
	grantSpread benchGrant = "spread"
	// grantRestricted is grantInherited under a policy decorator that denies
	// every second connection.
	grantRestricted benchGrant = "restricted"
)

var benchGrants = []benchGrant{grantInherited, grantDirect, grantTeam, grantExpired, grantSpread, grantRestricted}

// queryStats is a bun hook that totals the metadata queries of a benchmark.
type queryStats struct {
	queries, rows int64
	elapsed       time.Duration
}

func (s *queryStats) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context { return ctx }

func (s *queryStats) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	s.queries++
	s.elapsed += time.Since(event.StartTime)
	if event.Err != nil {
		return
	}
	// Bun reports no result for SELECT EXISTS, which returns one row.
	if event.Result == nil {
		s.rows++
		return
	}
	if n, err := event.Result.RowsAffected(); err == nil {
		s.rows += n
	}
}

// benchRuntime answers session calls without a target database.
type benchRuntime struct{ execution.Runtime }

func (benchRuntime) Open(_ context.Context, req execution.OpenRequest) (execution.SessionInfo, error) {
	return execution.SessionInfo{ID: "bench", Scope: req.Scope}, nil
}

func (benchRuntime) Get(_ context.Context, sc execution.Scope, id execution.SessionID) (execution.SessionInfo, error) {
	return execution.SessionInfo{ID: id, Scope: sc}, nil
}

func (benchRuntime) Query(context.Context, execution.Scope, execution.QueryRequest) (execution.QueryResult, error) {
	return execution.QueryResult{Result: &result.ResultSet{}}, nil
}

// denyingPolicy denies the listed connections after consulting role bindings,
// in the order the edition policy decorators are composed.
type denyingPolicy struct {
	access.PolicyEvaluator
	denied map[int64]bool
}

var _ access.Restricting = denyingPolicy{}

func (denyingPolicy) RestrictsRoleBindings() {}

func (p denyingPolicy) Can(ctx context.Context, accountID, orgID int64, ownerType, resourceType string, resourceID int64, permission string) bool {
	return p.PolicyEvaluator.Can(ctx, accountID, orgID, ownerType, resourceType, resourceID, permission) &&
		(resourceType != "connection" || !p.denied[resourceID])
}

type accessFixture struct {
	svc         *Services
	deps        Deps
	orgID       int64
	workspaceID int64
	// reader holds conn:read and conn:dql through the grant under test,
	// operator holds conn:execute on the workspace, and guest is an
	// organization member with no connection permission.
	reader, operator, guest access.Principal
	// allowed is a connection the reader may use. refused is one the grant
	// leaves out, or 0 when it covers all of them.
	allowed, refused int64
	// visible is how many connections of the workspace the reader can list.
	visible int
}

func newAccessFixture(tb testing.TB, driver, dsn string, grant benchGrant, connections int) *accessFixture {
	tb.Helper()
	ctx := context.Background()
	deps := newTestDepsOver(tb, driver, dsn)
	deps.Runtime = benchRuntime{}
	denied := map[int64]bool{}
	if grant == grantRestricted {
		deps.Policy = denyingPolicy{PolicyEvaluator: deps.Enforcer, denied: denied}
	}
	must := mustFor(tb)
	must(settings.InitializeInstanceBaseURL(ctx, deps.DB, "https://sqlwarden.example.com"))
	svc, _, err := Build(deps)
	must(err)
	org, owner := seedOwnedOrg(tb, svc, deps, "bench")
	f := &accessFixture{svc: svc, deps: deps, orgID: org.ID}

	f.reader, f.operator, f.guest = seedBenchMember(tb, deps, org.ID, "reader"), seedBenchMember(tb, deps, org.ID, "operator"), seedBenchMember(tb, deps, org.ID, "guest")

	perWorkspace := connections
	if grant == grantSpread {
		perWorkspace = benchWorkspaceConnections
	}
	workspaceID, connIDs := seedBenchConnections(tb, svc, deps, org.ID, owner.ID, connections, perWorkspace)
	f.workspaceID = workspaceID

	bindBenchRole(tb, deps, org.ID, database.RoleBinding{
		RoleID:      createBenchRole(tb, deps, org.ID, "operator", "workspace", access.PermConnExecute),
		SubjectType: access.SubjectTypeAccount, SubjectID: f.operator.Subject.ID,
		ResourceType: "workspace", ResourceID: f.workspaceID,
	})

	f.allowed = connIDs[0]
	f.visible = min(perWorkspace, connections)
	subjectType, subjectID := access.SubjectTypeAccount, f.reader.Subject.ID
	switch grant {
	case grantInherited, grantRestricted:
		bindBenchRole(tb, deps, org.ID, database.RoleBinding{
			RoleID:      createBenchRole(tb, deps, org.ID, "reader", "workspace", access.PermConnRead, access.PermConnDQL),
			SubjectType: subjectType, SubjectID: subjectID,
			ResourceType: "workspace", ResourceID: f.workspaceID,
		})
		if grant == grantRestricted {
			for i := 1; i < len(connIDs); i += 2 {
				denied[connIDs[i]] = true
			}
		}
	case grantTeam:
		team, err := deps.DB.InsertTeam(ctx, org.ID, "readers", "Readers")
		must(err)
		must(deps.DB.AddTeamMember(ctx, team.ID, f.reader.Subject.ID))
		subjectType, subjectID = access.SubjectTypeTeam, team.ID
		fallthrough
	default:
		expired := time.Now().Add(-time.Hour)
		roleID := createBenchRole(tb, deps, org.ID, "reader", "connection", access.PermConnRead, access.PermConnDQL)
		bindings := make([]database.RoleBinding, len(connIDs))
		for i, id := range connIDs {
			bindings[i] = database.RoleBinding{RoleID: roleID, SubjectType: subjectType, SubjectID: subjectID, ResourceType: "connection", ResourceID: id}
			if grant == grantExpired && i%2 == 1 {
				bindings[i].ExpiresAt = &expired
			}
		}
		bindBenchRole(tb, deps, org.ID, bindings...)
	}
	if grant == grantExpired || grant == grantRestricted {
		f.refused = connIDs[1]
		f.visible = (connections + 1) / 2
	}
	return f
}

func createBenchRole(tb testing.TB, deps Deps, orgID int64, name, scope string, permissions ...string) int64 {
	tb.Helper()
	id, err := deps.Enforcer.CreateRole(context.Background(), orgID, nil, name, "", scope, permissions)
	mustFor(tb)(err)
	return id
}

func bindBenchRole(tb testing.TB, deps Deps, orgID int64, bindings ...database.RoleBinding) {
	tb.Helper()
	for i := range bindings {
		bindings[i].OrgID, bindings[i].CreatedAt = orgID, time.Now()
	}
	_, err := deps.DB.NewInsert().Model(&bindings).Exec(context.Background())
	mustFor(tb)(err)
}

func mustFor(tb testing.TB) func(error) {
	return func(err error) {
		tb.Helper()
		if err != nil {
			tb.Fatal(err)
		}
	}
}

// seedBenchMember adds an organization member with a session, so requests pass
// the same checks as a signed-in account.
func seedBenchMember(tb testing.TB, deps Deps, orgID int64, name string) access.Principal {
	tb.Helper()
	ctx, must := context.Background(), mustFor(tb)
	account, err := deps.DB.InsertAccount(ctx, name+"@example.com", name, nil)
	must(err)
	must(deps.DB.AddOrgMember(ctx, orgID, account.ID))
	expires := time.Now().Add(24 * time.Hour)
	session, err := deps.DB.InsertAuthSession(ctx, account.ID, expires, "bench", "127.0.0.1", database.SessionAuth{Method: "password"})
	must(err)
	must(deps.DB.EnsureOrgAccessSession(ctx, session.ID, orgID, account.ID, expires))
	p := accountPrincipal(account.ID)
	p.Credential = access.CredentialInfo{Kind: access.CredentialSession, ID: session.ID}
	return p
}

// seedBenchConnections creates connections in workspaces of perWorkspace each
// and returns the first workspace and all connection IDs.
func seedBenchConnections(tb testing.TB, svc *Services, deps Deps, orgID, ownerID int64, connections, perWorkspace int) (int64, []int64) {
	tb.Helper()
	ctx, must := context.Background(), mustFor(tb)
	var workspaceID int64
	var connIDs []int64
	for len(connIDs) < connections {
		in := catalog.CreateWorkspaceInput{Name: fmt.Sprintf("Workspace %d", len(connIDs)/perWorkspace)}
		in.OrgID = orgID
		ws, err := svc.Catalog.CreateWorkspace(ctx, accountPrincipal(ownerID), in)
		must(err)
		if workspaceID == 0 {
			workspaceID = ws.ID
		}
		must(deps.DB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			for range min(perWorkspace, connections-len(connIDs)) {
				conn, err := deps.DB.InsertConnectionWithExecutor(ctx, tx, ws.ID, nil, fmt.Sprintf("connection-%04d", len(connIDs)), "postgres", "restricted")
				if err != nil {
					return err
				}
				connIDs = append(connIDs, conn.ID)
			}
			return nil
		}))
	}
	return workspaceID, connIDs
}

func (f *accessFixture) ref(connectionID int64) access.ConnRef {
	return access.ConnRef{OrgID: f.orgID, WorkspaceID: f.workspaceID, ConnectionID: connectionID}
}

func (f *accessFixture) list(ctx context.Context, p access.Principal, pageSize, wantTotal int) error {
	page, err := f.svc.Catalog.ListConnections(ctx, p, catalog.ListConnectionsInput{OrgID: f.orgID, WorkspaceID: f.workspaceID, Page: 1, PageSize: pageSize})
	if err != nil {
		return err
	}
	if page.Total != wantTotal || len(page.Items) != min(wantTotal, pageSize) {
		return fmt.Errorf("listed %d of %d connections, want %d of %d", len(page.Items), page.Total, min(wantTotal, pageSize), wantTotal)
	}
	return nil
}

func (f *accessFixture) open(ctx context.Context, p access.Principal, connectionID int64) error {
	_, err := f.svc.Query.Connect(ctx, p, f.ref(connectionID))
	return err
}

func (f *accessFixture) read(ctx context.Context, p access.Principal, connectionID int64) error {
	_, err := f.svc.Query.Execute(ctx, p, query.ExecuteInput{Ref: f.ref(connectionID), SessionID: "bench", SQL: "SELECT id FROM orders WHERE id = 1"})
	return err
}

func (f *accessFixture) wantForbidden(err error) error {
	if !errors.Is(err, access.ErrForbidden) {
		return fmt.Errorf("error = %v, want %v", err, access.ErrForbidden)
	}
	return nil
}

type accessOp struct {
	name string
	run  func(context.Context) error
}

// ops are the measured operations. Each checks its outcome, so a benchmark
// fails when a total or an access decision changes.
func (f *accessFixture) ops(grant benchGrant) []accessOp {
	ops := []accessOp{
		{"check", func(ctx context.Context) error {
			if !f.deps.Policy.Can(ctx, f.reader.Subject.ID, f.orgID, "org", "connection", f.allowed, access.PermConnDQL) {
				return errors.New("reader lost conn:dql")
			}
			return nil
		}},
		{"list", func(ctx context.Context) error { return f.list(ctx, f.reader, benchPageSize, f.visible) }},
		{"open", func(ctx context.Context) error { return f.open(ctx, f.reader, f.allowed) }},
		{"read", func(ctx context.Context) error { return f.read(ctx, f.reader, f.allowed) }},
		{"open-denied", func(ctx context.Context) error { return f.wantForbidden(f.open(ctx, f.guest, f.allowed)) }},
	}
	if grant == grantInherited {
		ops = append(ops,
			accessOp{"list-page100", func(ctx context.Context) error { return f.list(ctx, f.reader, 4*benchPageSize, f.visible) }},
			accessOp{"read-broad", func(ctx context.Context) error { return f.read(ctx, f.operator, f.allowed) }},
		)
	}
	return ops
}

func BenchmarkAccess(b *testing.B) {
	b.Run("engine=sqlite", func(b *testing.B) {
		benchmarkAccess(b, "sqlite", "SELECT sqlite_version()", "", func(b *testing.B) string {
			return b.TempDir() + "/bench.db"
		})
	})
	b.Run("engine=postgres", func(b *testing.B) {
		ctx := context.Background()
		container, err := tcpostgres.Run(ctx, "postgres:16-alpine", tcpostgres.WithUsername("bench"), tcpostgres.WithPassword("bench"), tcpostgres.WithDatabase("bench"), tcpostgres.BasicWaitStrategies())
		testcontainers.CleanupContainer(b, container)
		if err != nil {
			b.Fatal(err)
		}
		dsn, err := container.ConnectionString(ctx, "sslmode=disable")
		if err != nil {
			b.Fatal(err)
		}
		admin := newTestDepsOver(b, "postgres", dsn).DB
		created := 0
		// Autovacuum keeps planner statistics current in a running server;
		// SQLWarden never analyzes its SQLite database.
		benchmarkAccess(b, "postgres", "SHOW server_version", "ANALYZE", func(b *testing.B) string {
			created++
			name := fmt.Sprintf("bench_%d", created)
			if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
				b.Fatal(err)
			}
			return strings.Replace(dsn, "/bench?", "/"+name+"?", 1)
		})
	})
}

func benchmarkAccess(b *testing.B, driver, versionQuery, afterSeed string, newDSN func(*testing.B) string) {
	versionPrinted := false
	for _, grant := range benchGrants {
		for _, connections := range []int{10, 100, 1000} {
			b.Run(fmt.Sprintf("grant=%s/connections=%d", grant, connections), func(b *testing.B) {
				ctx := context.Background()
				f := newAccessFixture(b, driver, newDSN(b), grant, connections)
				if afterSeed != "" {
					if _, err := f.deps.DB.ExecContext(ctx, afterSeed); err != nil {
						b.Fatal(err)
					}
				}
				if !versionPrinted {
					var version string
					if err := f.deps.DB.QueryRowContext(ctx, versionQuery).Scan(&version); err != nil {
						b.Fatal(err)
					}
					// A benchmark configuration line, like goos. Logs of a
					// benchmark with sub-benchmarks are not printed.
					fmt.Printf("%s-version: %s\n", driver, version)
					versionPrinted = true
				}
				stats := &queryStats{}
				f.deps.DB.AddQueryHook(stats)
				for _, op := range f.ops(grant) {
					b.Run("op="+op.name, func(b *testing.B) { measureAccess(b, stats, op.run) })
				}
			})
		}
	}
}

func measureAccess(b *testing.B, stats *queryStats, run func(context.Context) error) {
	ctx := context.Background()
	samples := make([]time.Duration, b.N)
	*stats = queryStats{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range samples {
		start := time.Now()
		if err := run(ctx); err != nil {
			b.Fatal(err)
		}
		samples[i] = time.Since(start)
	}
	b.StopTimer()

	n := float64(b.N)
	b.ReportMetric(float64(stats.queries)/n, "queries/op")
	b.ReportMetric(float64(stats.rows)/n, "rows/op")
	b.ReportMetric(float64(stats.elapsed.Microseconds())/n, "db-µs/op")
	slices.SortFunc(samples, cmp.Compare[time.Duration])
	b.ReportMetric(percentileMicros(samples, 50), "p50-µs")
	b.ReportMetric(percentileMicros(samples, 95), "p95-µs")
	if b.N >= 100 {
		b.ReportMetric(percentileMicros(samples, 99), "p99-µs")
	}
}

// percentileMicros is the nearest-rank percentile of sorted samples.
func percentileMicros(sorted []time.Duration, p int) float64 {
	rank := (len(sorted)*p + 99) / 100
	return float64(sorted[max(rank, 1)-1].Nanoseconds()) / 1e3
}

// TestAccessBenchmarkOperations runs every benchmarked operation once, and
// checks that access the grants leave out or lose is refused at once, so an
// optimization measured by BenchmarkAccess cannot pass by changing results.
func TestAccessBenchmarkOperations(t *testing.T) {
	for _, grant := range benchGrants {
		t.Run(string(grant), func(t *testing.T) {
			ctx := context.Background()
			f := newAccessFixture(t, "sqlite", t.TempDir()+"/bench.db", grant, 10)
			for _, op := range f.ops(grant) {
				if err := op.run(ctx); err != nil {
					t.Errorf("%s: %v", op.name, err)
				}
			}
			if f.refused != 0 {
				if err := f.wantForbidden(f.open(ctx, f.reader, f.refused)); err != nil {
					t.Errorf("open a connection the grant leaves out: %v", err)
				}
			}

			if _, err := f.deps.DB.NewDelete().Model((*database.RoleBinding)(nil)).Where("role_id IN (SELECT id FROM roles WHERE name = 'reader')").Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := f.list(ctx, f.reader, benchPageSize, 0); err != nil {
				t.Errorf("list after the bindings are removed: %v", err)
			}
			if err := f.wantForbidden(f.read(ctx, f.reader, f.allowed)); err != nil {
				t.Errorf("read after the bindings are removed: %v", err)
			}
			if err := f.deps.DB.RemoveOrgMember(ctx, f.orgID, f.reader.Subject.ID); err != nil {
				t.Fatal(err)
			}
			if err := f.open(ctx, f.reader, f.allowed); !errors.Is(err, access.ErrNotFound) {
				t.Errorf("open after leaving the organization: error = %v, want %v", err, access.ErrNotFound)
			}
		})
	}
}

// TestOperationsLoadAuthorizationFactsOnce bounds the metadata queries of an
// operation, so a check that loads its own copy of the facts again is noticed.
func TestOperationsLoadAuthorizationFactsOnce(t *testing.T) {
	for _, grant := range []benchGrant{grantInherited, grantRestricted} {
		t.Run(string(grant), func(t *testing.T) {
			f := newAccessFixture(t, "sqlite", t.TempDir()+"/bench.db", grant, 10)
			stats := &queryStats{}
			f.deps.DB.AddQueryHook(stats)
			limits := map[string]int64{"open": 13, "read": 13, "read-broad": 13, "open-denied": 11}
			for _, op := range f.ops(grant) {
				limit, ok := limits[op.name]
				if !ok {
					continue
				}
				*stats = queryStats{}
				if err := op.run(context.Background()); err != nil {
					t.Fatalf("%s: %v", op.name, err)
				}
				if stats.queries > limit {
					t.Errorf("%s ran %d metadata queries, want at most %d", op.name, stats.queries, limit)
				}
			}
		})
	}
}
