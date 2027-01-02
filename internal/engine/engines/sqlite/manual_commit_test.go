package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

func TestManualCommitAdmission(t *testing.T) {
	d, ok := any(&sqliteDriver{}).(transaction.ManualCommitSession)
	if !ok {
		t.Fatal("named manual session capability is not enabled")
	}
	for _, tc := range []struct {
		sql  string
		kind classifier.Kind
	}{
		{"SELECT 1", classifier.KindDQL},
		{"SELECT COUNT(*) FROM main.edits WHERE id >= 1;", classifier.KindDQL},
		{"SELECT a.id FROM edits AS a CROSS JOIN edits AS b", classifier.KindDQL},
		{"INSERT INTO edits (id) VALUES (1), (2)", classifier.KindDML},
		{"UPDATE edits SET id = id + 1 WHERE id = 1", classifier.KindDML},
		{"DELETE FROM edits WHERE id IN (1, 2)", classifier.KindDML},
		{"CREATE TABLE extra (id int)", classifier.KindUnknown},
		{"PRAGMA table_list", classifier.KindUnknown},
		{"ATTACH DATABASE 'other.db' AS other", classifier.KindUnknown},
		{"COMMIT", classifier.KindUnknown},
		{"SAVEPOINT example", classifier.KindUnknown},
		{"SELECT 1; SELECT 2", classifier.KindUnknown},
		{"SELECT abs(id) FROM edits", classifier.KindUnknown},
		{"SELECT name FROM sqlite_schema", classifier.KindUnknown},
		{"SELECT id FROM temp.edits", classifier.KindUnknown},
		{"INSERT INTO edits VALUES (1) RETURNING id", classifier.KindUnknown},
		{"INSERT INTO edits SELECT id FROM other", classifier.KindUnknown},
		{"INSERT OR REPLACE INTO edits VALUES (1)", classifier.KindUnknown},
		{"UPDATE edits SET id = (SELECT id FROM other)", classifier.KindUnknown},
	} {
		got, err := d.ClassifyManualCommit(t.Context(), tc.sql)
		if err != nil || got.Kind != tc.kind || tc.kind != classifier.KindUnknown && got.StatementCount != 1 {
			t.Errorf("%s: got %+v, %v; want %s", tc.sql, got, err, tc.kind)
		}
	}
}

func TestManualCommitPreflightRequiresFile(t *testing.T) {
	d := &sqliteDriver{}
	if err := d.Connect(t.Context(), engine.ConnectionConfig{DSN: ":memory:"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.PinManualCommit(t.Context()); err == nil || d.InTransaction() {
		t.Fatalf("manual preflight accepted an in-memory database: %v", err)
	}
}

func TestManualCommitPinsEditorTransaction(t *testing.T) {
	d := &sqliteDriver{}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	check(d.Connect(ctx, engine.ConnectionConfig{DSN: filepath.Join(t.TempDir(), "manual.db")}))
	t.Cleanup(func() { check(d.Close()) })
	manual := any(d).(transaction.ManualCommitSession)
	check(manual.PinManualCommit(ctx))
	pin := d.pinned
	if pin == nil {
		t.Fatal("manual mode did not pin a connection")
	}
	handle := connHandle(pin)
	if handle == 0 || manual.InTransaction() {
		t.Fatal("preflight did not leave an idle pinned connection")
	}
	for _, finish := range []func(context.Context) error{manual.Rollback, manual.Commit} {
		check(manual.BeginTx(ctx))
		if d.txConn != pin || d.txHandle != handle {
			t.Fatal("the transaction did not use the pinned physical connection")
		}
		name := transaction.NewSavepointName(1)
		check(manual.Savepoint(ctx, name))
		check(manual.RollbackToSavepoint(ctx, name))
		check(finish(ctx))
		if manual.InTransaction() || d.pinned != pin || connHandle(pin) != handle {
			t.Fatal("transaction end did not leave its pinned connection available")
		}
	}
}
