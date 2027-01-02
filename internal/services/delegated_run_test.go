package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cursor"
	_ "github.com/sqlwarden/internal/engine/engines/postgres"
	"github.com/sqlwarden/internal/engine/enginetest"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/revocation"
	"github.com/sqlwarden/internal/settings"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

// sharedGrants is a grantTable that a test can change while reads run.
type sharedGrants struct {
	mu    sync.Mutex
	table *grantTable
}

func (g *sharedGrants) GetGrant(ctx context.Context, id string) (access.Grant, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.table.GetGrant(ctx, id)
}

func (g *sharedGrants) change(id string, change func(*access.Grant)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	grant := g.table.get(id)
	change(&grant)
	g.table.put(grant)
}

type targetCredentials struct{ driver, dsn string }

func (c targetCredentials) Resolve(context.Context, credentials.ConnectionRef) (credentials.Credentials, error) {
	return credentials.Credentials{Driver: c.driver, DSN: c.dsn}, nil
}

type anyTarget struct{}

func (anyTarget) Check(context.Context, string, string) error { return nil }

// targetFixture is a delegationFixture whose queries reach a real target
// database. admin watches that database from outside.
type targetFixture struct {
	*delegationFixture
	grants  *sharedGrants
	runtime *execution.LocalRuntime
	revoker revocation.Revoker
	admin   *sql.DB
}

func startTarget(t *testing.T) string {
	t.Helper()
	container, err := tcpostgres.Run(t.Context(), "postgres:16-alpine", tcpostgres.WithUsername("test"), tcpostgres.WithPassword("test"), tcpostgres.WithDatabase("target"), tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, container)
	mustFor(t)(err)
	dsn, err := container.ConnectionString(t.Context(), "sslmode=disable")
	mustFor(t)(err)
	return dsn
}

func newTargetFixture(t *testing.T, deps Deps, dsn string) *targetFixture {
	return newActionFixture(t, deps, targetCredentials{"postgres", dsn}, "pgx")
}

func newActionFixture(t *testing.T, deps Deps, target targetCredentials, driver string) *targetFixture {
	t.Helper()
	return newActionFixtureAs(t, deps, target, driver, target.dsn)
}

func newActionFixtureAs(t *testing.T, deps Deps, target credentials.Resolver, driver, adminDSN string) *targetFixture {
	t.Helper()
	must := mustFor(t)
	f := &targetFixture{delegationFixture: newDelegationFixture(t, deps)}
	f.grants = &sharedGrants{table: f.table}
	f.runtime = execution.NewLocal(execution.LocalConfig{Credentials: target, Policy: anyTarget{}, IdleTimeout: time.Hour})
	t.Cleanup(f.runtime.Shutdown)
	d := f.deps
	d.Runtime, d.Revoker = f.runtime, f.runtime
	d.Audit = audit.NewCoreWriter(audit.NewSQLStore(d.DB.DB), time.Now)
	g := newGraph(d)
	g.requirer = access.NewRequirer(directoryAdapter{store: d.DB}, d.Policy, access.WithGrants(f.grants),
		access.WithDenialRecorder(audit.NewDenialRecorder(d.Audit, d.Logger)))
	f.svc.Query, f.svc.Catalog = g.newQuery(), g.newCatalog()
	f.revoker = g.revoker
	f.svc.Settings = g.settings
	admin, err := sql.Open(driver, adminDSN)
	must(err)
	t.Cleanup(func() { _ = admin.Close() })
	// The connection of gate would otherwise stay open and count as a session.
	admin.SetMaxIdleConns(1)
	f.admin = admin
	_, err = admin.ExecContext(t.Context(), "DROP TABLE IF EXISTS edits")
	must(err)
	_, err = admin.ExecContext(t.Context(), "CREATE TABLE edits (id int)")
	must(err)
	return f
}

func (f *targetFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	mustFor(t)(f.admin.QueryRowContext(t.Context(), query, args...).Scan(&n))
	return n
}

// running counts the statements with marker that the target is running now.
func (f *targetFixture) running(t *testing.T, marker string) int {
	t.Helper()
	return f.count(t, "SELECT count(*) FROM pg_stat_activity WHERE pid <> pg_backend_pid() AND state = 'active' AND query LIKE '%' || $1 || '%'", marker)
}

