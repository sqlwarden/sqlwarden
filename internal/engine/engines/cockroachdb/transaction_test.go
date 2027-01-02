package cockroachdb

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution"
)

const undefinedSetting = "42704"

type editorTarget struct{}

func (editorTarget) Check(context.Context, string, string) error { return nil }

func (editorTarget) Resolve(context.Context, credentials.ConnectionRef) (credentials.Credentials, error) {
	return credentials.Credentials{Driver: "cockroachdb", DSN: testDSN}, nil
}

// editor is a database session as the SQL editor uses it, with an observer on
// a connection of its own.
type editor struct {
	*testing.T
	rt       execution.Runtime
	scope    execution.Scope
	id       execution.SessionID
	observer *sql.DB
}

// newEditor opens a session in auto-commit mode next to a table with one row,
// whose value is 10.
func newEditor(t *testing.T) *editor {
	t.Helper()
	e := &editor{T: t, observer: connect(t).DB(), scope: execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: "c1"}}
	drop := func() {
		for _, table := range []string{"editor_rows", "editor_new"} {
			if _, err := e.observer.ExecContext(context.Background(), "DROP TABLE IF EXISTS "+table); err != nil {
				t.Errorf("drop %s: %v", table, err)
			}
		}
	}
	drop()
	t.Cleanup(drop)
	for _, q := range []string{"CREATE TABLE editor_rows (id INT PRIMARY KEY, value INT)", "INSERT INTO editor_rows VALUES (1, 10)"} {
		if _, err := e.observer.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	rt := execution.NewLocal(execution.LocalConfig{Credentials: editorTarget{}, Policy: editorTarget{}, IdleTimeout: time.Hour})
	t.Cleanup(rt.Shutdown)
	info, err := rt.Open(t.Context(), execution.OpenRequest{Scope: e.scope})
	if err != nil {
		t.Fatal(err)
	}
	e.rt, e.id = rt, info.ID
	return e
}

func (e *editor) mode(mode execution.TxMode) {
	e.Helper()
	if _, err := e.rt.SetMode(e.Context(), e.scope, e.id, mode); err != nil {
		e.Fatal(err)
	}
}

func (e *editor) run(ctx context.Context, query string) error {
	_, err := e.rt.Execute(ctx, e.scope, execution.ExecuteRequest{SessionID: e.id, SQL: query})
	return err
}

func (e *editor) exec(queries ...string) {
	e.Helper()
	for _, query := range queries {
		if err := e.run(e.Context(), query); err != nil {
			e.Fatalf("%s: %v", query, err)
		}
	}
}

func (e *editor) requireOpen(want bool) {
	e.Helper()
	status, err := e.rt.Status(e.Context(), e.scope, e.id)
	if err != nil || status.Open != want {
		e.Fatalf("transaction open = %v, %v, want %v", status.Open, err, want)
	}
}

// requireSaved checks what another user sees. High priority reads the last
// committed row instead of waiting for the open transaction.
func (e *editor) requireSaved(value, newTables int) {
	e.Helper()
	ctx, cancel := context.WithTimeout(e.Context(), 20*time.Second)
	defer cancel()
	conn, err := e.observer.Conn(ctx)
	if err != nil {
		e.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "BEGIN PRIORITY HIGH"); err != nil {
		e.Fatal(err)
	}
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK") }()
	var gotValue, gotTables int
	if err := conn.QueryRowContext(ctx, "SELECT value FROM editor_rows WHERE id = 1").Scan(&gotValue); err != nil {
		e.Fatalf("observe row: %v", err)
	}
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM pg_catalog.pg_tables WHERE tablename = 'editor_new'").Scan(&gotTables); err != nil {
		e.Fatalf("observe table: %v", err)
	}
	if gotValue != value || gotTables != newTables {
		e.Fatalf("another user sees value %d and %d new tables, want %d and %d", gotValue, gotTables, value, newTables)
	}
}

func (e *editor) commit() {
	e.Helper()
	if _, err := e.rt.Commit(e.Context(), e.scope, e.id); err != nil {
		e.Fatalf("commit: %v", err)
	}
}

func (e *editor) rollback() {
	e.Helper()
	if _, err := e.rt.Rollback(e.Context(), e.scope, e.id); err != nil {
		e.Fatalf("rollback: %v", err)
	}
}

