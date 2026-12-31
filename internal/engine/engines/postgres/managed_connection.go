package postgres

import (
	"context"
	"crypto/tls"
	"errors"
	"net"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

var errManagedTransport = errors.New("postgres: managed session requires a dedicated direct TCP connection")

// PinManagedConnection reserves a direct TCP connection in the driver's private
// pool. The returned function may close only that transport, even during a Go
// transaction call that does not receive an operation context. The caller still
// owns the driver and must close it on success and on failure.
func PinManagedConnection(ctx context.Context, d *Driver) (func(), error) {
	if d.tunnelled || d.pinned != nil || d.InTransaction() {
		return nil, errManagedTransport
	}
	if err := pinDiscardableSession(ctx, d); err != nil {
		return nil, err
	}
	var socket net.Conn
	err := d.pinned.Raw(func(raw any) error {
		c, ok := raw.(*stdlib.Conn)
		if !ok || c.Conn().IsClosed() {
			return errManagedTransport
		}
		socket = c.Conn().PgConn().Conn()
		if secured, ok := socket.(*tls.Conn); ok {
			// Interrupt even a blocked TLS write without a TLS shutdown handshake.
			socket = secured.NetConn()
		}
		if _, ok := socket.(*net.TCPConn); !ok {
			return errManagedTransport
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return func() { _ = socket.Close() }, nil
}

// RunPreparedTransactionStatement submits exactly one statement through the
// extended protocol on the current Go transaction, without a pool retry.
// scan selects bounded rows instead of an affected-row count.
func RunPreparedTransactionStatement(ctx context.Context, d *Driver, sql string, scan bool, opts cursor.ScanOptions, args ...any) (*result.ResultSet, error) {
	if d.currentTx == nil {
		return nil, transaction.ErrNoOpenTransaction
	}
	stmt, err := d.currentTx.PrepareContext(ctx, sql)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stmt.Close() }()
	if scan {
		rows, err := stmt.QueryContext(ctx, args...)
		if err != nil {
			return nil, err
		}
		return cursor.ScanRows(rows, opts)
	}
	executed, err := stmt.ExecContext(ctx, args...)
	if err != nil {
		return nil, err
	}
	count, err := executed.RowsAffected()
	if err != nil {
		return &result.ResultSet{}, nil
	}
	return result.NewExecutionResult(count), nil
}
