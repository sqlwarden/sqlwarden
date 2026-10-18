package mysql

import (
	"context"
	"testing"
	"time"
)

func TestStatementCancelKeepsTransaction(t *testing.T) {
	d := newConnectedDriver(t)
	bg := context.Background()
	if err := d.BeginTx(bg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if d.InTransaction() {
			_ = d.Rollback(bg)
		}
	})
	if _, err := d.Execute(bg, "CREATE TEMPORARY TABLE cancel_probe (id INT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(bg, "INSERT INTO cancel_probe VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if err := d.Savepoint(bg, "before_sleep"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(bg, 300*time.Millisecond)
	stmtCtx, release := d.StatementContext(ctx)
	start := time.Now()
	_, _ = d.Query(stmtCtx, "SELECT SLEEP(60) FROM (SELECT 1 UNION ALL SELECT 2) AS two")
	release()
	cancel()
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("statement ran for %s after its context ended", elapsed)
	}

	if err := d.RollbackToSavepoint(bg, "before_sleep"); err != nil {
		t.Fatalf("RollbackToSavepoint after cancel: %v, want the transaction usable", err)
	}
	rs, err := d.Query(bg, "SELECT id FROM cancel_probe")
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("rows in the transaction after cancel = %+v, %v, want 1", rs, err)
	}
	if err := d.Commit(bg); err != nil {
		t.Fatalf("Commit after cancel: %v", err)
	}
}

func TestStatementContextOutsideTransactionIsPassthrough(t *testing.T) {
	d := newConnectedDriver(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stmtCtx, release := d.StatementContext(ctx)
	defer release()
	if stmtCtx != ctx {
		t.Fatal("outside a transaction the driver's own context handling must apply")
	}
}
