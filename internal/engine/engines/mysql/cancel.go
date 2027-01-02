package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/sqlwarden/internal/engine/cancel"
)

var _ cancel.StatementCanceler = (*Driver)(nil)

const (
	// killTimeout bounds both the connection-id lookup and the KILL QUERY
	// round trip, which run on contexts detached from the cancelled request.
	killTimeout = 5 * time.Second
	// killInterval is the pause before KILL QUERY is repeated for a statement
	// that has not stopped.
	killInterval = 500 * time.Millisecond
	idleGrace    = 5 * time.Second
	// maxCachedConnIDs bounds connIDs, which also holds connections the pool
	// has already dropped.
	maxCachedConnIDs = 32
)

// statementKill caches the server connection id of the open transaction so
// KILL QUERY can target it. It is reset whenever the transaction changes.
type statementKill struct {
	tx     *sql.Tx
	connID int64
}

// connIDs caches server connection ids by physical connection. Asking the
// server again before every statement would cost a round trip and reset what
// FOUND_ROWS() and SHOW WARNINGS report about the previous statement.
type connIDs struct {
	mu   sync.Mutex
	byID map[any]int64
}

func (c *connIDs) get(key any) (int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.byID[key]
	return id, ok
}

func (c *connIDs) put(key any, id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byID == nil || len(c.byID) >= maxCachedConnIDs {
		c.byID = make(map[any]int64)
	}
	c.byID[key] = id
}

type pinnedConnKey struct{}

// StatementContext makes a cancellation stop the running statement on the
// server. go-sql-driver/mysql reacts to a done context by closing the network
// connection, which loses an open transaction and leaves the statement running
// on the server. The statement therefore runs on a context detached from ctx,
// and a done ctx instead issues KILL QUERY for the statement's connection from
// another pooled connection. The server then fails the statement with error
// 1317 and keeps the connection. If the KILL cannot be sent or the server
// stays idle without an answer, the driver closes the connection and the
// stop is not confirmed. A cancel.Gently cause postpones that fallback.
//
// Outside a transaction the statement is pinned to one pooled connection,
// carried by the returned context, so that its server connection id is known.
func (d *Driver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	if ctx.Done() == nil {
		return cancel.Passthrough(ctx)
	}
	unconfirmed := func() bool { return false }
	if d.currentTx != nil {
		connID, err := d.transactionConnID(ctx)
		if err != nil {
			return ctx, unconfirmed
		}
		return d.killOnDone(ctx, connID)
	}

	if d.pinned != nil {
		id, err := d.pooledConnID(ctx, d.pinned)
		if err != nil {
			return ctx, unconfirmed
		}
		return d.killOnDone(context.WithValue(ctx, pinnedConnKey{}, d.pinned), id)
	}
	conn, err := d.db.Conn(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return cancel.Passthrough(ctx) // the statement cannot start
		}
		return ctx, unconfirmed
	}
	connID, err := d.pooledConnID(ctx, conn)
	if err != nil {
		_ = conn.Close()
		return ctx, unconfirmed
	}
	stmtCtx, release := d.killOnDone(context.WithValue(ctx, pinnedConnKey{}, conn), connID)
	return stmtCtx, func() bool {
		stopped := release()
		// A failed read-only rollback discards the pinned connection.
		return conn.Close() == nil && stopped
	}
}

func (d *Driver) killOnDone(ctx context.Context, connID int64) (context.Context, func() bool) {
	stmtCtx, cancelStmt := context.WithCancel(context.WithoutCancel(ctx))
	db := d.db
	var idleSince time.Time
	var killed bool
	release := cancel.Watch(ctx, killInterval, func() error {
		killCtx, cancelKill := context.WithTimeout(context.Background(), killTimeout)
		defer cancelKill()
		_, err := db.ExecContext(killCtx, fmt.Sprintf("KILL QUERY %d", connID))
		if mustKeepConnection(ctx) {
			return nil
		}
		if err == nil && killed {
			// KILL can beat the statement to the server. Count only observed
			// idle time, and check the server clock too in case a statement
			// started and ended between polls. TiDB can omit another node's id.
			var seconds int64
			query := fmt.Sprintf("SELECT TIME FROM information_schema.PROCESSLIST WHERE ID = %d AND COMMAND = 'Sleep'", connID)
			if db.QueryRowContext(killCtx, query).Scan(&seconds) != nil {
				idleSince = time.Time{}
			} else if idleSince.IsZero() {
				idleSince = time.Now()
			} else if time.Since(idleSince) >= idleGrace && seconds >= int64(idleGrace/time.Second) {
				err = context.DeadlineExceeded
			}
		}
		if err == nil {
			killed = true
			return nil
		}
		cancelStmt()
		return err
	})
	return stmtCtx, func() bool {
		stopped := release()
		cancelStmt()
		return stopped
	}
}

// mustKeepConnection reports whether a statement that could not be killed has to
// go on, because ending it would close its connection. See cancel.Gently.
func mustKeepConnection(ctx context.Context) bool {
	until, gentle := cancel.Gentle(ctx)
	if !gentle {
		return false
	}
	select {
	case <-until:
		return false
	default:
		return true
	}
}

func (d *Driver) transactionConnID(ctx context.Context) (int64, error) {
	if d.kill.tx == d.currentTx {
		return d.kill.connID, nil
	}
	id, err := queryConnID(ctx, d.currentTx)
	if err != nil {
		return 0, err
	}
	d.kill = statementKill{tx: d.currentTx, connID: id}
	return id, nil
}

func (d *Driver) pooledConnID(ctx context.Context, conn *sql.Conn) (int64, error) {
	var physical any
	if err := conn.Raw(func(driverConn any) error {
		physical = driverConn
		return nil
	}); err != nil {
		return 0, fmt.Errorf("mysql: physical connection: %w", err)
	}
	if id, ok := d.connIDs.get(physical); ok {
		return id, nil
	}
	id, err := queryConnID(ctx, conn)
	if err != nil {
		return 0, err
	}
	d.connIDs.put(physical, id)
	return id, nil
}

func queryConnID(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}) (int64, error) {
	lookupCtx, cancelLookup := context.WithTimeout(context.WithoutCancel(ctx), killTimeout)
	defer cancelLookup()
	var id int64
	if err := q.QueryRowContext(lookupCtx, "SELECT CONNECTION_ID()").Scan(&id); err != nil {
		return 0, fmt.Errorf("mysql: connection id: %w", err)
	}
	return id, nil
}
