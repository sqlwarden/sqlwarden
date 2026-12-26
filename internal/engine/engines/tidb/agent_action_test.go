package tidb

import (
	"testing"

	"github.com/sqlwarden/internal/engine"
)

func TestAgentActionUnsupported(t *testing.T) {
	d := connect(t)
	if _, ok := any(d).(engine.ReadOnlyDriver); ok {
		t.Fatal("agent actions must not use an unenforced read-only mode")
	}
	ctx, db := t.Context(), d.DB()
	if _, err := db.ExecContext(ctx, "CREATE SEQUENCE action_seq"); err != nil {
		t.Fatalf("sequence setup: %T", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "DROP SEQUENCE action_seq") }()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal("connect")
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "START TRANSACTION READ ONLY AS OF TIMESTAMP NOW(6)"); err != nil {
		t.Fatalf("start historical read: %T", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "ROLLBACK") }()
	var first, second int
	if err := conn.QueryRowContext(ctx, "SELECT NEXTVAL(action_seq)").Scan(&first); err != nil {
		t.Fatalf("advance sequence: %T", err)
	}
	if _, err := conn.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal("rollback")
	}
	if err := conn.QueryRowContext(ctx, "SELECT NEXTVAL(action_seq)").Scan(&second); err != nil || second != first+1 {
		t.Fatalf("expected sequence change to survive rollback: %T", err)
	}
}