func (f *targetFixture) awaitRunning(t *testing.T, marker string, want int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for f.running(t, marker) != want {
		if time.Now().After(deadline) {
			t.Fatalf("the target runs %d statements %q, want %d", f.running(t, marker), marker, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// awaitSessions waits for the target to end the backends of closed sessions.
func (f *targetFixture) awaitSessions(t *testing.T, want int) {
	t.Helper()
	const others = "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()"
	deadline := time.Now().Add(20 * time.Second)
	for f.count(t, others) != want {
		if time.Now().After(deadline) {
			t.Fatalf("the target has %d sessions, want %d", f.count(t, others), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type readOutcome struct {
	rs  *result.ResultSet
	err error
}

func (f *targetFixture) run(ctx context.Context, p access.Principal, requestID, statement string) readOutcome {
	rs, err := f.svc.Query.RunDelegatedRead(ctx, p, query.RunDelegatedReadInput{RequestID: requestID, ConnectionID: f.refs["x"].ConnectionID, SQL: statement})
	return readOutcome{rs, err}
}

func (f *targetFixture) start(ctx context.Context, p access.Principal, requestID, statement string) <-chan readOutcome {
	done := make(chan readOutcome, 1)
	go func() { done <- f.run(ctx, p, requestID, statement) }()
	return done
}

func awaitRead(t *testing.T, done <-chan readOutcome) readOutcome {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(20 * time.Second):
		t.Fatal("the delegated read did not end")
		return readOutcome{}
	}
}

func (f *targetFixture) inspectEdits(ctx context.Context, p access.Principal, id execution.SessionID) ([]metadata.Object, error) {
	scope := metadata.NewScopePath(metadata.ScopeSegment{Kind: "database", Name: "target"}, metadata.ScopeSegment{Kind: "schema", Name: "public"})
	return f.svc.Query.SchemaObjects(ctx, p, query.SchemaObjectsInput{Ref: f.refs["x"], ID: id, Refs: []metadata.ObjectRef{{Scope: scope, Kind: "table", Name: "edits"}}})
}

// requireDiscovery checks that p lists its connections and reads the columns of
// the table edits.
func (f *targetFixture) requireDiscovery(t *testing.T, p access.Principal) {
	t.Helper()
	if got, err := f.list(t, p); err != nil || got != "Billing/Production/x Support/Production/v" {
		t.Fatalf("list = %q, %v", got, err)
	}
	objects, err := f.inspectEdits(t.Context(), p, "")
	if err != nil || len(objects) != 1 || objects[0].Relational == nil || len(objects[0].Relational.Columns) != 1 || objects[0].Relational.Columns[0].Name != "id" {
		t.Fatalf("inspect = %+v, %v, want the table with its column id", objects, err)
	}
}

func requireConfirmedStop(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) || errors.Is(err, execution.ErrStopUnconfirmed) {
		t.Fatalf("stopped read = %v, want a confirmed %v", err, want)
	}
}

func TestReadOnlyEngines(t *testing.T) {
	var enabled []string
	for _, set := range engine.Engines() {
		if set.Capabilities[engine.CapabilityReadOnly] {
			enabled = append(enabled, string(set.Engine.ID))
		}
	}
	if !slices.Equal(enabled, []string{"cockroachdb", "mariadb", "mysql", "oracle", "postgres", "sqlite", "sqlserver", "tidb", "yugabyte"}) {
		t.Fatalf("read-only engines = %v", enabled)
	}
}

func TestAgentSessionLimitsPostgres(t *testing.T) {
	f := newTargetFixture(t, newTestDeps(t), startTarget(t))
	p := f.delegate(t, access.CredentialAPIKey)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	admin := accountPrincipal(f.alice)
	admin.InstanceAdmin = true
	_, err := f.svc.Settings.UpdateInstance(ctx, admin, settings.UpdateInstanceInput{AgentMaxActionSeconds: new(int64(60)), AgentMaxActionsPerMinute: new(100)})
	mustFor(t)(err)
	results := make(chan error, 50)
	for i := range 50 {
		go func() {
			results <- f.run(ctx, p, fmt.Sprintf("agent-%d", i), "SELECT pg_sleep(600) AS held_action").err
		}()
	}
	const others = "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()"
	deadline := time.After(20 * time.Second)
	sample := time.NewTicker(10 * time.Millisecond)
	defer sample.Stop()
	for refused := 0; refused < 48; {
		if n := f.count(t, others); n > 2 {
			t.Fatalf("target has %d agent sessions, want at most 2", n)
		}
		select {
		case err := <-results:
			requireAgentSessionLimit(t, err)
			refused++
		case <-deadline:
			t.Fatal("waiting for 48 refusals")
		case <-sample.C:
		}
	}
	f.awaitRunning(t, "held_action", 2)
	t.Log("pg_stat_activity: two of 50 actions running; 48 refused")
	setLimit := func(limit int) {
		_, err := f.svc.Settings.UpdateInstance(ctx, admin, settings.UpdateInstanceInput{AgentMaxSessionsPerGrant: &limit})
		mustFor(t)(err)
	}
	setLimit(1)
	store := audit.NewSQLStore(f.deps.DB.DB)
	before, err := store.Events(ctx, 0)
	mustFor(t)(err)
	requireAgentSessionLimit(t, f.run(ctx, p, "lower", "SELECT 1").err)
	after, err := store.Events(ctx, 0)
	mustFor(t)(err)
	if len(after) != len(before) {
		t.Fatal("agent session refusal wrote an audit event")
	}
	f.awaitRunning(t, "held_action", 2)
	setLimit(3)
	mustFor(t)(f.run(ctx, p, "higher", "SELECT 1").err)
	cancel()
	for range 2 {
		requireConfirmedStop(t, <-results, context.Canceled)
	}
	f.awaitSessions(t, 0)
}

func requireAgentSessionLimit(t *testing.T, err error) {
	t.Helper()
	var failure *execution.Failure
	if !errors.Is(err, execution.ErrAgentSessionLimit) || !errors.As(err, &failure) || !failure.Retryable || failure.Code != execution.FailureLimitExceeded {
		t.Fatalf("agent action error = %v, want retryable agent session limit", err)
	}
}

func TestAgentActionLimitsPostgres(t *testing.T) {
	f := newTargetFixture(t, newTestDeps(t), startTarget(t))
	ctx := t.Context()
	p := f.delegate(t, access.CredentialAPIKey)
	f.grants.change(p.Credential.GrantID, func(g *access.Grant) { g.MaxRows = 0 })
	admin := accountPrincipal(f.alice)
	admin.InstanceAdmin = true
	update := func(in settings.UpdateInstanceInput) {
		_, err := f.svc.Settings.UpdateInstance(ctx, admin, in)
		mustFor(t)(err)
	}
	check := func(sql string, rows int, reason string) {
		t.Helper()
		out := f.run(ctx, p, "1", sql)
		mustFor(t)(out.err)
		rs := out.rs
		if len(rs.Rows) != rows || rs.RowsReturned != rows || rs.TruncationReason != reason || rs.Truncated != (reason != "") || *rs.Exhausted == rs.Truncated || rs.QueryCursorID != "" {
			t.Fatalf("rows=%d, reason=%q, truncated=%t, exhausted=%v", len(rs.Rows), rs.TruncationReason, rs.Truncated, *rs.Exhausted)
		}
	}
	check("SELECT generate_series(1,500)", 500, "")
	check("SELECT generate_series(1,501)", 500, cursor.TruncationReasonMaxRows)
	update(settings.UpdateInstanceInput{AgentMaxResultRows: new(2)})
	check("SELECT generate_series(1,3)", 2, cursor.TruncationReasonMaxRows)
	update(settings.UpdateInstanceInput{AgentMaxResultBytes: new(int64(150000))})
	check("SELECT repeat('x',100000) FROM generate_series(1,2)", 1, cursor.TruncationReasonMaxBytes)
	update(settings.UpdateInstanceInput{AgentMaxActionSeconds: new(int64(1))})
	slow, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	done := f.start(slow, p, "slow", "SELECT pg_sleep(600) AS action_deadline")
	f.awaitRunning(t, "action_deadline", 1)
	requireConfirmedStop(t, awaitRead(t, done).err, context.DeadlineExceeded)
	mustFor(t)(slow.Err())
	f.awaitRunning(t, "action_deadline", 0)
	update(settings.UpdateInstanceInput{AgentMaxActionsPerMinute: new(5)})
	var rate *query.AgentActionRateError
	if _, err := f.svc.Query.RunDelegatedRead(ctx, p, query.RunDelegatedReadInput{RequestID: "rate", ConnectionID: f.refs["v"].ConnectionID, SQL: "SELECT 1"}); !errors.As(err, &rate) {
		t.Fatalf("rate refusal = %v", err)
	}
	update(settings.UpdateInstanceInput{AgentMaxActionsPerMinute: new(6)})
	mustFor(t)(f.inspect(t, p, "x"))
	check("SELECT 1", 1, "")
}

func TestAgentActionAuditPostgres(t *testing.T) {
	f := newTargetFixture(t, newTestDeps(t), startTarget(t))
	ctx := t.Context()
	p := f.delegate(t, access.CredentialOAuthToken)
	mustFor(t)(f.run(ctx, p, "ok", "SELECT 1").err)
	if err := f.run(ctx, p, "write", "DELETE FROM edits").err; !errors.Is(err, query.ErrForbidden) {
		t.Fatalf("write error = %v", err)
	}
	_, err := f.admin.ExecContext(ctx, "CREATE FUNCTION write_edit() RETURNS int LANGUAGE sql AS 'INSERT INTO edits VALUES (1) RETURNING id'")
	mustFor(t)(err)
	if err := f.run(ctx, p, "function", "SELECT write_edit()").err; !errors.Is(err, execution.ErrReadOnlyViolation) {
		t.Fatalf("writing function error = %v", err)
	}
	if out := f.run(ctx, p, "nan", "SELECT 'NaN'::float8"); out.err != nil || out.rs.Rows[0][0].Type != result.ValueTypeText || out.rs.Rows[0][0].Text != "NaN" {
		t.Fatalf("NaN result = %v, %v", out.rs, out.err)
	}
	if out := f.run(ctx, p, "divide", "SELECT 1 / 0"); out.err == nil || out.rs != nil {
		t.Fatalf("division by zero = %v, %v", out.rs, out.err)
	}
	f.grants.change(p.Credential.GrantID, func(g *access.Grant) { g.MaxBytes = 1 })
	if out := f.run(ctx, p, "big", "SELECT 1"); !errors.Is(out.err, query.ErrRowTooLarge) || out.rs != nil {
		t.Fatalf("oversized result = %v, %v", out.rs, out.err)
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(ctx, 0)
	mustFor(t)(err)
	if len(events) != 6 || events[0].Action != "agent.action" || events[0].Outcome != audit.OutcomeSuccess || events[0].Metadata["rows"] != "1" ||
		events[1].Action != audit.ActionAccessDenied || events[1].Outcome != audit.OutcomeDenied ||
		events[2].Action != "agent.action" || events[2].Outcome != audit.OutcomeFailure || events[2].DecisionReason != "read_only_violation" ||
		events[3].Action != "agent.action" || events[3].Outcome != audit.OutcomeSuccess || events[3].Metadata["rows"] != "1" ||
		events[4].Action != "agent.action" || events[4].Outcome != audit.OutcomeFailure || events[4].DecisionReason != "failed" ||
		events[5].Action != "agent.action" || events[5].Outcome != audit.OutcomeFailure || events[5].DecisionReason != "result_too_large" {
		t.Fatalf("events = %+v", events)
	}
	for _, e := range events {
		if e.Metadata["grant_id"] != p.Credential.GrantID || e.Actor.ClientID != p.Credential.ClientID ||
			e.Actor.CredentialID != p.Credential.ID || e.ResourceID != fmt.Sprint(f.refs["x"].ConnectionID) {
			t.Errorf("event = %+v", e)
		}
	}
}

func TestDelegatedReadOnlyPostgres(t *testing.T) {
	dsn := startTarget(t)
	f := newTargetFixture(t, newTestDeps(t), dsn)
	f.checkReadOnly(t, targetCredentials{"postgres", dsn}, `SELECT set_config('default_transaction_read_only','off',false)`, `CREATE FUNCTION write_edit() RETURNS int LANGUAGE plpgsql AS $$
 BEGIN
   PERFORM set_config('default_transaction_read_only','off',false);
   INSERT INTO edits VALUES(1);
   RETURN 1;
 END $$`)
	f.awaitSessions(t, 0)
}

func TestDelegatedReadOnlyMySQL(t *testing.T) {
	ctx, must := t.Context(), mustFor(t)
	container, err := tcmysql.Run(ctx, "mysql:8.0.36", testcontainers.WithCmd("--log-bin-trust-function-creators=1"))
	testcontainers.CleanupContainer(t, container)
	must(err)
	dsn, err := container.ConnectionString(ctx, "multiStatements=true")
	must(err)
	target := targetCredentials{"mysql", dsn}
	f := newActionFixture(t, newTestDeps(t), target, "mysql")
	_, err = f.deps.DB.DB.NewUpdate().Table("connections").Set("driver = ?", target.driver).Where("id = ?", f.refs["x"].ConnectionID).Exec(ctx)
	must(err)
	_, err = f.admin.ExecContext(ctx, "CREATE FUNCTION allow_changes() RETURNS int BEGIN SET SESSION transaction_read_only=OFF; RETURN 1; END")
	must(err)
	f.checkReadOnly(t, target, "SELECT allow_changes()", `CREATE FUNCTION write_edit() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO edits VALUES(1); RETURN 1; END`)
	p := f.delegate(t, access.CredentialAPIKey)
	done := f.start(ctx, p, "slow", "SELECT SLEEP(600) AS slow_action")
	f.awaitMySQL(t, "AND INFO LIKE '%slow_action%'", 1)
	f.svc.Query.CancelDelegatedRead(ctx, p, "slow")
	requireConfirmedStop(t, awaitRead(t, done).err, context.Canceled)
	f.awaitMySQL(t, "", 0)
	f.grants.change(string(access.CredentialAPIKey), func(g *access.Grant) { g.MaxDuration = time.Second })
	requireConfirmedStop(t, f.run(ctx, p, "deadline", "SELECT SLEEP(600)").err, context.DeadlineExceeded)
	f.awaitMySQL(t, "", 0)
}

func (f *targetFixture) awaitMySQL(t *testing.T, condition string, want int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for f.count(t, "SELECT COUNT(*) FROM information_schema.processlist WHERE DB=DATABASE() AND ID<>CONNECTION_ID() "+condition) != want {
		if time.Now().After(deadline) {
			t.Fatalf("expected %d other MySQL sessions", want)
		}
	}
}

func (f *targetFixture) checkReadOnly(t *testing.T, target targetCredentials, disable, create string) {
	ctx, must := t.Context(), mustFor(t)
	_, err := f.admin.ExecContext(ctx, create)
	must(err)
	const write = "SELECT write_edit()"
	const script = "SELECT 1; COMMIT; INSERT INTO edits VALUES (2)"
	unchanged := func(t *testing.T) {
		if f.count(t, "SELECT COUNT(*) FROM edits") != 0 {
			t.Fatal("target changed")
		}
	}
	p := f.delegate(t, access.CredentialAPIKey)
	if err := f.run(ctx, p, "write", write).err; !errors.Is(err, execution.ErrReadOnlyViolation) {
		t.Fatalf("writing function error = %T", err)
	}
	if err := f.run(ctx, p, "script", script).err; !errors.Is(err, query.ErrForbidden) {
		t.Fatalf("script error = %T", err)
	}
	unchanged(t)
	driver, err := engine.New(target.driver)
	must(err)
	must(driver.Connect(ctx, engine.ConnectionConfig{DSN: target.dsn}))
	defer func() { must(driver.Close()) }()
	pool := driver.(interface{ DB() *sql.DB }).DB()
	enginetest.RunReadOnlyContract(t, driver.(engine.ReadOnlyDriver), write, script, func(t *testing.T) {
		unchanged(t)
		if pool.Stats().InUse != 0 {
			t.Fatal("transaction still holds a connection")
		}
	})
	controller := driver.(transaction.Controller)
	must(controller.BeginTx(ctx))
	if _, err := driver.(engine.ReadOnlyDriver).ReadOnly(); !errors.Is(err, engine.ErrReadOnlyTransactionOpen) {
		t.Fatalf("open manual transaction: %T", err)
	}
	must(controller.Rollback(ctx))
	f.checkRuntimeReadOnly(t, disable, unchanged)
	f.checkManualTransaction(t)
}

func (f *targetFixture) checkRuntimeReadOnly(t *testing.T, disable string, unchanged func(*testing.T)) {
	ctx, must := t.Context(), mustFor(t)
	sc := execution.Scope{AccountID: "1", OrgID: "1", WorkspaceID: "1", ConnectionID: "1", GrantID: "g"}
	for _, stream := range []bool{false, true} {
		session, err := f.runtime.Open(ctx, execution.OpenRequest{Scope: sc, Ephemeral: true, ReadOnly: true, AgentLimits: execution.AgentSessionLimits{PerGrant: 2, PerAccount: 4, PerConnection: 20}})
		must(err)
		_, err = f.runtime.Query(ctx, sc, execution.QueryRequest{SessionID: session.ID, SQL: disable, UseCursor: stream})
		must(err)
		req := execution.QueryRequest{SessionID: session.ID, SQL: "SELECT write_edit()", UseCursor: stream}
		if _, err := f.runtime.Query(ctx, sc, req); !errors.Is(err, execution.ErrReadOnlyViolation) {
			t.Fatalf("cursor=%t, error = %T", stream, err)
		}
		unchanged(t)
		req.SQL = "SELECT 1 UNION ALL SELECT 2"
		req.PageSize = 1
		open, cancel := context.WithCancel(ctx)
		out, err := f.runtime.Query(open, sc, req)
		cancel()
		must(err)
		if stream {
			if out.CursorID == "" {
				t.Fatal("missing cursor")
			}
			last, err := f.runtime.Fetch(ctx, sc, execution.FetchRequest{SessionID: session.ID, CursorID: out.CursorID, PageSize: 2})
			must(err)
			if !last.Exhausted || len(last.Result.Rows) != 1 {
				t.Fatal("cursor lost its second page")
			}
			out, err = f.runtime.Query(ctx, sc, req)
			must(err)
			must(f.runtime.CloseCursor(ctx, sc, session.ID, out.CursorID))
			_, err = f.runtime.Query(ctx, sc, req)
			must(err)
			n, err := f.runtime.RevokeGrant(ctx, sc.GrantID)
			must(err)
			if n != 1 {
				t.Fatalf("revoked %d sessions, want 1", n)
			}
		}
		must(f.runtime.Close(ctx, sc, session.ID))
	}
}

func (f *targetFixture) checkManualTransaction(t *testing.T) {
	ctx, must := t.Context(), mustFor(t)
	editor := f.openEditor(t, accountPrincipal(f.alice))
	action, err := f.runtime.Open(ctx, execution.OpenRequest{Scope: editor.Scope, ReadOnly: true})
	must(err)
	defer func() { must(f.runtime.Close(ctx, action.Scope, action.ID)) }()
	for _, stream := range []bool{false, true} {
		out, err := f.runtime.Query(ctx, action.Scope, execution.QueryRequest{SessionID: action.ID, SQL: "SELECT id FROM edits", UseCursor: stream})
		must(err)
		if len(out.Result.Rows) != 0 {
			t.Fatalf("agent action saw the editor's uncommitted change, cursor=%t", stream)
		}
	}
	status, err := f.runtime.Status(ctx, editor.Scope, editor.ID)
	must(err)
	if !status.Open || status.PendingStatements != 1 {
		t.Fatal("agent action changed the manual transaction")
	}
	_, err = f.runtime.Rollback(ctx, editor.Scope, editor.ID)
	must(err)
	must(f.runtime.Close(ctx, editor.Scope, editor.ID))
}

func TestDelegatedReadsOnARealTarget(t *testing.T) {
	dsn := startTarget(t)
	for store, newDeps := range map[string]func(*testing.T) Deps{
		"sqlite":   func(t *testing.T) Deps { return newTestDeps(t) },
		"postgres": postgresDeps(t),
	} {
		t.Run(store, func(t *testing.T) {
			for i, revoked := range delegatedKinds {
				t.Run("revoke "+string(revoked), func(t *testing.T) {
					testRevokedGrantStopsAlone(t, newTargetFixture(t, newDeps(t), dsn), revoked, delegatedKinds[1-i])
				})
			}
			t.Run("stops", func(t *testing.T) { testDelegatedStops(t, newTargetFixture(t, newDeps(t), dsn)) })
			t.Run("limits", func(t *testing.T) { testDelegatedLimits(t, newTargetFixture(t, newDeps(t), dsn)) })
		})
	}
}

// openEditor connects Alice and leaves an insert in an open transaction.
func (f *targetFixture) openEditor(t *testing.T, alice access.Principal) execution.SessionInfo {
	t.Helper()
	must, ctx, x := mustFor(t), t.Context(), f.refs["x"]
	editor, err := f.svc.Query.Connect(ctx, alice, x)
	must(err)
	_, err = f.runtime.SetMode(ctx, editor.Scope, editor.ID, execution.TxModeManual)
	must(err)
	_, err = f.svc.Query.Execute(ctx, alice, query.ExecuteInput{Ref: x, SessionID: editor.ID, SQL: "INSERT INTO edits VALUES (1)"})
	must(err)
	return editor
}

// discoverReadAndCancel takes each principal through list, inspect, a bounded
// read and a canceled read. The first one fills the metadata cache from the target.
func (f *targetFixture) discoverReadAndCancel(t *testing.T, principals ...access.Principal) {
	t.Helper()
	ctx := t.Context()
	for _, p := range principals {
		f.requireDiscovery(t, p)
		if out := f.run(ctx, p, "bounded", "SELECT generate_series(1, 50)"); out.err != nil || len(out.rs.Rows) != 10 {
			t.Fatalf("bounded read = %+v, %v, want the 10 rows of the grant", out.rs, out.err)
		}
		canceled := f.start(ctx, p, "canceled", "SELECT pg_sleep(600) AS canceled_read")
		f.awaitRunning(t, "canceled_read", 1)
		f.svc.Query.CancelDelegatedRead(ctx, p, "canceled")
		requireConfirmedStop(t, awaitRead(t, canceled).err, context.Canceled)
		f.awaitRunning(t, "canceled_read", 0)
	}
}

func (f *targetFixture) requireRefused(t *testing.T, p access.Principal) {
	t.Helper()
	ctx := t.Context()
	_, listErr := f.svc.Catalog.ListDelegatedConnections(ctx, p)
	_, inspectErr := f.inspectEdits(ctx, p, "")
	for name, err := range map[string]error{"list": listErr, "inspect": inspectErr, "read": f.run(ctx, p, "next", "SELECT 1").err} {
		if !errors.Is(err, access.ErrForbidden) {
			t.Errorf("%s after the revocation = %v, want ErrForbidden", name, err)
		}
	}
	f.requireRevocationAudit(t, p)
}

func (f *targetFixture) requireRevocationAudit(t *testing.T, p access.Principal) {
	t.Helper()
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	denials := 0
	for _, event := range events {
		if event.Action != audit.ActionAccessDenied || event.DecisionReason != access.DenyReasonGrantRevoked {
			continue
		}
		denials++
		actor := event.Actor
		if event.Outcome != audit.OutcomeDenied || event.OrgID == nil || *event.OrgID != f.orgA ||
			actor.SubjectKind != string(access.SubjectAccount) || actor.SubjectID == nil || *actor.SubjectID != p.Subject.ID ||
			actor.CredentialKind != string(p.Credential.Kind) || actor.CredentialID != p.Credential.ID || actor.ClientID != p.Credential.ClientID ||
			len(event.Metadata) != 1 || event.Metadata["grant_id"] != p.Credential.GrantID {
			t.Errorf("unexpected audit attribution: %+v", event)
		}
	}
	if denials != 3 {
		t.Errorf("recorded %d revoked-grant denials; want one for each of list, inspect, and read", denials)
	}
}

// Alice has an open transaction in the editor while clients read under grants g
// and h. Revoking g stops its read only.
func testRevokedGrantStopsAlone(t *testing.T, f *targetFixture, g, h access.CredentialKind) {
	must, ctx := mustFor(t), t.Context()
	alice, x := accountPrincipal(f.alice), f.refs["x"]
	editor := f.openEditor(t, alice)
	gate, err := f.admin.Conn(ctx)
	must(err)
	defer func() { _ = gate.Close() }()
	_, err = gate.ExecContext(ctx, "SELECT pg_advisory_lock(42)")
	must(err)
	pg, ph := f.delegate(t, g), f.delegate(t, h)
	f.discoverReadAndCancel(t, pg, ph)
	readG := f.start(ctx, pg, "g-read", "SELECT pg_sleep(600) AS g_read")
	readH := f.start(ctx, ph, "h-read", "SELECT pg_advisory_lock_shared(42) AS h_read")
	f.awaitRunning(t, "g_read", 1)
	f.awaitRunning(t, "h_read", 1)

	f.svc.Query.CancelDelegatedRead(ctx, ph, "g-read")
	f.svc.Query.CancelDelegatedRead(ctx, alice, "g-read")
	f.svc.Query.CancelDelegatedRead(ctx, pg, "h-read")
	if sessions, err := f.runtime.List(ctx, execution.SessionFilter{AccountID: fmt.Sprint(f.alice)}); err != nil || len(sessions) != 1 || sessions[0].ID != editor.ID {
		t.Fatalf("listed sessions = %+v, %v, want the editor's only", sessions, err)
	}
	// PostgreSQL shows a prepared statement as idle between its parse and its
	// execution, so one look can miss a read that has just started.
	f.awaitRunning(t, "g_read", 1)
	f.awaitRunning(t, "h_read", 1)
	select {
	case out := <-readG:
		t.Fatalf("a foreign cancel stopped a read: %v", out.err)
	case out := <-readH:
		t.Fatalf("a foreign cancel stopped a read: %v", out.err)
	default:
	}

	now := time.Now()
	f.grants.change(string(g), func(grant *access.Grant) { grant.RevokedAt = &now })
	for _, want := range []int{1, 0} {
		if status := revocation.Revoke(ctx, f.revoker, nil, revocation.Grant(string(g))); status != (revocation.Status{Revoked: want}) {
			t.Fatalf("Revoke = %+v, want %d", status, want)
		}
	}
	requireConfirmedStop(t, awaitRead(t, readG).err, context.Canceled)
	f.awaitRunning(t, "g_read", 0)
	f.requireRefused(t, pg)
	f.requireDiscovery(t, ph)

	f.awaitRunning(t, "h_read", 1)
	_, err = gate.ExecContext(ctx, "SELECT pg_advisory_unlock(42)")
	must(err)
	if out := awaitRead(t, readH); out.err != nil || len(out.rs.Rows) != 1 {
		t.Fatalf("read of the other grant = %+v, %v", out.rs, out.err)
	}
	must(gate.Close())
	if status, err := f.svc.Query.Commit(ctx, alice, query.CommitInput{Ref: x, ID: editor.ID}); err != nil || status.Open {
		t.Fatalf("editor commit = %+v, %v", status, err)
	}
	if n := f.count(t, "SELECT count(*) FROM edits"); n != 1 {
		t.Fatalf("committed rows = %d, want the edit of the open transaction", n)
	}
	must(f.svc.Query.Disconnect(ctx, alice, query.DisconnectInput{Ref: x, ID: editor.ID}))
	f.awaitSessions(t, 0)
}

func testDelegatedStops(t *testing.T, f *targetFixture) {
	kind := access.CredentialAPIKey
	p := f.delegate(t, kind)
	const slow = "SELECT pg_sleep(600) AS stopped_read"
	read := f.start(t.Context(), p, "1", slow)
	f.awaitRunning(t, "stopped_read", 1)
	f.svc.Query.CancelDelegatedRead(t.Context(), p, "1")
	f.svc.Query.CancelDelegatedRead(t.Context(), p, "1")
	requireConfirmedStop(t, awaitRead(t, read).err, context.Canceled)
	f.awaitSessions(t, 0)

	request, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	read = f.start(request, p, "1", slow)
	f.awaitRunning(t, "stopped_read", 1)
	disconnect()
	requireConfirmedStop(t, awaitRead(t, read).err, context.Canceled)
	f.awaitSessions(t, 0)

	f.grants.change(string(kind), func(grant *access.Grant) { grant.MaxDuration = time.Second })
	requireConfirmedStop(t, f.run(t.Context(), p, "1", slow).err, context.DeadlineExceeded)
	f.awaitSessions(t, 0)

	f.grants.change(string(kind), func(grant *access.Grant) { grant.MaxDuration, grant.ExpiresAt = 0, time.Now().Add(time.Second) })
	requireConfirmedStop(t, f.run(t.Context(), p, "1", slow).err, context.DeadlineExceeded)
	f.awaitSessions(t, 0)

	f.grants.change(string(kind), func(grant *access.Grant) { grant.ExpiresAt = time.Now().Add(time.Hour) })
	refreshed := p
	refreshed.Credential.ID = "refreshed"
	p.Credential.ExpiresAt = time.Now().Add(time.Second)
	read = f.start(t.Context(), p, "1", slow)
	f.awaitRunning(t, "stopped_read", 1)
	<-time.After(time.Until(p.Credential.ExpiresAt))
	f.svc.Query.CancelDelegatedRead(t.Context(), refreshed, "1")
	requireConfirmedStop(t, awaitRead(t, read).err, context.Canceled)
	f.awaitSessions(t, 0)

	if out := f.run(t.Context(), f.delegate(t, kind), "1", "SELECT 1/0"); out.err == nil {
		t.Fatal("a failing read reported no error")
	}
	f.awaitSessions(t, 0)
}

func testDelegatedLimits(t *testing.T, f *targetFixture) {
	kind := access.CredentialOAuthToken
	p := f.delegate(t, kind)
	for name, tc := range map[string]struct {
		rows, wantRows int
		bytes          int64
		sql, reason    string
		exhausted      bool
	}{
		"rows below the limit":       {4, 3, 0, "SELECT 'x' FROM generate_series(1, 3)", "", true},
		"rows at the limit":          {3, 3, 0, "SELECT 'x' FROM generate_series(1, 3)", "", true},
		"rows over the limit":        {3, 3, 0, "SELECT 'x' FROM generate_series(1, 4)", cursor.TruncationReasonMaxRows, false},
		"bytes below the limit":      {0, 2, 3000, "SELECT repeat('x', 1000) FROM generate_series(1, 2)", "", true},
		"bytes over the limit":       {0, 1, 1800, "SELECT repeat('x', 1000) FROM generate_series(1, 2)", cursor.TruncationReasonMaxBytes, false},
		"first row over the limit":   {0, 0, 9, "SELECT repeat('x', 10) FROM generate_series(1, 2)", "", false},
		"lookahead exceeds bytes":    {1, 1, 1000, "SELECT repeat('x', i * 10000) FROM generate_series(0, 1) AS i", cursor.TruncationReasonMaxRows, false},
		"endless result is stopped":  {3, 3, 0, "SELECT generate_series(1, 2000000000)", cursor.TruncationReasonMaxRows, false},
		"no limits of the grant own": {0, 20, 0, "SELECT 'x' FROM generate_series(1, 20)", "", true},
	} {
		f.grants.change(string(kind), func(grant *access.Grant) { grant.MaxRows, grant.MaxBytes = tc.rows, tc.bytes })
		out := f.run(t.Context(), p, "1", tc.sql)
		if tc.wantRows == 0 {
			if !errors.Is(out.err, query.ErrRowTooLarge) || out.rs != nil {
				t.Errorf("%s: %v, %v", name, out.rs, out.err)
			}
			continue
		}
		if out.err != nil {
			t.Fatalf("%s: %v", name, out.err)
		}
		if len(out.rs.Rows) != tc.wantRows || out.rs.TruncationReason != tc.reason || *out.rs.Exhausted != tc.exhausted {
			t.Errorf("%s: %d rows, truncated = %q, exhausted = %t, want %+v", name, len(out.rs.Rows), out.rs.TruncationReason, *out.rs.Exhausted, tc)
		}
	}
	out := f.run(t.Context(), p, "1", "DELETE FROM edits")
	if !errors.Is(out.err, access.ErrForbidden) || strings.Contains(out.err.Error(), "edits") {
		t.Errorf("write = %v, want ErrForbidden", out.err)
	}
	f.awaitSessions(t, 0)
}
