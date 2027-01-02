package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

func TestBatchEntries(t *testing.T) {
	var d any = &sqliteDriver{}
	batch, ok := d.(transaction.AtomicBatch)
	if !ok {
		t.Fatal("SQLite must support atomic batches")
	}
	for _, tc := range []struct {
		sql    string
		accept bool
	}{
		{"INSERT INTO edits VALUES (1)", true},
		{"INSERT INTO edits VALUES (1);", true},
		{"INSERT INTO main.edits (id) VALUES (1), (2)", true},
		{"INSERT INTO edits DEFAULT VALUES", true},
		{"INSERT INTO edits SELECT id FROM other", true},
		{"INSERT INTO edits VALUES (1) ON CONFLICT (id) DO UPDATE SET id = 2", true},
		{"INSERT OR IGNORE INTO edits VALUES (1)", true},
		{"INSERT OR ROLLBACK INTO edits VALUES (1)", true},
		{"REPLACE INTO edits VALUES (1)", true},
		{"UPDATE edits SET id = 2 WHERE id = 1", true},
		{"UPDATE edits SET id = 2", true},
		{"DELETE FROM edits WHERE id = 1", true},
		{"DELETE FROM edits", true},

		{"WITH c AS (SELECT 1) DELETE FROM edits WHERE id IN (SELECT * FROM c)", false},
		{"INSERT INTO edits VALUES (1) RETURNING id", false},
		{"UPDATE edits SET id = 2 WHERE id = 1 RETURNING id", false},
		{"DELETE FROM edits WHERE id = 1 RETURNING id", false},
		{"UPDATE sqlite_sequence SET seq = 1 WHERE name = 'edits'", false},
		{`INSERT INTO "SQLite_Sequence" VALUES ('edits', 1)`, false},
		{"DELETE FROM main.sqlite_stat1", false},
		{"INSERT INTO edits VALUES ('a\x00b')", false},
		{"INSERT INTO edits VALUES (1); INSERT INTO edits VALUES (2)", false},
		{"INSERT INTO edits VALUES ('a;b')", false},
		{"SELECT 1", false},
		{"EXPLAIN DELETE FROM edits", false},
		{"CREATE TABLE other (id INTEGER)", false},
		{"ALTER TABLE edits ADD COLUMN note TEXT", false},
		{"DROP TABLE edits", false},
		{"CREATE VIRTUAL TABLE words USING fts5(word)", false},
		{"BEGIN", false},
		{"COMMIT", false},
		{"END", false},
		{"ROLLBACK", false},
		{"SAVEPOINT s", false},
		{"RELEASE s", false},
		{"ROLLBACK TO s", false},
		{"PRAGMA user_version = 1", false},
		{"ATTACH 'other.db' AS other", false},
		{"DETACH other", false},
		{"VACUUM", false},
		{"ANALYZE", false},
		{"REINDEX edits", false},
		{"not a statement", false},
		{"-- comment only", false},
		{"", false},
	} {
		cl, err := batch.ClassifyBatchEntry(t.Context(), tc.sql)
		if err != nil {
			t.Fatalf("%q: %v", tc.sql, err)
		}
		if accept := cl.Kind == classifier.KindDML && cl.StatementCount == 1; accept != tc.accept || !accept && cl.Kind != classifier.KindUnknown {
			t.Errorf("%q: %+v, want accepted = %t", tc.sql, cl, tc.accept)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if cl, err := batch.ClassifyBatchEntry(ctx, "INSERT INTO edits VALUES (1)"); err == nil || cl.Kind == classifier.KindDML {
		t.Errorf("classified after cancellation: %+v, %v", cl, err)
	}
}

// endedTransaction inserts a row and then runs failing, which makes SQLite end
// the transaction on its own.
func endedTransaction(t *testing.T, failing string) *sqliteDriver {
	t.Helper()
	d, admin, _ := pinnedSession(t)
	_ = d.pinned.Close()
	d.pinned = nil
	if _, err := admin.ExecContext(t.Context(), `CREATE TABLE keyed (id INTEGER PRIMARY KEY); INSERT INTO keyed VALUES (1);
CREATE TABLE exclusive_ids (id INTEGER PRIMARY KEY ON CONFLICT ROLLBACK); INSERT INTO exclusive_ids VALUES (1);
CREATE TABLE guarded (id INTEGER);
CREATE TRIGGER guard BEFORE INSERT ON guarded BEGIN SELECT RAISE(ROLLBACK, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if err := d.BeginTx(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(t.Context(), "INSERT INTO edits VALUES (2)"); err != nil {
		t.Fatal(err)
	}
	if err := d.Savepoint(t.Context(), "before"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if failing == endlessWrite {
		go func() { <-endlessStarted; cancel() }()
	}
	stmtCtx, release := d.StatementContext(ctx)
	_, err := d.Execute(stmtCtx, failing)
	if stopped := release(); err == nil || !stopped {
		t.Fatalf("statement returned %v, stopped = %t", err, stopped)
	}
	if err := d.RollbackToSavepoint(t.Context(), "before"); err == nil {
		t.Fatal("the transaction outlived the failure, so this test proves nothing")
	}
	return d
}

const endlessWrite = "INSERT INTO edits " + endlessRead

func TestRollbackAfterSQLiteEndedTheTransaction(t *testing.T) {
	for name, failing := range map[string]string{
		"statement conflict clause": "INSERT OR ROLLBACK INTO keyed VALUES (1)",
		"table conflict clause":     "INSERT INTO exclusive_ids VALUES (1)",
		"trigger":                   "INSERT INTO guarded VALUES (1)",
		"interrupted write":         endlessWrite,
	} {
		t.Run(name, func(t *testing.T) {
			d := endedTransaction(t, failing)
			if err := d.Rollback(t.Context()); !errors.Is(err, transaction.ErrAlreadyEnded) {
				t.Fatalf("Rollback() = %v, want the end of the transaction reported", err)
			}
			if d.InTransaction() {
				t.Fatal("transaction still open")
			}
			rs, err := d.Query(t.Context(), "SELECT count(*) FROM edits")
			if err != nil || rs.Rows[0][0].Integer != 1 {
				t.Fatalf("rows after rollback: %+v, %v", rs, err)
			}
		})
	}
}

func TestRollbackIsNotAssumed(t *testing.T) {
	d := endedTransaction(t, "INSERT OR ROLLBACK INTO keyed VALUES (1)")
	d.txHandle = 0 // the transaction state cannot be read
	if err := d.Rollback(t.Context()); err == nil || errors.Is(err, transaction.ErrAlreadyEnded) {
		t.Fatalf("Rollback() = %v, want an unexplained failure", err)
	}

	d = &sqliteDriver{}
	if err := d.Connect(t.Context(), engine.ConnectionConfig{DSN: t.TempDir() + "/commit.db"}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if _, err := d.Execute(t.Context(), "CREATE TABLE exclusive_ids (id INTEGER PRIMARY KEY ON CONFLICT ROLLBACK)"); err != nil {
		t.Fatal(err)
	}
	if err := d.BeginTx(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(t.Context(), "INSERT INTO exclusive_ids VALUES (1), (1)"); err == nil {
		t.Fatal("duplicate accepted")
	}
	if err := d.Commit(t.Context()); err == nil {
		t.Fatal("commit reported success for a transaction that SQLite rolled back")
	}

	// The editor can run a COMMIT of the user. A rollback must not hide it.
	if err := d.BeginTx(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{"INSERT INTO exclusive_ids VALUES (2)", "COMMIT"} {
		if _, err := d.Execute(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Rollback(t.Context()); err == nil {
		t.Fatal("rollback reported success for committed changes")
	}
}
