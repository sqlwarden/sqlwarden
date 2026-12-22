package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine"
)

func TestStatementCancelKeepsTransactionAfterInterruptedRead(t *testing.T) {
	bg := context.Background()
	d := &sqliteDriver{}
	if err := d.Connect(bg, engine.ConnectionConfig{DSN: filepath.Join(t.TempDir(), "cancel.db"), Driver: "sqlite"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := d.Execute(bg, "CREATE TABLE cancel_probe (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if err := d.BeginTx(bg); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(bg, "INSERT INTO cancel_probe VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if err := d.Savepoint(bg, "before_read"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(bg, 200*time.Millisecond)
	stmtCtx, release := d.StatementContext(ctx)
	_, err := d.Query(stmtCtx, "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000000000) SELECT count(*) FROM c")
	stopped := release()
	cancel()
	if !stopped {
		t.Fatal("an interrupted statement must be confirmed as stopped")
	}
	if err == nil {
		t.Fatal("interrupted read returned no error")
	}

	if err := d.RollbackToSavepoint(bg, "before_read"); err != nil {
		t.Fatalf("RollbackToSavepoint after interrupt: %v, want the transaction usable", err)
	}
	if err := d.Commit(bg); err != nil {
		t.Fatalf("Commit after interrupt: %v", err)
	}
	rs, err := d.Query(bg, "SELECT id FROM cancel_probe")
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("rows after commit = %+v, %v, want 1", rs, err)
	}
}

// The handle comes from an unexported field of modernc.org/sqlite. If an
// upgrade changes it, rows after the first can no longer be interrupted.
func TestConnHandleIsAvailable(t *testing.T) {
	ctx := context.Background()
	d := &sqliteDriver{}
	if err := d.Connect(ctx, engine.ConnectionConfig{DSN: ":memory:", Driver: "sqlite"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	conn, err := d.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if connHandle(conn) == 0 {
		t.Fatal("no connection handle")
	}
}

func TestStatementCancelKeepsConnectionState(t *testing.T) {
	bg := context.Background()
	d := &sqliteDriver{}
	if err := d.Connect(bg, engine.ConnectionConfig{DSN: ":memory:", Driver: "sqlite"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := d.Execute(bg, "CREATE TABLE kept (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(bg, 200*time.Millisecond)
	defer cancel()
	stmtCtx, release := d.StatementContext(ctx)
	_, err := d.Query(stmtCtx, "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000000000) SELECT x FROM c WHERE x = 1 OR x = 5000000000")
	if !release() || err == nil {
		t.Fatalf("interrupted read: err = %v, want an error and a confirmed stop", err)
	}
	if _, err := d.Query(bg, "SELECT id FROM kept"); err != nil {
		t.Fatalf("in-memory table after an interrupt: %v, want the connection kept", err)
	}
}
