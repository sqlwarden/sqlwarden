package postgres

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/cancel"
	enginecursor "github.com/sqlwarden/internal/engine/cursor"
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
	if _, err := d.Execute(bg, "CREATE TEMP TABLE cancel_probe (id int)"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(bg, "INSERT INTO cancel_probe VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if err := d.Savepoint(bg, "before_sleep"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(bg, 200*time.Millisecond)
	stmtCtx, release := d.StatementContext(ctx)
	_, err := d.Query(stmtCtx, "SELECT pg_sleep(60)")
	stopped := release()
	cancel()
	if !stopped {
		t.Fatal("the server answered, so the stop must be confirmed")
	}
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

func TestStatementCancelStopsServerStatement(t *testing.T) {
	d := newConnectedDriver(t)
	bg := context.Background()
	const sleep = "SELECT pg_sleep(61)"

	ctx, cancel := context.WithTimeout(bg, 200*time.Millisecond)
	_, err := d.Query(ctx, sleep)
	cancel()
	if err == nil {
		t.Fatal("cancelled pg_sleep returned no error")
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		rs, err := d.Query(bg, "SELECT pid FROM pg_stat_activity WHERE query = $1 AND state = 'active'", sleep)
		if err != nil {
			t.Fatalf("pg_stat_activity: %v", err)
		}
		if len(rs.Rows) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("cancelled statement is still running on the server")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestStatementCancelIsUnconfirmedWhenServerDoesNotAnswer(t *testing.T) {
	config, err := buildPgxConfig(engine.ConnectionConfig{DSN: testDSN, Driver: "postgres"})
	if err != nil {
		t.Fatal(err)
	}
	config.BuildContextWatcherHandler = func(conn *pgconn.PgConn) ctxwatch.Handler {
		return &statementCancelHandler{conn: conn, send: func(context.Context) error { return errors.New("lost") }}
	}
	d := &Driver{db: stdlib.OpenDB(*config), config: config, pools: &databasePools{}}
	t.Cleanup(func() { _ = d.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	stmtCtx, release := d.StatementContext(ctx)
	if _, err := d.Query(stmtCtx, "SELECT pg_sleep(20)"); err == nil {
		t.Fatal("statement returned no error after its deadline")
	}
	if release() {
		t.Fatal("the stop must not be confirmed when the server did not answer")
	}
}

func TestSendCancelRequestWritesProtocolMessage(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer assert.Close(t, listener)

	received := make(chan []byte, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			received <- nil
			return
		}
		defer func() { _ = conn.Close() }()
		buf := make([]byte, 16)
		if _, err := io.ReadFull(conn, buf); err != nil {
			received <- nil
			return
		}
		received <- buf
	}()

	addr := listener.Addr().(*net.TCPAddr)
	var dialed string
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		dialed = address
		var d net.Dialer
		return d.DialContext(ctx, network, address)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key := []byte{1, 2, 3, 4}
	if err := sendCancelRequest(ctx, dial, "127.0.0.1", uint16(addr.Port), 4242, key); err != nil {
		t.Fatal(err)
	}
	if dialed != addr.String() {
		t.Fatalf("dialed %q, want the configured address %q", dialed, addr.String())
	}

	buf := <-received
	if buf == nil {
		t.Fatal("listener did not receive a cancel request")
	}
	if got := binary.BigEndian.Uint32(buf[0:4]); got != 16 {
		t.Fatalf("length = %d, want 16", got)
	}
	if got := binary.BigEndian.Uint32(buf[4:8]); got != cancelRequestCode {
		t.Fatalf("request code = %d, want %d", got, cancelRequestCode)
	}
	if got := binary.BigEndian.Uint32(buf[8:12]); got != 4242 {
		t.Fatalf("pid = %d, want 4242", got)
	}
	if !bytes.Equal(buf[12:], key) {
		t.Fatalf("secret key = %v, want %v", buf[12:], key)
	}
}

// A stop that the server never hears about must not cost a transaction whose
// owner asked to keep it: the statement then runs to its end.
func TestGentleCancelKeepsTheConnectionWhenTheServerDoesNotAnswer(t *testing.T) {
	config, err := buildPgxConfig(engine.ConnectionConfig{DSN: testDSN, Driver: "postgres"})
	if err != nil {
		t.Fatal(err)
	}
	config.BuildContextWatcherHandler = func(conn *pgconn.PgConn) ctxwatch.Handler {
		return &statementCancelHandler{conn: conn, send: func(context.Context) error { return errors.New("lost") }}
	}
	d := &Driver{db: stdlib.OpenDB(*config), config: config, pools: &databasePools{}}
	t.Cleanup(func() { _ = d.Close() })
	bg := context.Background()
	if err := d.BeginTx(bg); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(bg, "CREATE TEMP TABLE gentle_probe AS SELECT 1 AS id"); err != nil {
		t.Fatal(err)
	}

	until, abandon := context.WithCancel(bg)
	defer abandon()
	ctx, cancelStatement := context.WithCancelCause(bg)
	stmtCtx, release := d.StatementContext(ctx)
	cursor, err := d.StartQuery(stmtCtx, enginecursor.QueryRequest{
		// Longer than the deadline that a plain cancel gives the connection.
		SQL: "SELECT i, repeat('x', 10000), CASE WHEN i = 3 THEN pg_sleep(7) END FROM generate_series(1, 3) AS i",
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelStatement(cancel.Gently(until, errors.New("stop")))
	_ = cursor.Close()
	if !release() {
		t.Fatal("the statement ended, so nothing can still run")
	}
	rs, err := d.Query(bg, "SELECT id FROM gentle_probe")
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("rows in the transaction = %+v, %v, want it kept", rs, err)
	}
	if err := d.Commit(bg); err != nil {
		t.Fatal(err)
	}

	// Once the owner gives the transaction up, the deadline applies again.
	ctx, cancelStatement = context.WithCancelCause(bg)
	stmtCtx, release = d.StatementContext(ctx)
	abandon()
	cancelStatement(cancel.Gently(until, errors.New("stop")))
	if _, err := d.Query(stmtCtx, "SELECT pg_sleep(20)"); err == nil {
		t.Fatal("statement returned no error")
	}
	release()
}
