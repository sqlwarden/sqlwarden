package mariadb

import (
	"context"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/enginetest"
	"github.com/sqlwarden/internal/engine/metadata"
)

func TestStatementCancelStopsCursorOnServer(t *testing.T) {
	d := connect(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stmtCtx, release := d.StatementContext(ctx)
	timer := time.AfterFunc(500*time.Millisecond, cancel)
	defer timer.Stop()
	start := time.Now()
	opened, err := d.StartQuery(stmtCtx, cursor.QueryRequest{SQL: "SELECT SLEEP(61) FROM (SELECT 1 UNION ALL SELECT 2) AS two"})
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
		rs, err := d.Query(context.Background(), "SELECT ID FROM information_schema.processlist WHERE INFO LIKE '%SLEEP(61)%' AND ID <> CONNECTION_ID()")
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

func TestMetadataLoadsOnThePinnedConnection(t *testing.T) {
	d := connect(t)
	scope := metadata.NewScopePath(metadata.ScopeSegment{Kind: "database", Name: "testdb"})
	navExec(t, d, "CREATE TABLE testdb.pinned_t (id INT PRIMARY KEY, body JSON, INDEX pinned_ix (id))", "CREATE SEQUENCE testdb.pinned_seq")
	t.Cleanup(func() { navExec(t, d, "DROP TABLE testdb.pinned_t", "DROP SEQUENCE testdb.pinned_seq") })
	table := metadata.ObjectRef{Scope: scope, Kind: "table", Name: "pinned_t"}
	enginetest.RunPinnedMetadataContract(t, d, []metadata.ScopePath{"", scope, table.Path()},
		[]metadata.ObjectRef{table, {Scope: scope, Kind: "sequence", Name: "pinned_seq"},
			{Scope: scope, Kind: "index", Name: "pinned_ix"}, {Scope: scope, Kind: "constraint", Name: "PRIMARY"}})
}
