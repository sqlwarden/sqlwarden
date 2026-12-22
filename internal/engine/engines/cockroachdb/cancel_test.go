package cockroachdb

import (
	"context"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine/cursor"
)

func TestStatementCancelKeepsTransaction(t *testing.T) {
	d := connect(t)
	bg := context.Background()
	if err := d.BeginTx(bg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if d.InTransaction() {
			_ = d.Rollback(bg)
		}
	})
	if _, err := d.Execute(bg, "CREATE TABLE cancel_probe (id INT)"); err != nil {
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
	_, err := d.Query(stmtCtx, "SELECT pg_sleep(60)")
	release()
	cancel()
	if err == nil {
		t.Fatal("cancelled pg_sleep returned no error")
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

func TestStatementCancelStopsCursorOnServer(t *testing.T) {
	d := connect(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stmtCtx, release := d.StatementContext(ctx)
	timer := time.AfterFunc(500*time.Millisecond, cancel)
	defer timer.Stop()
	start := time.Now()
	opened, err := d.StartQuery(stmtCtx, cursor.QueryRequest{SQL: "SELECT pg_sleep(61)"})
	if err == nil {
		_, _, err = opened.Fetch(stmtCtx, cursor.ScanOptions{MaxRows: 10})
		_ = opened.Close()
	}
	stopped := release()
	if err == nil {
		t.Fatal("cancelled cursor returned no error")
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second || !stopped {
		t.Fatalf("cursor stopped after %s, confirmed = %v (%v), want a prompt, confirmed stop", elapsed, stopped, err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		rs, err := d.Query(context.Background(), "SELECT query_id FROM [SHOW CLUSTER QUERIES] WHERE query LIKE '%pg_sleep%' AND query NOT LIKE '%SHOW%'")
		if err != nil {
			t.Fatal(err)
		}
		if len(rs.Rows) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the cancelled cursor is still running on the server")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
