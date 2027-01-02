package services

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/settings"
)

// steppedRuntime calls a hook at a fixed point of a batch on the real runtime.
type steppedRuntime struct {
	execution.Runtime
	afterExecute, beforeCommit, afterCommit, beforeRollback func()
}

func step(hook func()) {
	if hook != nil {
		hook()
	}
}

func (r *steppedRuntime) Execute(ctx context.Context, sc execution.Scope, req execution.ExecuteRequest) (execution.ExecuteResult, error) {
	out, err := r.Runtime.Execute(ctx, sc, req)
	step(r.afterExecute)
	return out, err
}

func (r *steppedRuntime) Commit(ctx context.Context, sc execution.Scope, id execution.SessionID) (execution.TxStatus, error) {
	step(r.beforeCommit)
	out, err := r.Runtime.Commit(ctx, sc, id)
	step(r.afterCommit)
	return out, err
}

func (r *steppedRuntime) Rollback(ctx context.Context, sc execution.Scope, id execution.SessionID) (execution.TxStatus, error) {
	step(r.beforeRollback)
	return r.Runtime.Rollback(ctx, sc, id)
}

func (f *targetFixture) stepThrough(r *steppedRuntime) {
	r.Runtime = f.runtime
	d := f.deps
	d.Runtime, d.Revoker = r, r
	g := newGraph(d)
	g.requirer = access.NewRequirer(directoryAdapter{store: d.DB}, d.Policy, access.WithGrants(f.grants))
	f.svc.Query = g.newQuery()
}

// requireRows checks the committed rows, and that nothing still holds the write
// lock of the file.
func (f *targetFixture) requireRows(t *testing.T, table string, want int) {
	t.Helper()
	if got := f.count(t, "SELECT count(*) FROM "+table); got != want {
		t.Fatalf("%s has %d committed rows, want %d", table, got, want)
	}
	tx, err := f.admin.BeginTx(t.Context(), nil)
	mustFor(t)(err)
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(t.Context(), "DELETE FROM edits"); err != nil {
		t.Fatalf("a finished batch still blocks writers: %v", err)
	}
}

func TestDelegatedChangesSQLite(t *testing.T) {
	for name, check := range map[string]func(*targetFixture, *testing.T){
		"single": (*targetFixture).checkChanges, "batch": (*targetFixture).checkBatchSQLite, "failures": (*targetFixture).checkBatchFailuresSQLite,
		"refused": (*targetFixture).checkBatchRefusalsSQLite, "ownership": (*targetFixture).checkBatchOwnershipSQLite, "limits": (*targetFixture).checkBatchLimitsSQLite,
	} {
		t.Run(name, func(t *testing.T) { check(newSQLiteFixture(t, newTestDeps(t)), t) })
	}
	for _, version := range mcpVersions {
		t.Run(version, func(t *testing.T) {
			f := newSQLiteFixture(t, newTestDeps(t))
			checkMCPBatchSQLite(t, f, sessionClient(t, f, version))
		})
	}
}

func (f *targetFixture) checkBatchSQLite(t *testing.T) {
	p := f.delegate(t, access.CredentialAPIKey, access.PermConnDML)
	out, err := f.change(t.Context(), p, true, "INSERT INTO edits VALUES (1), (2)", "UPDATE edits SET id = id + 1", "DELETE FROM edits WHERE id = 2", "INSERT INTO main.edits VALUES (9);")
	if err != nil || out.Outcome != "applied" || out.FailedStatement != 0 || !slices.Equal(out.RowsAffected, []int64{2, 2, 1, 1}) {
		t.Fatalf("batch %+v, %v", out, err)
	}
	if f.count(t, "SELECT sum(id) FROM edits") != 12 {
		t.Fatal("wrong committed rows")
	}
	f.requireRows(t, "edits", 2)
	events, err := audit.NewSQLStore(f.deps.DB.DB).Events(t.Context(), 0)
	mustFor(t)(err)
	if len(events) != 1 || events[0].Metadata["result"] != "applied" || events[0].Metadata["statement_count"] != "4" || events[0].Metadata["rows"] != "6" || events[0].Metadata["permission"] != access.PermConnDML {
		t.Fatalf("events %+v", events)
	}
}