const (
	editRow     = "UPDATE editor_rows SET value = 20 WHERE id = 1"
	createTable = "CREATE TABLE editor_new (id INT)"
)

func TestSchemaChangeStaysInManualTransaction(t *testing.T) {
	t.Run("rollback", func(t *testing.T) {
		e := newEditor(t)
		e.mode(execution.TxModeManual)
		e.exec(editRow, createTable)
		e.requireOpen(true)
		e.requireSaved(10, 0)
		e.rollback()
		e.requireOpen(false)
		e.requireSaved(10, 0)
	})
	t.Run("commit", func(t *testing.T) {
		e := newEditor(t)
		e.mode(execution.TxModeManual)
		e.exec(editRow, createTable)
		e.requireSaved(10, 0)
		e.commit()
		e.requireOpen(false)
		e.requireSaved(20, 1)
	})
}

// CockroachDB cannot go back to a savepoint once a schema change has touched the
// transaction, even when it refused the change. The session then rolls back
// everything. In no case may the earlier edit be saved.
func TestRefusedSchemaChangeSavesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		change string
		open   bool
	}{
		"kept":            {"DROP TABLE editor_missing", true},
		"existing table":  {"CREATE TABLE editor_rows (id INT)", false},
		"type conversion": {"ALTER TABLE editor_rows ALTER COLUMN value TYPE STRING", false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEditor(t)
			e.mode(execution.TxModeManual)
			e.exec(editRow)
			err := e.run(t.Context(), tc.change)
			if code, ok := (&driver{}).ErrorCode(err); !ok {
				t.Fatalf("schema change = %v (%s), want the target's refusal", err, code)
			}
			e.requireOpen(tc.open)
			e.requireSaved(10, 0)
			if tc.open {
				e.commit()
				e.requireSaved(20, 0)
				return
			}
			e.exec(editRow, createTable)
			e.requireSaved(10, 0)
			e.rollback()
			e.requireSaved(10, 0)
		})
	}
}

// Under READ COMMITTED, 25.4 refuses a schema change that it may not commit
// first, and 23.2 accepts it into the transaction.
func TestSchemaChangeUnderReadCommitted(t *testing.T) {
	e := newEditor(t)
	e.mode(execution.TxModeManual)
	e.exec("SET TRANSACTION ISOLATION LEVEL READ COMMITTED", editRow)
	err := e.run(t.Context(), createTable)
	if code, _ := (&driver{}).ErrorCode(err); err != nil && code != "0A000" {
		t.Fatalf("schema change = %v (%s), want it accepted or refused as unsupported", err, code)
	}
	e.requireOpen(true)
	e.requireSaved(10, 0)
	e.rollback()
	e.requireSaved(10, 0)
}

func TestCancelAfterSchemaChangeKeepsManualTransaction(t *testing.T) {
	e := newEditor(t)
	e.mode(execution.TxModeManual)
	for range 2 {
		e.exec(editRow, createTable)
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		err := e.run(ctx, "SELECT pg_sleep(60)")
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("cancelled statement = %v", err)
		}
		e.requireOpen(true)
		e.exec("INSERT INTO editor_new VALUES (1)", "ALTER TABLE editor_rows ADD COLUMN note STRING")
		e.requireSaved(10, 0)
		e.rollback()
		e.requireSaved(10, 0)
	}
}

func TestSchemaChangeInAutoCommitMode(t *testing.T) {
	e := newEditor(t)
	e.exec(createTable)
	e.requireOpen(false)
	e.requireSaved(10, 1)
	e.exec("DROP TABLE editor_new")
	e.requireSaved(10, 0)
	e.mode(execution.TxModeManual)
	e.exec(editRow)
	e.rollback()
	e.mode(execution.TxModeAuto)
	e.exec(editRow, createTable)
	e.requireOpen(false)
	e.requireSaved(20, 1)
}

// commitsBeforeDDL returns the value of the setting, or "" when the server
// refuses its name as unknown. Every other error fails the test.
func commitsBeforeDDL(t *testing.T, d *driver) string {
	t.Helper()
	listed, err := d.Query(t.Context(), "SELECT setting FROM pg_catalog.pg_settings WHERE name = 'autocommit_before_ddl'")
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Rows) == 1 {
		return listed.Rows[0][0].Text
	}
	_, err = connect(t).Query(t.Context(), "SHOW autocommit_before_ddl")
	if code, _ := d.ErrorCode(err); code != undefinedSetting {
		t.Fatalf("a setting that is not listed = %v, want SQLSTATE %s", err, undefinedSetting)
	}
	return ""
}

