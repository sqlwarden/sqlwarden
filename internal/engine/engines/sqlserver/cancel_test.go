package sqlserver

import (
	"context"
	"errors"
	"net"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cancel"
	"github.com/sqlwarden/internal/engine/cursor"
)

const slowStatement = "SELECT COUNT_BIG(*) AS n FROM sys.all_objects a, sys.all_objects b, sys.all_objects c, sys.all_objects d OPTION (MAXDOP 1)"

const manyRowsStatement = "SELECT REPLICATE('x', 4000) AS pad FROM sys.all_objects a, sys.all_objects b, sys.all_objects c OPTION (MAXDOP 1)"

// freezableProxy forwards connections to the server until it is frozen. A
// frozen proxy keeps the connections open and holds everything back.
type freezableProxy struct {
	listener net.Listener
	target   string
	mu       sync.Mutex
}

func (p *freezableProxy) freeze() (thaw func()) {
	p.mu.Lock()
	return p.mu.Unlock
}

func (p *freezableProxy) forward(dst, src net.Conn) {
	defer func() { _ = dst.Close() }()
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if err != nil {
			return
		}
		p.mu.Lock()
		_, err = dst.Write(buf[:n])
		p.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// newProxiedDriver returns a driver that is connected through a proxy.
func newProxiedDriver(t *testing.T) (*Driver, *freezableProxy) {
	t.Helper()
	dsn, err := url.Parse(testDSN)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxy := &freezableProxy{listener: listener, target: dsn.Host}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", proxy.target)
			if err != nil {
				_ = client.Close()
				return
			}
			go proxy.forward(server, client)
			go proxy.forward(client, server)
		}
	}()
	dsn.Host = listener.Addr().String()
	d := &Driver{}
	if err := d.Connect(context.Background(), engine.ConnectionConfig{DSN: dsn.String(), Driver: "sqlserver"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, proxy
}

func scalar(t *testing.T, d *Driver, sql string) int64 {
	t.Helper()
	rs, err := d.Query(context.Background(), sql)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("%s = %+v, %v", sql, rs, err)
	}
	return rs.Rows[0][0].Integer
}

func beginWithProbe(t *testing.T, d *Driver) (transactionID int64) {
	t.Helper()
	bg := context.Background()
	if err := d.BeginTx(bg); err != nil {
		t.Fatal(err)
	}
	mustExec(t, d, "CREATE TABLE #cancel_probe (id int)")
	mustExec(t, d, "INSERT INTO #cancel_probe VALUES (1)")
	return scalar(t, d, "SELECT CURRENT_TRANSACTION_ID()")
}

func requireSameTransaction(t *testing.T, d *Driver, transactionID int64) {
	t.Helper()
	if got := scalar(t, d, "SELECT CURRENT_TRANSACTION_ID()"); got != transactionID {
		t.Fatalf("transaction id = %d, want %d", got, transactionID)
	}
	if got := scalar(t, d, "SELECT COUNT_BIG(*) FROM #cancel_probe"); got != 1 {
		t.Fatalf("rows in the transaction = %d, want 1", got)
	}
}

func TestStatementCancelKeepsTransaction(t *testing.T) {
	d := newConnectedDriver(t)
	transactionID := beginWithProbe(t, d)
	for name, newContext := range map[string]func() (context.Context, context.CancelFunc){
		"deadline": func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 100*time.Millisecond)
		},
		"cancel": func() (context.Context, context.CancelFunc) {
			ctx, cancelStatement := context.WithCancel(context.Background())
			time.AfterFunc(100*time.Millisecond, cancelStatement)
			return ctx, cancelStatement
		},
	} {
		for kind, run := range map[string]func(context.Context) error{
			"query":   func(ctx context.Context) error { _, err := d.Query(ctx, slowStatement); return err },
			"execute": func(ctx context.Context) error { _, err := d.Execute(ctx, "WAITFOR DELAY '00:01:00'"); return err },
		} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				ctx, end := newContext()
				defer end()
				stmtCtx, release := d.StatementContext(ctx)
				err := run(stmtCtx)
				if !release() {
					t.Fatal("the server answered, so the stop must be confirmed")
				}
				if err == nil {
					t.Fatal("cancelled statement returned no error")
				}
				requireSameTransaction(t, d, transactionID)
			})
		}
	}
	if err := d.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestStatementCancelIsUnconfirmedWhenServerDoesNotAnswer(t *testing.T) {
	for name, run := range map[string]func(*Driver, context.Context) error{
		"query": func(d *Driver, ctx context.Context) error { _, err := d.Query(ctx, slowStatement); return err },
		"execute": func(d *Driver, ctx context.Context) error {
			_, err := d.Execute(ctx, "WAITFOR DELAY '00:01:00'")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, proxy := newProxiedDriver(t)
			ctx, cancelStatement := context.WithCancel(context.Background())
			defer cancelStatement()
			stmtCtx, release := d.StatementContext(ctx)
			thaw := func() {}
			time.AfterFunc(200*time.Millisecond, func() {
				thaw = proxy.freeze()
				cancelStatement()
			})
			start := time.Now()
			err := run(d, stmtCtx)
			confirmed := release()
			elapsed := time.Since(start)
			thaw()
			if err == nil {
				t.Fatal("statement returned no error")
			}
			if confirmed {
				t.Fatal("the stop must not be confirmed when the server did not answer")
			}
			if elapsed < cancelAnswerTimeout || elapsed > 2*cancelAnswerTimeout {
				t.Fatalf("the statement ended after %s, want about %s", elapsed, cancelAnswerTimeout)
			}
			if got := scalar(t, d, "SELECT 1"); got != 1 { // on a new connection
				t.Fatalf("SELECT 1 = %d", got)
			}
		})
	}
}

