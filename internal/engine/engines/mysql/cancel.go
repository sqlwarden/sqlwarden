package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/sqlwarden/internal/engine/cancel"
)

var _ cancel.StatementCanceler = (*Driver)(nil)

// killTimeout bounds both the connection-id lookup and the KILL QUERY
// round trip, which run on contexts detached from the cancelled request.
const killTimeout = 5 * time.Second

// statementKill caches the server connection id of the open transaction so
// KILL QUERY can target it. It is reset whenever the transaction changes.
type statementKill struct {
	tx     *sql.Tx
	connID int64
}

// StatementContext makes a cancellation inside a manual transaction abort only
// the running statement. go-sql-driver/mysql reacts to a done context by
// closing the network connection, which would lose the transaction, so the
// statement runs on a context detached from ctx and a done ctx instead issues
// KILL QUERY for the transaction's connection from another pooled connection.
// The server then fails the statement with error 1317 and keeps the
// transaction. If the KILL cannot be sent, the statement context is cancelled
// and the driver's default behavior applies.
//
// Outside a transaction the driver's default is already statement-scoped from
// the session's point of view: only the pooled physical connection the
// statement borrowed is discarded.
func (d *Driver) StatementContext(ctx context.Context) (context.Context, func()) {
	if d.currentTx == nil || ctx.Done() == nil {
		return cancel.Passthrough(ctx)
	}
	connID, err := d.transactionConnID(ctx)
	if err != nil {
		return cancel.Passthrough(ctx)
	}
	stmtCtx, cancelStmt := context.WithCancel(context.WithoutCancel(ctx))
	stop := make(chan struct{})
	done := make(chan struct{})
	db := d.db
	go func() {
		defer close(done)
		select {
		case <-stop:
			return
		case <-ctx.Done():
		}
		killCtx, cancelKill := context.WithTimeout(context.Background(), killTimeout)
		defer cancelKill()
		if _, err := db.ExecContext(killCtx, fmt.Sprintf("KILL QUERY %d", connID)); err != nil {
			cancelStmt()
		}
	}()
	return stmtCtx, func() {
		close(stop)
		<-done
		cancelStmt()
	}
}

func (d *Driver) transactionConnID(ctx context.Context) (int64, error) {
	if d.kill.tx == d.currentTx {
		return d.kill.connID, nil
	}
	lookupCtx, cancelLookup := context.WithTimeout(context.WithoutCancel(ctx), killTimeout)
	defer cancelLookup()
	var id int64
	if err := d.currentTx.QueryRowContext(lookupCtx, "SELECT CONNECTION_ID()").Scan(&id); err != nil {
		return 0, fmt.Errorf("mysql: connection id: %w", err)
	}
	d.kill = statementKill{tx: d.currentTx, connID: id}
	return id, nil
}