func TestManualTransactionRestoresSetting(t *testing.T) {
	d := connect(t)
	d.DB().SetMaxOpenConns(1)
	ctx := t.Context()
	initial := commitsBeforeDDL(t, d)
	inside := ""
	if initial != "" {
		inside = "off"
	}
	t.Logf("autocommit_before_ddl is %q by default", initial)
	begin := func() {
		t.Helper()
		if err := d.BeginTx(ctx); err != nil {
			t.Fatal(err)
		}
		if got := commitsBeforeDDL(t, d); got != inside {
			t.Fatalf("setting in a manual transaction = %q, want %q", got, inside)
		}
	}
	for name, end := range map[string]func() error{
		"commit":   func() error { return d.Commit(ctx) },
		"rollback": func() error { return d.Rollback(ctx) },
		"failed": func() error {
			if _, err := d.Query(ctx, "SELECT 1/0"); err == nil {
				return errors.New("division by zero succeeded")
			}
			return d.Rollback(ctx)
		},
		"savepoint": func() error {
			if err := d.Savepoint(ctx, "sp"); err != nil {
				return err
			}
			if _, err := d.Query(ctx, "SELECT 1/0"); err == nil {
				return errors.New("division by zero succeeded")
			}
			if err := d.RollbackToSavepoint(ctx, "sp"); err != nil {
				return err
			}
			if got := commitsBeforeDDL(t, d); got != inside {
				t.Errorf("setting after savepoint recovery = %q, want %q", got, inside)
			}
			return d.Commit(ctx)
		},
	} {
		begin()
		if err := end(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := commitsBeforeDDL(t, d); got != initial {
			t.Fatalf("setting after %s = %q, want %q", name, got, initial)
		}
	}
	if err := d.BeginTx(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.BeginTx(ctx); err == nil || !d.InTransaction() {
		t.Fatalf("second BeginTx = %v, open = %v, want an error and the first transaction", err, d.InTransaction())
	}
	if err := d.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
}

// A first statement can still choose the isolation level or the read timestamp.
func TestManualTransactionAcceptsSetTransaction(t *testing.T) {
	for _, first := range []string{
		"SET TRANSACTION ISOLATION LEVEL SERIALIZABLE", "SET TRANSACTION PRIORITY LOW",
		"SET TRANSACTION AS OF SYSTEM TIME '-1ms'", "SET TRANSACTION READ ONLY",
	} {
		e := newEditor(t)
		e.mode(execution.TxModeManual)
		e.exec(first, "SELECT 1")
		e.rollback()
	}
}

func TestBeginFailsWhenSettingCannotBeRead(t *testing.T) {
	admin := connect(t).DB()
	exec := func(query string) {
		t.Helper()
		if _, err := admin.ExecContext(context.Background(), query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec("CREATE USER IF NOT EXISTS settings_reader")
	exec("REVOKE SELECT ON pg_catalog.pg_settings FROM public")
	t.Cleanup(func() { exec("GRANT SELECT ON pg_catalog.pg_settings TO public") })

	target, err := url.Parse(testDSN)
	if err != nil {
		t.Fatal(err)
	}
	target.User = url.User("settings_reader")
	d := &driver{}
	if err := d.Connect(t.Context(), engine.ConnectionConfig{DSN: target.String(), Driver: "cockroachdb"}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	d.DB().SetMaxOpenConns(1)
	err = d.BeginTx(t.Context())
	if code, _ := d.ErrorCode(err); code != "42501" {
		t.Fatalf("BeginTx = %v (%s), want the permission error", err, code)
	}
	if d.InTransaction() {
		t.Fatal("a transaction stayed open")
	}
	if err := d.Rollback(t.Context()); !errors.Is(err, transaction.ErrNoOpenTransaction) {
		t.Fatalf("Rollback = %v, want no open transaction", err)
	}
	status, err := d.Query(t.Context(), "SHOW transaction_status")
	if err != nil || status.Rows[0][0].Text != "NoTxn" {
		t.Fatalf("connection after the failure = %+v, %v, want no transaction", status, err)
	}
}
