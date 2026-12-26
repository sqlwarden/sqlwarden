package cockroachdb

import (
	"database/sql"
	"testing"

	"github.com/sqlwarden/internal/engine"
)

func TestAgentActionUnsupported(t *testing.T) {
	d := connect(t)
	if _, ok := any(d).(engine.ReadOnlyDriver); ok {
		t.Fatal("agent actions must not use an unenforced read-only mode")
	}
	ctx, db := t.Context(), d.DB()
	if _, err := db.ExecContext(ctx, "CREATE TABLE action_edits(i int PRIMARY KEY)"); err != nil {
		t.Fatalf("table setup: %T", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "DROP TABLE action_edits") }()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read only: %T", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SELECT set_config('transaction_read_only','off',false)"); err != nil {
		t.Fatalf("change mode: %T", err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO action_edits VALUES(1)"); err != nil {
		t.Fatalf("expected a writable transaction: %T", err)
	}
}