// The rows of a cursor that is not being read are closed by database/sql alone.
func TestIdleCursorCancelIsUnconfirmedWhenServerDoesNotAnswer(t *testing.T) {
	d, proxy := newProxiedDriver(t)
	ctx, cancelStatement := context.WithCancel(context.Background())
	defer cancelStatement()
	stmtCtx, release := d.StatementContext(ctx)
	c, err := d.StartQuery(stmtCtx, cursor.QueryRequest{SQL: manyRowsStatement})
	if err != nil {
		t.Fatal(err)
	}
	thaw := proxy.freeze()
	defer thaw()
	cancelStatement()
	_ = c.Close()
	if release() {
		t.Fatal("the stop must not be confirmed when the server did not answer")
	}
}

// A stop that the server answers late must not cost a transaction whose owner
// asked to keep it.
func TestGentleCancelKeepsTheConnectionWhenTheServerDoesNotAnswer(t *testing.T) {
	d, proxy := newProxiedDriver(t)
	bg := context.Background()
	transactionID := beginWithProbe(t, d)

	until, abandon := context.WithCancel(bg)
	defer abandon()
	ctx, cancelStatement := context.WithCancelCause(bg)
	stmtCtx, release := d.StatementContext(ctx)
	c, err := d.StartQuery(stmtCtx, cursor.QueryRequest{SQL: manyRowsStatement})
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(cancelAnswerTimeout+2*time.Second, proxy.freeze())
	cancelStatement(cancel.Gently(until, errors.New("stop")))
	_ = c.Close()
	if !release() {
		t.Fatal("the server answered in the end, so the stop must be confirmed")
	}
	requireSameTransaction(t, d, transactionID)

	// Once the owner gives the transaction up, the time limit applies again.
	ctx, cancelStatement = context.WithCancelCause(bg)
	stmtCtx, release = d.StatementContext(ctx)
	c, err = d.StartQuery(stmtCtx, cursor.QueryRequest{SQL: manyRowsStatement})
	if err != nil {
		t.Fatal(err)
	}
	thaw := proxy.freeze()
	defer thaw()
	cancelStatement(cancel.Gently(until, errors.New("stop")))
	time.AfterFunc(100*time.Millisecond, abandon)
	_ = c.Close()
	if release() {
		t.Fatal("the stop must not be confirmed when the server did not answer")
	}
}

func TestQueryKeepsAWriteWhoseRowsWereNotAllRead(t *testing.T) {
	d := newConnectedDriver(t)
	d.scanOptions = cursor.ScanOptions{MaxRows: 1}
	mustExec(t, d, "CREATE TABLE dbo.cancel_output (id INT IDENTITY(1,1), pad VARCHAR(8000))")
	t.Cleanup(func() { mustExec(t, d, "DROP TABLE dbo.cancel_output") })
	const insert = "INSERT INTO dbo.cancel_output(pad) OUTPUT inserted.pad SELECT TOP (5000) REPLICATE('x', 5000) FROM sys.all_objects a, sys.all_objects b"
	rs, err := d.Query(context.Background(), insert)
	if err != nil || !rs.Truncated {
		t.Fatalf("Query() = %+v, %v, want a truncated result", rs, err)
	}
	if got := scalar(t, d, "SELECT COUNT_BIG(*) FROM dbo.cancel_output"); got != 5000 {
		t.Fatalf("rows = %d, want 5000", got)
	}
}

func TestOnlyReads(t *testing.T) {
	for sql, want := range map[string]bool{
		"SELECT 1":           true,
		"SELECT 1; SELECT 2": true,
		"WITH a AS (SELECT 1 AS n) SELECT n FROM a": true,
		"SELECT 1; SELECT id INTO copy FROM t":      false,
		"SELECT 1; UPDATE t SET a = 1":              false,
		"DELETE FROM t OUTPUT deleted.id":           false,
		"EXEC report":                               false,
		"SELECT FROM WHERE":                         false,
		"":                                          false,
	} {
		if got := (&Driver{}).onlyReads(sql); got != want {
			t.Errorf("onlyReads(%q) = %v, want %v", sql, got, want)
		}
	}
}
