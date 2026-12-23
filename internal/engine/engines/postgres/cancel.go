package postgres

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/sqlwarden/internal/engine/cancel"
)

var _ cancel.StatementCanceler = (*Driver)(nil)

const (
	// cancelDeadlineDelay bounds how long a cancelled statement may keep the
	// connection after the cancel request was sent. Past it the socket
	// deadline fires and the connection (and any transaction on it) is lost,
	// which is pgx's default behavior applied immediately.
	cancelDeadlineDelay = 5 * time.Second
	// cancelSettleDelay keeps the connection from being reused until the
	// server has had time to deliver the cancel to the backend; otherwise a
	// late cancel can hit the next statement on the same connection.
	cancelSettleDelay = 100 * time.Millisecond
	// cancelRetryInterval is the pause before a cancel request is repeated when
	// the connection must be kept.
	cancelRetryInterval = time.Second
	cancelRequestCode   = 80877102
)

type cancelOutcomeKey struct{}

// cancelOutcome records whether a cancelled statement lost its connection
// before the server answered.
type cancelOutcome struct {
	unanswered atomic.Bool
}

// StatementContext relies on statementCancelHandler, which every connection
// this driver opens installs: a done context sends a PostgreSQL cancel request
// that aborts only the running statement (SQLSTATE 57014) and keeps the
// backend and its transaction. The returned context carries the outcome of the
// cancel back, because database/sql replaces the server's error with the
// context's.
func (d *Driver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	if ctx.Done() == nil {
		return cancel.Passthrough(ctx)
	}
	outcome := &cancelOutcome{}
	return context.WithValue(ctx, cancelOutcomeKey{}, outcome), func() bool {
		return !outcome.unanswered.Load()
	}
}

// installStatementCancel replaces pgx's default context handling, which
// closes the connection when a context is cancelled, with a protocol cancel
// request.
func installStatementCancel(config *pgconn.Config, tunnelled bool) {
	host, port := config.Host, config.Port
	dial := config.DialFunc
	config.BuildContextWatcherHandler = func(conn *pgconn.PgConn) ctxwatch.Handler {
		h := &statementCancelHandler{conn: conn}
		if tunnelled {
			// A tunnelled net.Conn has no usable remote address, so pgx's own
			// CancelRequest cannot dial the server. Dial the configured
			// address through the tunnel instead.
			h.send = func(ctx context.Context) error {
				return sendCancelRequest(ctx, dial, host, port, conn.PID(), conn.SecretKey())
			}
		} else {
			h.send = conn.CancelRequest
		}
		return h
	}
}

// statementCancelHandler mirrors pgconn.CancelRequestContextWatcherHandler
// with a pluggable cancel transport.
type statementCancelHandler struct {
	conn *pgconn.PgConn
	send func(ctx context.Context) error

	finished chan struct{}
	unwatch  context.CancelFunc
	deadline time.Time
	outcome  *cancelOutcome
}

// HandleCancel implements [ctxwatch.Handler]. It sends the cancel request in
// the background and gives the connection a deadline in case the request is
// lost. After a cancel.Gently cause there is no deadline, and the request is
// repeated until the statement ends.
func (h *statementCancelHandler) HandleCancel(canceled context.Context) {
	h.outcome, _ = canceled.Value(cancelOutcomeKey{}).(*cancelOutcome)
	h.finished = make(chan struct{})
	unwatched, unwatch := context.WithCancel(context.Background())
	h.unwatch = unwatch
	h.deadline = time.Time{}

	if giveUp, gentle := cancel.Gentle(canceled); gentle {
		go h.repeatCancel(unwatched, giveUp)
		return
	}

	deadline := h.expire()

	go func() {
		defer close(h.finished)
		requestCtx, cancelRequest := context.WithDeadline(unwatched, deadline)
		defer cancelRequest()
		if err := h.send(requestCtx); err != nil {
			return
		}
		time.Sleep(cancelSettleDelay)
	}()
}

// expire gives the connection a deadline and returns it.
func (h *statementCancelHandler) expire() time.Time {
	h.deadline = time.Now().Add(cancelDeadlineDelay)
	_ = h.conn.Conn().SetDeadline(h.deadline)
	return h.deadline
}

// repeatCancel sends cancel requests until the statement ends or giveUp is
// closed. A request is not aborted when the statement ends meanwhile, because
// it could still reach the server and hit the next statement.
func (h *statementCancelHandler) repeatCancel(unwatched context.Context, giveUp <-chan struct{}) {
	defer close(h.finished)
	for {
		requestCtx, cancelRequest := context.WithTimeout(context.Background(), cancelDeadlineDelay)
		if err := h.send(requestCtx); err == nil {
			time.Sleep(cancelSettleDelay)
		}
		cancelRequest()
		select {
		case <-unwatched.Done():
			return
		case <-giveUp:
			h.expire()
			return
		case <-time.After(cancelRetryInterval):
		}
	}
}

// HandleUnwatchAfterCancel implements [ctxwatch.Handler]. It waits for the
// cancel request to finish before it clears the deadline, so the request cannot
// hit a later statement.
//
// pgx unwatches after the server's answer or after a failed read. A failed read
// closes the connection first, except for a timeout, which here only the
// deadline causes.
func (h *statementCancelHandler) HandleUnwatchAfterCancel() {
	answered := time.Now()
	h.unwatch()
	<-h.finished
	expired := !h.deadline.IsZero() && !answered.Before(h.deadline)
	if h.outcome != nil && (h.conn.IsClosed() || expired) {
		h.outcome.unanswered.Store(true)
	}
	_ = h.conn.Conn().SetDeadline(time.Time{})
}

func sendCancelRequest(ctx context.Context, dial pgconn.DialFunc, host string, port uint16, pid uint32, secretKey []byte) error {
	address := net.JoinHostPort(host, strconv.Itoa(int(port)))
	conn, err := dial(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("postgres: dial cancel request: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	buf := make([]byte, 12+len(secretKey))
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(buf)))
	binary.BigEndian.PutUint32(buf[4:8], cancelRequestCode)
	binary.BigEndian.PutUint32(buf[8:12], pid)
	copy(buf[12:], secretKey)
	if _, err := conn.Write(buf); err != nil {
		return fmt.Errorf("postgres: write cancel request: %w", err)
	}
	// The server closes the connection once it has accepted the request.
	_, _ = conn.Read(buf)
	return nil
}
