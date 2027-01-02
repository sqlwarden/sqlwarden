package services

import (
	"context"
	"errors"
	"fmt"
	"github.com/sqlwarden/internal/engine/metadata"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/revocation"
	"github.com/sqlwarden/internal/settings"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
)

func TestAgentBatchEngines(t *testing.T) {
	for _, set := range engine.Engines() {
		if !set.Capabilities[engine.CapabilityReadOnly] {
			continue
		}
		analyzer := query.EngineAnalyzers{}.Classifier(string(set.Engine.ID))
		if _, ok := analyzer.(transaction.AtomicBatch); ok != (set.Engine.ID == "postgres" || set.Engine.ID == "sqlite") {
			t.Errorf("%s: atomic batch = %v", set.Engine.ID, ok)
		}
		for _, sql := range []string{"BEGIN", "COMMIT", "ROLLBACK", "SAVEPOINT s", "CALL repair()", "EXPLAIN ANALYZE DELETE FROM edits", "EXPLAIN DELETE FROM edits", "EXPLAIN PLAN FOR DELETE FROM edits", "DELETE FROM edits; COMMIT"} {
			got, err := analyzer.Classify(t.Context(), classifier.Request{SQL: sql, AgentChange: true})
			if err == nil && got.StatementCount == 1 && (got.Kind == classifier.KindDDL || got.Kind == classifier.KindDML) {
				t.Errorf("%s accepted %q", set.Engine.ID, sql)
			}
		}
	}
}

type pausedSchemaObjects struct {
	execution.Runtime
	first           atomic.Bool
	loaded, release chan struct{}
}