// Every failure follows a change that already ran, and precedes one that must not
// run: after SQLite has ended the transaction it would commit on its own.
func (f *targetFixture) checkBatchFailuresSQLite(t *testing.T) {
	_, err := f.admin.ExecContext(t.Context(), `CREATE TABLE keyed (id INTEGER PRIMARY KEY, n INTEGER CHECK (n > 0));
INSERT INTO keyed VALUES (1, 1);
CREATE TABLE exclusive_ids (id INTEGER PRIMARY KEY ON CONFLICT ROLLBACK);
INSERT INTO exclusive_ids VALUES (1);
CREATE TABLE guarded (id INTEGER);
CREATE TRIGGER guard BEFORE INSERT ON guarded BEGIN SELECT RAISE(ROLLBACK, 'refused'); END`)
	mustFor(t)(err)
	p := f.delegate(t, access.CredentialAPIKey, access.PermConnDML)
	for name, failing := range map[string]string{
		"missing table":             "INSERT INTO missing VALUES (1)",
		"duplicate":                 "INSERT INTO keyed VALUES (1, 1)",
		"check":                     "INSERT INTO keyed VALUES (2, 0)",
		"second row":                "INSERT INTO keyed VALUES (2, 1), (1, 1)",
		"rows kept by the clause":   "INSERT OR FAIL INTO keyed VALUES (2, 1), (1, 1)",
		"statement conflict clause": "INSERT OR ROLLBACK INTO keyed VALUES (1, 1)",
		"table conflict clause":     "INSERT INTO exclusive_ids VALUES (1)",
		"trigger":                   "INSERT INTO guarded VALUES (1)",
	} {
		t.Run(name, func(t *testing.T) {
			out, err := f.change(t.Context(), p, false, "INSERT INTO edits VALUES (3)", failing, "INSERT INTO edits VALUES (4)")
			if !errors.Is(err, query.ErrChangeFailed) || out.Outcome != "rolled_back" || out.FailedStatement != 2 || out.RowsAffected != nil {
				t.Fatalf("batch %+v, %v", out, err)
			}
			f.requireRows(t, "edits", 0)
			f.requireRows(t, "keyed", 1)
		})
	}
	t.Run("another writer", func(t *testing.T) {
		tx, err := f.admin.BeginTx(t.Context(), nil)
		mustFor(t)(err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.ExecContext(t.Context(), "INSERT INTO keyed VALUES (7, 7)")
		mustFor(t)(err)
		out, err := f.change(t.Context(), p, false, "INSERT INTO edits VALUES (3)", "INSERT INTO edits VALUES (4)")
		if !errors.Is(err, query.ErrChangeFailed) || out.Outcome != "rolled_back" || out.FailedStatement != 1 {
			t.Fatalf("batch %+v, %v", out, err)
		}
		mustFor(t)(tx.Rollback())
		f.requireRows(t, "edits", 0)
	})
}

func (f *targetFixture) checkBatchRefusalsSQLite(t *testing.T) {
	const insert = "INSERT INTO edits VALUES (1)"
	opened := 0
	f.stepThrough(&steppedRuntime{afterExecute: func() { opened++ }})
	p := f.delegate(t, access.CredentialAPIKey)
	refuse := func(out query.ChangeResult, err, want error, failed int) {
		t.Helper()
		if !errors.Is(err, want) || out.Outcome != "not_started" || out.FailedStatement != failed || out.RowsAffected != nil || opened != 0 {
			t.Fatalf("batch %+v, %v; ran %d", out, err, opened)
		}
	}
	for _, sql := range []string{
		"CREATE TABLE other (id INTEGER)", "ALTER TABLE edits ADD COLUMN note TEXT", "DROP TABLE edits", "BEGIN", "COMMIT", "ROLLBACK", "SAVEPOINT s", "RELEASE s",
		"PRAGMA user_version = 1", "ATTACH 'other.db' AS other", "DETACH other", "VACUUM", insert + "; " + insert, insert + " RETURNING id",
		"WITH c AS (SELECT 1) DELETE FROM edits WHERE id IN (SELECT * FROM c)", "DELETE FROM sqlite_sequence WHERE name = 'edits'", "EXPLAIN " + insert, "SELECT 1", "",
	} {
		out, err := f.change(t.Context(), p, true, insert, sql)
		refuse(out, err, query.ErrUnsupportedChange, 2)
	}
	for _, sql := range []string{"UPDATE edits SET id = 2", "DELETE FROM edits"} {
		out, err := f.change(t.Context(), p, false, insert, "DELETE FROM edits WHERE id = 1", sql)
		refuse(out, err, query.ErrUnsafeConfirmation, 3)
	}
	for _, perm := range []string{access.PermConnDQL, access.PermConnDDL} {
		out, err := f.change(t.Context(), f.delegate(t, access.CredentialAPIKey, perm), false, insert, insert)
		refuse(out, err, access.ErrForbidden, 1)
	}
	f.requireRows(t, "edits", 0)
	if f.count(t, "SELECT count(*) FROM sqlite_master") != 1 {
		t.Fatal("a refused batch changed the schema")
	}
}

func (f *targetFixture) checkBatchOwnershipSQLite(t *testing.T) {
	batch := []string{"INSERT INTO edits VALUES (3)", "INSERT INTO edits VALUES (4)"}
	p := f.delegate(t, access.CredentialAPIKey, access.PermConnDML)
	outsider := p
	outsider.Subject.ID++
	out, err := f.change(t.Context(), outsider, false, batch...)
	if err == nil || out.Outcome != "not_started" {
		t.Fatalf("batch under another account's grant: %+v, %v", out, err)
	}
	out, err = f.svc.Query.RunDelegatedChange(t.Context(), p, query.RunDelegatedChangeInput{ConnectionID: f.refs["z"].ConnectionID, Statements: batch})
	if err == nil || out.Outcome != "not_started" {
		t.Fatalf("batch on another organization's connection: %+v, %v", out, err)
	}
	f.requireRows(t, "edits", 0)

	// A batch neither joins nor ends the transaction of the account's own editor.
	editor, err := f.svc.Query.Connect(t.Context(), accountPrincipal(f.alice), f.refs["x"])
	mustFor(t)(err)
	_, err = f.runtime.SetMode(t.Context(), editor.Scope, editor.ID, execution.TxModeManual)
	mustFor(t)(err)
	_, err = f.runtime.Query(t.Context(), editor.Scope, execution.QueryRequest{SessionID: editor.ID, SQL: "SELECT count(*) FROM edits"})
	mustFor(t)(err)
	out, err = f.change(t.Context(), p, false, batch...)
	if err != nil || out.Outcome != "applied" {
		t.Fatalf("batch beside an editor: %+v, %v", out, err)
	}
	if st, err := f.runtime.Status(t.Context(), editor.Scope, editor.ID); err != nil || !st.Open {
		t.Fatalf("editor transaction: %+v, %v", st, err)
	}
	f.requireRows(t, "edits", 2)
}

func (f *targetFixture) checkBatchLimitsSQLite(t *testing.T) {
	batch := []string{"INSERT INTO edits VALUES (3)", "INSERT INTO edits VALUES (4)"}
	p := f.delegate(t, access.CredentialAPIKey)
	first := openReads(t, f, p)
	openReads(t, f, p)
	out, err := f.change(t.Context(), p, false, batch...)
	if !errors.Is(err, query.ErrAgentSessionLimit) || out.Outcome != "not_started" {
		t.Fatalf("batch above the session limit: %+v, %v", out, err)
	}
	f.requireRows(t, "edits", 0)
	_, err = f.svc.Query.AgentSession(t.Context(), p, query.AgentRequest{Operation: "close_session", ID: first})
	mustFor(t)(err)
	// The one free slot must come back after each batch, whatever its outcome.
	for range 2 {
		out, err = f.change(t.Context(), p, false, batch[0], "INSERT INTO missing VALUES (1)")
		if out.Outcome != "rolled_back" {
			t.Fatalf("failing batch: %+v, %v", out, err)
		}
		out, err = f.change(t.Context(), p, false, batch...)
		if err != nil || out.Outcome != "applied" {
			t.Fatalf("batch within the limit: %+v, %v", out, err)
		}
	}
	f.requireRows(t, "edits", 4)
}

func checkMCPBatchSQLite(t *testing.T, f *targetFixture, c *sdk.ClientSession) {
	id := f.refs["x"].ConnectionID
	checkModes(t, c, id, "single_read", "plain_explain", "auto_commit_dml", "auto_commit_ddl", "may_require_confirmation", "read_only_session", "atomic_batch_eligible", "write_transaction")
	const insert = "INSERT INTO edits VALUES (1)"
	checkApply(t, c, changeArgs(id, false, insert, "DELETE FROM edits"), "not_started", "confirmation_required", 2)
	checkApply(t, c, changeArgs(id, false, insert, "CREATE TABLE other (id INTEGER)"), "not_started", "unsupported_change", 2)
	checkApply(t, c, changeArgs(id, false, insert, "INSERT INTO missing VALUES (91427)", insert), "rolled_back", "statement_error", 2)
	f.requireRows(t, "edits", 0)
	checkApply(t, c, changeArgs(id, true, insert, "INSERT INTO edits VALUES (2), (3)", "DELETE FROM edits", insert), "applied", "", 0, 1, 2, 3, 1)
	f.requireRows(t, "edits", 1)
}

// interruption ends a batch at one point. want is the only outcome that the
// evidence at that point supports.
type interruption struct {
	name, want string
	rows       int
	err        error
	arrange    func(r *steppedRuntime, stop func())
	batch      []string
}

func (f *targetFixture) interrupt(t *testing.T, tc interruption, stop func(cancel func(), p access.Principal)) {
	t.Helper()
	p := f.delegate(t, access.CredentialAPIKey)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var once sync.Once
	stopped := make(chan struct{})
	r := &steppedRuntime{}
	tc.arrange(r, func() {
		once.Do(func() {
			defer close(stopped)
			stop(cancel, p)
		})
	})
	f.stepThrough(r)
	batch := tc.batch
	if batch == nil {
		batch = []string{"INSERT INTO edits VALUES (3)", "INSERT INTO edits VALUES (4)"}
	}
	out, err := f.change(ctx, p, false, batch...)
	<-stopped
	if out.Outcome != tc.want || tc.err != nil && !errors.Is(err, tc.err) || (err == nil) != (tc.want == "applied") {
		t.Fatalf("batch %+v, %v; want %s, %v", out, err, tc.want, tc.err)
	}
	f.requireRows(t, "edits", tc.rows)
}

func (f *targetFixture) stops(t *testing.T) map[string]func(cancel func(), p access.Principal) {
	policy := func(changes settings.MCPChanges) func(func(), access.Principal) {
		return func(func(), access.Principal) {
			d := f.deps
			d.Runtime = f.runtime
			_, err := mcpGraph(t, d).settings.UpdateMCPPolicy(t.Context(), accountPrincipal(f.ownerA), f.orgA, changes)
			mustFor(t)(err)
		}
	}
	revoked := func(n int, err error) {
		if n != 1 || err != nil {
			t.Errorf("revoked %d sessions: %v", n, err)
		}
	}
	return map[string]func(func(), access.Principal){
		"cancel": func(cancel func(), _ access.Principal) { cancel() },
		"grant":  func(_ func(), p access.Principal) { revoked(f.runtime.RevokeGrant(t.Context(), p.Credential.GrantID)) },
		"connection": func(func(), access.Principal) {
			revoked(f.runtime.RevokeConnection(t.Context(), fmt.Sprint(f.refs["x"].ConnectionID)))
		},
		"read only": policy(settings.MCPChanges{ReadOnly: new(true)}),
		"disable":   policy(settings.MCPChanges{Enabled: new(false)}),
	}
}

func TestSQLiteBatchInterruptions(t *testing.T) {
	failing := []string{"INSERT INTO edits VALUES (3)", "INSERT INTO missing VALUES (1)"}
	afterExecute := func(r *steppedRuntime, stop func()) { r.afterExecute = stop }
	beforeCommit := func(r *steppedRuntime, stop func()) { r.beforeCommit = stop }
	beforeRollback := func(r *steppedRuntime, stop func()) { r.beforeRollback = stop }
	for how, cases := range map[string][]interruption{
		"cancel": {
			{name: "between statements", want: "rolled_back", err: context.Canceled, arrange: afterExecute},
			{name: "before commit", want: "unknown", err: execution.ErrOutcomeUnknown, arrange: beforeCommit},
			{name: "after commit", want: "applied", rows: 2, arrange: func(r *steppedRuntime, stop func()) { r.afterCommit = stop }},
			{name: "during cleanup", want: "rolled_back", err: query.ErrChangeFailed, arrange: beforeRollback, batch: failing},
		},
		// The session is gone, so nothing tells the batch how its transaction ended.
		"grant": {
			{name: "between statements", want: "unknown", err: execution.ErrOutcomeUnknown, arrange: afterExecute},
			{name: "before commit", want: "unknown", err: execution.ErrOutcomeUnknown, arrange: beforeCommit},
			{name: "during cleanup", want: "unknown", err: execution.ErrOutcomeUnknown, arrange: beforeRollback, batch: failing},
		},
		"connection": {
			{name: "between statements", want: "unknown", err: execution.ErrOutcomeUnknown, arrange: afterExecute},
			{name: "before commit", want: "unknown", err: execution.ErrOutcomeUnknown, arrange: beforeCommit},
		},
	} {
		for _, tc := range cases {
			t.Run(how+" "+tc.name, func(t *testing.T) {
				f := newSQLiteFixture(t, newTestDeps(t))
				f.interrupt(t, tc, f.stops(t)[how])
			})
		}
	}
	for _, how := range []string{"cancel", "grant", "connection", "read only", "disable"} {
		t.Run(how+" during a statement", func(t *testing.T) {
			f := newSQLiteFixture(t, newTestDeps(t))
			_, err := f.admin.ExecContext(t.Context(), "CREATE VIEW endless AS "+endlessRead)
			mustFor(t)(err)
			f.interrupt(t, interruption{
				want: "rolled_back", err: context.Canceled, batch: []string{"INSERT INTO edits VALUES (3)", "INSERT INTO edits SELECT * FROM endless", "INSERT INTO edits VALUES (4)"},
				arrange: func(_ *steppedRuntime, stop func()) { go func() { <-endlessStarted; stop() }() },
			}, f.stops(t)[how])
		})
	}
}

// A deferred constraint fails the commit itself. SQLWarden cannot tell this from
// a lost answer, so it must not promise a rollback.
func TestSQLiteBatchCommitFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "target.db")
	f := newActionFixture(t, newTestDeps(t), targetCredentials{"sqlite", path + "?_pragma=foreign_keys(1)"}, "sqlite")
	f.useDriver(t, "sqlite")
	_, err := f.admin.ExecContext(t.Context(), "CREATE TABLE parents (id INTEGER PRIMARY KEY); CREATE TABLE children (id INTEGER REFERENCES parents (id) DEFERRABLE INITIALLY DEFERRED)")
	mustFor(t)(err)
	p := f.delegate(t, access.CredentialAPIKey)
	out, err := f.change(t.Context(), p, false, "INSERT INTO edits VALUES (3)", "INSERT INTO children VALUES (5)")
	if !errors.Is(err, execution.ErrOutcomeUnknown) || out.Outcome != "unknown" || out.RowsAffected != nil {
		t.Fatalf("batch %+v, %v", out, err)
	}
	f.requireRows(t, "edits", 0)
	f.requireRows(t, "children", 0)
	out, err = f.change(t.Context(), p, false, "INSERT INTO children VALUES (5)", "INSERT INTO parents VALUES (5)")
	if err != nil || out.Outcome != "applied" {
		t.Fatalf("batch that is valid at commit: %+v, %v", out, err)
	}
	f.requireRows(t, "children", 1)
}
