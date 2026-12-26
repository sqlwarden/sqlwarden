package sqlserver

import (
	"database/sql"
	"testing"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
)

func TestAgentActionUnsupported(t *testing.T) {
	d := newConnectedDriver(t)
	if _, ok := any(d).(engine.ReadOnlyDriver); ok {
		t.Fatal("agent actions must not use an unenforced read-only mode")
	}
	ctx, db := t.Context(), d.DB()
	if tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true}); err == nil {
		_ = tx.Rollback()
		t.Fatal("driver accepted a read-only transaction; check enforcement")
	}
	if _, err := db.ExecContext(ctx, "CREATE SEQUENCE action_seq START WITH 1"); err != nil {
		t.Fatalf("sequence setup: %T", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "DROP SEQUENCE action_seq") }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal("begin")
	}
	defer func() { _ = tx.Rollback() }()
	const read = "SELECT NEXT VALUE FOR action_seq"
	classification, err := d.Classify(ctx, classifier.Request{SQL: read})
	if err != nil || classification.Kind != classifier.KindDQL {
		t.Fatal("expected a classified read")
	}
	stmt, err := tx.PrepareContext(ctx, read)
	if err != nil {
		t.Fatalf("prepare read: %T", err)
	}
	defer func() { _ = stmt.Close() }()
	var first, second int
	if err := stmt.QueryRowContext(ctx).Scan(&first); err != nil {
		t.Fatalf("advance sequence: %T", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal("rollback")
	}
	if err := db.QueryRowContext(ctx, "SELECT NEXT VALUE FOR action_seq").Scan(&second); err != nil || second != first+1 {
		t.Fatalf("expected sequence change to survive rollback: %T", err)
	}
}
