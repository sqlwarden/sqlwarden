package execution_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/execution/executiontest"

	_ "github.com/sqlwarden/internal/engine/engines/sqlite"
)

// A file database per connection is required: pooled connections to
// ":memory:" each see their own empty database.
type fileProvider struct{ dir string }

func (p fileProvider) Resolve(_ context.Context, ref credentials.ConnectionRef) (credentials.Credentials, error) {
	return credentials.Credentials{Driver: "sqlite", DSN: filepath.Join(p.dir, ref.ConnectionID+".db")}, nil
}

type allowPolicy struct{}

func (allowPolicy) Check(context.Context, string, string) error { return nil }

func newLocalFactory(t testing.TB) execution.Runtime {
	provider := fileProvider{dir: t.TempDir()}
	r := execution.NewLocal(execution.LocalConfig{
		Credentials: provider,
		Policy:      allowPolicy{},
		IdleTimeout: time.Hour,
	})
	t.Cleanup(r.Shutdown)
	return r
}

func TestLocalRuntimeContract(t *testing.T) {
	executiontest.RunRuntimeContract(t, newLocalFactory, executiontest.Fixture{
		Scope: execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: "c1"},
		ReturningInsert: "INSERT INTO widgets(name) WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000) " +
			"SELECT hex(zeroblob(2500)) FROM c RETURNING id, name",
	})
}

// SQLite rolls the whole transaction back when a write in it is interrupted, so
// closing the cursor of a write must wait for a running fetch instead.
func TestClosingAWriteDuringAFetchKeepsTheTransaction(t *testing.T) {
	const written = 100000 // the fetch takes at least 20 ms, so it still runs when the cursor is closed
	ctx := context.Background()
	rt := newLocalFactory(t)
	for _, mode := range []execution.TxMode{execution.TxModeAuto, execution.TxModeManual} {
		t.Run(string(mode), func(t *testing.T) {
			scope := execution.Scope{OrgID: "o1", WorkspaceID: "w1", AccountID: "a1", ConnectionID: "slow-write-" + string(mode)}
			info, err := rt.Open(ctx, execution.OpenRequest{Scope: scope})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := rt.Execute(ctx, scope, execution.ExecuteRequest{SessionID: info.ID, SQL: "CREATE TABLE t (id INTEGER)"}); err != nil {
				t.Fatal(err)
			}
			if _, err := rt.SetMode(ctx, scope, info.ID, mode); err != nil {
				t.Fatal(err)
			}
			if _, err := rt.Execute(ctx, scope, execution.ExecuteRequest{SessionID: info.ID, SQL: "INSERT INTO t VALUES (1)"}); err != nil {
				t.Fatal(err)
			}
			query, err := rt.Query(ctx, scope, execution.QueryRequest{
				SessionID: info.ID, UseCursor: true, PageSize: 1,
				SQL: fmt.Sprintf("INSERT INTO t WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < %d) "+
					"SELECT x FROM c RETURNING id", written),
			})
			if err != nil || query.CursorID == "" {
				t.Fatalf("Query() = %+v, %v, want an open cursor", query, err)
			}
			fetched := make(chan error, 1)
			go func() {
				_, err := rt.Fetch(ctx, scope, execution.FetchRequest{SessionID: info.ID, CursorID: query.CursorID, PageSize: 2 * written, Limits: execution.Limits{MaxRows: 2 * written}})
				fetched <- err
			}()
			time.Sleep(5 * time.Millisecond)
			if err := rt.CloseCursor(ctx, scope, info.ID, query.CursorID); err != nil {
				t.Fatal(err)
			}
			if err := <-fetched; err != nil {
				t.Fatalf("Fetch() of a write = %v, want it to run to its end", err)
			}
			if mode == execution.TxModeManual {
				if _, err := rt.Commit(ctx, scope, info.ID); err != nil {
					t.Fatal(err)
				}
			}
			res, err := rt.Query(ctx, scope, execution.QueryRequest{SessionID: info.ID, SQL: "SELECT count(*) FROM t"})
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Result.Rows[0][0].Integer; got != written+1 {
				t.Fatalf("rows = %d, want %d", got, written+1)
			}
		})
	}
}