func (r *pausedSchemaObjects) InspectObjects(ctx context.Context, scope execution.Scope, id execution.SessionID, refs []metadata.ObjectRef) ([]metadata.Object, error) {
	objects, err := r.Runtime.InspectObjects(ctx, scope, id, refs)
	if err == nil && r.first.CompareAndSwap(false, true) {
		close(r.loaded)
		select {
		case <-r.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return objects, err
}

func (f *targetFixture) checkInflightDDL(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	gate := &pausedSchemaObjects{Runtime: f.runtime, loaded: make(chan struct{}), release: make(chan struct{})}
	var released sync.Once
	defer released.Do(func() { close(gate.release) })
	d := f.deps
	d.Runtime, d.Revoker = gate, gate
	g := newGraph(d)
	g.requirer = access.NewRequirer(directoryAdapter{store: d.DB}, d.Policy, access.WithGrants(f.grants))
	f.svc.Query = g.newQuery()
	p := f.delegate(t, access.CredentialAPIKey, access.PermConnExecute)
	done := make(chan error, 1)
	go func() {
		obj, err := f.inspectEdits(ctx, p, "")
		if err == nil && (len(obj) != 1 || obj[0].Relational == nil || len(obj[0].Relational.Columns) != 1) {
			err = fmt.Errorf("old snapshot did not capture one column: %+v", obj)
		}
		done <- err
	}()
	select {
	case <-gate.loaded:
	case err := <-done:
		t.Fatalf("inspect did not reach gate: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	out, err := f.change(ctx, p, false, "ALTER TABLE edits ADD COLUMN note int")
	if err != nil || out.Outcome != "applied" {
		t.Fatalf("change %+v: %v", out, err)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='edits'"); n != 2 {
		t.Fatalf("target has %d columns after apply", n)
	}
	released.Do(func() { close(gate.release) })
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	obj, err := f.inspectEdits(ctx, p, "")
	if err != nil || len(obj) != 1 || obj[0].Relational == nil || len(obj[0].Relational.Columns) != 2 {
		t.Fatalf("lookup begun after successful ALTER TABLE got stale object %+v: %v", obj, err)
	}
}

func TestDelegatedChangesPostgres(t *testing.T) {
	dsn := startTarget(t)
	for store, depsForStore := range map[string]func(*testing.T) func(*testing.T) Deps{
		"sqlite":   func(*testing.T) func(*testing.T) Deps { return func(t *testing.T) Deps { return newTestDeps(t) } },
		"postgres": postgresDeps,
	} {
		t.Run(store, func(t *testing.T) {
			newDeps := depsForStore(t)
			f := newTargetFixture(t, newDeps(t), dsn)
			f.checkChanges(t)
			f.checkBatch(t)
			f.checkChangeCache(t)
			for _, version := range mcpVersions {
				t.Run(version, func(t *testing.T) { checkMCPPostgres(t, newTargetFixture(t, newDeps(t), dsn), version) })
			}
			t.Run("inflight DDL", func(t *testing.T) { newTargetFixture(t, newDeps(t), dsn).checkInflightDDL(t) })
		})
	}
	t.Run("cancel during commit", func(t *testing.T) { newTargetFixture(t, newTestDeps(t), dsn).cancelCommit(t) })
	for _, stop := range []string{"cancel", "revoke", "read only", "disable"} {
		t.Run(stop, func(t *testing.T) { newTargetFixture(t, newTestDeps(t), dsn).stopChange(t, stop) })
	}
}

func TestDelegatedChangesMySQL(t *testing.T) {
	ctx, must := t.Context(), mustFor(t)
	container, err := tcmysql.Run(ctx, "mysql:8.0.36")
	testcontainers.CleanupContainer(t, container)
	must(err)
	dsn, err := container.ConnectionString(ctx, "multiStatements=true")
	must(err)
	for store, newDeps := range map[string]func(*testing.T) Deps{"sqlite": func(t *testing.T) Deps { return newTestDeps(t) }, "postgres": postgresDeps(t)} {
		t.Run(store, func(t *testing.T) {
			f := newActionFixture(t, newDeps(t), targetCredentials{"mysql", dsn}, "mysql")
			_, err = f.deps.DB.DB.NewUpdate().Table("connections").Set("driver = ?", "mysql").Where("id = ?", f.refs["x"].ConnectionID).Exec(ctx)
			must(err)
			f.checkMyISAM(t)
			f.checkChanges(t)
			for _, version := range mcpVersions {
				t.Run(version, func(t *testing.T) {
					f := newActionFixture(t, newDeps(t), targetCredentials{"mysql", dsn}, "mysql")
					f.useDriver(t, "mysql")
					checkMCPMySQL(t, f, version)
				})
			}
		})
	}
}

func (f *targetFixture) checkMyISAM(t *testing.T) {
	ctx, must := t.Context(), mustFor(t)
	_, err := f.admin.ExecContext(ctx, "DROP TABLE IF EXISTS nontransactional_edits; CREATE TABLE nontransactional_edits (id int PRIMARY KEY) ENGINE=MyISAM")
	must(err)
	p := f.delegate(t, access.CredentialAPIKey, access.PermConnExecute)
	out, err := f.change(ctx, p, false, "INSERT INTO nontransactional_edits VALUES (2)", "INSERT INTO absent_review_table VALUES (3)")
	if n := f.count(t, "SELECT COUNT(*) FROM nontransactional_edits"); n != 0 || out.Outcome != "not_started" || !errors.Is(err, query.ErrUnsupportedChange) {
		t.Errorf("batch persisted %d rows: %+v, %v", n, out, err)
	}
	out, err = f.change(ctx, p, false, "INSERT INTO nontransactional_edits VALUES (4), (4)")
	if n := f.count(t, "SELECT COUNT(*) FROM nontransactional_edits WHERE id = 4"); n != 1 || out.Outcome != "unknown" || !errors.Is(err, execution.ErrOutcomeUnknown) {
		t.Errorf("single apply persisted %d rows: %+v, %v", n, out, err)
	}
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(ctx, 0)
	must(err)
	if len(events) != 1 || events[0].DecisionReason != "unknown" || events[0].Metadata["result"] != "unknown" || events[0].Metadata["statement_count"] != "1" {
		t.Fatalf("events %+v", events)
	}
}

func (f *targetFixture) change(ctx context.Context, p access.Principal, confirm bool, sql ...string) (query.ChangeResult, error) {
	return f.svc.Query.RunDelegatedChange(ctx, p, query.RunDelegatedChangeInput{ConnectionID: f.refs["x"].ConnectionID, Statements: sql, ConfirmUnsafe: confirm})
}

func (f *targetFixture) checkChanges(t *testing.T) {
	ctx := t.Context()
	p := f.delegate(t, access.CredentialAPIKey, access.PermConnExecute)
	const insert = "INSERT INTO edits VALUES (1)"
	const update = "UPDATE edits SET id = 2"
	const create = "CREATE TABLE single_table (id int)"
	_, err := f.admin.ExecContext(ctx, "DROP TABLE IF EXISTS single_table")
	mustFor(t)(err)
	for _, tc := range []struct {
		sql     string
		confirm bool
		outcome string
		sum     int
		rows    []int64
	}{
		{"INSERT INTO missing_table VALUES (1)", false, "unknown", 0, nil},
		{insert, false, "applied", 1, []int64{1}},
		{update, false, "not_started", 1, nil},
		{update, true, "applied", 2, []int64{1}},
		{"DELETE FROM edits", false, "not_started", 2, nil},
		{"DELETE FROM edits", true, "applied", 0, []int64{1}},
	} {
		out, err := f.change(ctx, p, tc.confirm, tc.sql)
		if (err == nil) != (tc.outcome == "applied") || out.Outcome != tc.outcome || !slices.Equal(out.RowsAffected, tc.rows) {
			t.Fatalf("change %+v, %v; want %+v", out, err, tc)
		}
		if got := f.count(t, "SELECT COALESCE(SUM(id),0) FROM edits"); got != tc.sum {
			t.Fatalf("sum = %d, want %d", got, tc.sum)
		}
	}
	for _, sql := range []string{"COMMIT", "BEGIN", "ROLLBACK", "CALL do_work()", "SELECT 1", insert + "; " + insert, "EXPLAIN ANALYZE " + insert, "EXPLAIN " + insert} {
		out, err := f.change(ctx, p, true, sql)
		if err == nil || out.Outcome != "not_started" || out.FailedStatement != 1 {
			t.Fatalf("%s: %+v, %v", sql, out, err)
		}
	}
	out, err := f.change(ctx, p, false, create)
	if err != nil || out.Outcome != "applied" {
		t.Fatalf("DDL: %+v, %v", out, err)
	}
	f.checkChangePermissions(t, insert, create)
}

func (f *targetFixture) checkChangePermissions(t *testing.T, insert, create string) {
	ctx := t.Context()
	for perm, sql := range map[string][]string{access.PermConnDQL: {insert}, access.PermConnDML: {create}} {
		limited := f.delegate(t, access.CredentialAPIKey, perm)
		out, err := f.change(ctx, limited, false, sql...)
		if !errors.Is(err, access.ErrForbidden) || out.FailedStatement != len(sql) || out.Outcome != "not_started" {
			t.Fatalf("%s: %+v, %v", perm, out, err)
		}
		p := f.delegate(t, access.CredentialOAuthToken)
		f.grants.change(p.Credential.GrantID, func(g *access.Grant) { g.Operations = []string{perm} })
		out, err = f.change(ctx, p, false, sql...)
		if !errors.Is(err, access.ErrForbidden) || out.FailedStatement != len(sql) {
			t.Fatalf("grant %s: %+v, %v", perm, out, err)
		}
	}
}

func (f *targetFixture) checkBatch(t *testing.T) {
	ctx := t.Context()
	p := f.delegate(t, access.CredentialAPIKey)
	const insert = "INSERT INTO edits VALUES (1)"
	const update = "UPDATE edits SET id = 2"
	for _, sql := range []string{"CALL repair()", "COMMIT", "ROLLBACK", "SAVEPOINT s", "BEGIN", "EXPLAIN " + insert, insert + "; " + insert, "CREATE DATABASE unsupported_db", "CREATE INDEX CONCURRENTLY idx ON edits (id)", "TRUNCATE edits", "ALTER TABLE edits DROP COLUMN id", "WITH d AS (DELETE FROM edits RETURNING id) INSERT INTO edits SELECT id FROM d"} {
		out, err := f.change(ctx, p, true, insert, sql)
		if !errors.Is(err, query.ErrUnsupportedChange) || out.Outcome != "not_started" || out.FailedStatement != 2 {
			t.Fatalf("%s: %+v, %v", sql, out, err)
		}
	}
	limited := f.delegate(t, access.CredentialAPIKey, access.PermConnDML)
	out, err := f.change(ctx, limited, false, insert, "CREATE TABLE forbidden_table (id int)")
	if !errors.Is(err, access.ErrForbidden) || out.FailedStatement != 2 || out.Outcome != "not_started" {
		t.Fatal(out, err)
	}
	out, err = f.change(ctx, p, false, insert, update)
	if !errors.Is(err, query.ErrUnsafeConfirmation) || out.FailedStatement != 2 {
		t.Fatal(out, err)
	}
	out, err = f.change(ctx, p, false, insert, "INSERT INTO missing_table VALUES (3)", insert)
	if err == nil || out.Outcome != "rolled_back" || out.FailedStatement != 2 {
		t.Fatal(out, err)
	}
	out, err = f.change(ctx, p, false, "CREATE TABLE batch_table (id int)", "INSERT INTO missing_table VALUES (3)")
	if err == nil || out.Outcome != "rolled_back" || out.FailedStatement != 2 {
		t.Fatal(out, err)
	}
	if f.count(t, "SELECT count(*) FROM edits") != 0 || f.count(t, "SELECT count(*) FROM information_schema.tables WHERE table_name='batch_table'") != 0 {
		t.Fatal("refused or rolled back batch persisted")
	}
	out, err = f.change(ctx, p, true, insert, update, "DELETE FROM edits WHERE id=2", insert)
	if err != nil || out.Outcome != "applied" || !slices.Equal(out.RowsAffected, []int64{1, 1, 1, 1}) || f.count(t, "SELECT sum(id) FROM edits") != 1 {
		t.Fatal(out, err)
	}
	out, err = f.change(ctx, limited, true, update, "DELETE FROM edits WHERE id=2", "INSERT INTO missing_table VALUES (3)")
	if err == nil || out.Outcome != "rolled_back" || out.FailedStatement != 3 || f.count(t, "SELECT count(*) FROM edits WHERE id=1") != 1 {
		t.Fatal(out, err)
	}
}

func (f *targetFixture) checkChangeCache(t *testing.T) {
	p := f.delegate(t, access.CredentialAPIKey)
	ctx := t.Context()
	check := func(n int) {
		t.Helper()
		objects, err := f.inspectEdits(ctx, p, "")
		if err != nil || len(objects) != 1 || len(objects[0].Relational.Columns) != n {
			t.Fatalf("expected %d columns: %+v %v", n, objects, err)
		}
	}
	check(1)
	const alter = "ALTER TABLE edits ADD COLUMN note int"
	_, err := f.change(ctx, p, false, alter, "INSERT INTO missing_table VALUES (1)")
	if err == nil {
		t.Fatal("expected rollback")
	}
	check(1)
	_, err = f.change(ctx, p, false, alter, "INSERT INTO edits VALUES (1, 2)")
	mustFor(t)(err)
	check(2)
}

func (f *targetFixture) cancelCommit(t *testing.T) {
	ctx, must := t.Context(), mustFor(t)
	p := f.delegate(t, access.CredentialAPIKey)
	_, err := f.admin.ExecContext(ctx, `CREATE FUNCTION wait_at_commit() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN PERFORM pg_advisory_xact_lock_shared(42); RETURN NEW; END; $$;
 CREATE CONSTRAINT TRIGGER wait_for_gate AFTER INSERT ON edits DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION wait_at_commit()`)
	must(err)
	gate, err := f.admin.BeginTx(ctx, nil)
	must(err)
	defer func() { _ = gate.Rollback() }()
	_, err = gate.ExecContext(ctx, "SELECT pg_advisory_xact_lock(42)")
	must(err)
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan query.ChangeResult, 1)
	go func() {
		out, err := f.change(call, p, false, "INSERT INTO edits VALUES (3)", "INSERT INTO edits VALUES (4)")
		if err != nil && out.Outcome != "unknown" {
			t.Errorf("commit: %v", err)
		}
		done <- out
	}()
	awaitBlockedAgents(t, f, 1)
	cancel()
	must(gate.Rollback())
	out := <-done
	if out.Outcome != "applied" && out.Outcome != "unknown" {
		t.Fatal(out)
	}
	if f.count(t, "SELECT count(*) FROM edits") != 2 {
		t.Fatal("expected one commit")
	}
}

func (f *targetFixture) stopChange(t *testing.T, stop string) {
	ctx, must := t.Context(), mustFor(t)
	editor := f.openEditor(t, accountPrincipal(f.alice))
	foreign := openForeignAgent(t, f)
	p := f.delegate(t, access.CredentialAPIKey)
	gate, err := f.admin.BeginTx(ctx, nil)
	must(err)
	defer func() { _ = gate.Rollback() }()
	_, err = gate.ExecContext(ctx, "SELECT pg_advisory_xact_lock(42)")
	must(err)
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan query.ChangeResult, 1)
	go func() {
		out, err := f.change(call, p, false, "INSERT INTO edits VALUES (3)", "INSERT INTO edits SELECT 2 FROM pg_advisory_xact_lock_shared(42)")
		if err == nil {
			out.Outcome = "unexpected success"
		}
		done <- out
	}()
	awaitBlockedAgents(t, f, 1)
	switch stop {
	case "cancel":
		cancel()
	case "revoke":
		now := time.Now()
		f.grants.change(p.Credential.GrantID, func(g *access.Grant) { g.RevokedAt = &now })
		if status := revocation.Revoke(ctx, f.revoker, nil, revocation.Grant(p.Credential.GrantID)); status.Revoked != 1 {
			t.Fatal(status)
		}
	default:
		d := f.deps
		d.Runtime = f.runtime
		changes := settings.MCPChanges{ReadOnly: new(true)}
		if stop == "disable" {
			changes = settings.MCPChanges{Enabled: new(false)}
		}
		_, err = mcpGraph(t, d).settings.UpdateMCPPolicy(ctx, accountPrincipal(f.ownerA), f.orgA, changes)
		must(err)
	}
	out := <-done
	if out.Outcome != "rolled_back" && out.Outcome != "unknown" {
		t.Fatal(out)
	}
	awaitBlockedAgents(t, f, 0)
	must(gate.Rollback())
	if f.count(t, "SELECT count(*) FROM edits") != 0 {
		t.Fatal("interrupted change persisted")
	}
	_, err = f.runtime.Get(ctx, foreign.Scope, foreign.ID)
	must(err)
	_, err = f.svc.Query.Commit(ctx, accountPrincipal(f.alice), query.CommitInput{Ref: f.refs["x"], ID: editor.ID})
	must(err)
	if f.count(t, "SELECT count(*) FROM edits") != 1 {
		t.Fatal("editor transaction affected")
	}
}
