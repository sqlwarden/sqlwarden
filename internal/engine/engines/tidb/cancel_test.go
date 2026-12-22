package tidb

import (
	"context"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine/cursor"
)

// A killed SLEEP ends without an error on TiDB, so the test cancels a join.
const slowJoin = "WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM n WHERE x < 1000) SELECT /* slow-join */ COUNT(*) FROM n a, n b, n c, n d"

func TestStatementCancelStopsCursorOnServer(t *testing.T) {
	d := connect(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stmtCtx, release := d.StatementContext(ctx)
	timer := time.AfterFunc(500*time.Millisecond, cancel)
	defer timer.Stop()
	start := time.Now()
	opened, err := d.StartQuery(stmtCtx, cursor.QueryRequest{SQL: slowJoin})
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
		rs, err := d.Query(context.Background(), "SELECT ID FROM information_schema.processlist WHERE INFO LIKE '%slow-join%' AND ID <> CONNECTION_ID()")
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
