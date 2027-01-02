package oracle

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	go_ora "github.com/sijms/go-ora/v2"
	"github.com/sijms/go-ora/v2/configurations"
	"github.com/sijms/go-ora/v2/network"

	"github.com/sqlwarden/internal/engine/cancel"
)

var _ cancel.WaitingStatementCancelRisk = (*oracleDriver)(nil)

// CanMissWaitingStatement implements [cancel.WaitingStatementCancelRisk].
func (*oracleDriver) CanMissWaitingStatement() {}

const (
	// breakInterval is the pause before a break is repeated for a statement that
	// has not stopped, such as a PL/SQL block that handles the error and goes on.
	breakInterval = 250 * time.Millisecond
	// answerTimeout bounds how long a cancelled statement, and then the check
	// after it, may keep a connection whose server does not answer. Past it the
	// connection is closed, and any transaction on it is lost.
	answerTimeout = 5 * time.Second
	// dialTimeout is go-ora's own limit, which a custom dialer replaces.
	dialTimeout = 60 * time.Second
	// oraUserCanceled is the error of a call that a break stopped.
	oraUserCanceled = 1013
)

type (
	pinnedConnKey struct{}
	stopBreaksKey struct{}
	dialedKey     struct{}
)

// dialed receives the network connection that go-ora opens during a connect.
type dialed struct{ wire *wire }

// wireDialer gives go-ora every network connection as a wire.
type wireDialer struct{ configurations.DialerContext }

// DialContext implements [configurations.DialerContext].
func (d wireDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	opened, err := d.DialerContext.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	w := &wire{Conn: opened}
	if target, ok := ctx.Value(dialedKey{}).(*dialed); ok {
		target.wire = w
	}
	return w, nil
}

// wire is the network connection below a go-ora connection. It knows when the
// driver waits for the server, which is the only time when a break may be sent:
// go-ora reads the flag that BreakConnection sets without a lock, and the mutex
// orders the two.
type wire struct {
	net.Conn
	mu      sync.Mutex
	waiting bool // the driver is inside Read; guarded by mu
	// session sends the breaks. It is nil when go-ora no longer has it where
	// sessionOf looks.
	session *network.Session
	// unsettled reports that a break was sent and the server may not have
	// consumed it yet. Guarded by mu while breaks can be sent.
	unsettled bool
	// lost is set before wire closes a connection whose state is unknown.
	lost atomic.Bool
}

// Read implements [net.Conn].
func (w *wire) Read(p []byte) (int, error) {
	w.setWaiting(true)
	defer w.setWaiting(false)
	return w.Conn.Read(p)
}

func (w *wire) setWaiting(waiting bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.waiting = waiting
}

// SetReadDeadline implements [net.Conn]. go-ora clears the deadline before every
// read. An SSH tunnel has no deadlines and would refuse that.
func (w *wire) SetReadDeadline(t time.Time) error {
	if err := w.Conn.SetReadDeadline(t); !t.IsZero() {
		return err
	}
	return nil
}

// SetWriteDeadline implements [net.Conn] like SetReadDeadline.
func (w *wire) SetWriteDeadline(t time.Time) error {
	if err := w.Conn.SetWriteDeadline(t); !t.IsZero() {
		return err
	}
	return nil
}

// sendBreak asks the server to stop the running call. It does nothing while the
// driver is not waiting for the server.
func (w *wire) sendBreak() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.waiting || w.session == nil {
		return nil
	}
	w.unsettled = true
	if err := w.session.BreakConnection(); err != nil {
		w.giveUp()
		return err
	}
	return nil
}

// giveUp closes the connection. go-ora does not mark it as bad after a failed
// read, so conn.IsValid keeps it out of the pool.
func (w *wire) giveUp() {
	w.lost.Store(true)
	_ = w.Conn.Close()
}

// closeUnanswered gives the connection up when answered is not called within
// timeout after ctx is done. After a cancel.Gently cause the time starts when
// the connection may be lost.
func (w *wire) closeUnanswered(ctx context.Context, timeout time.Duration) (answered func()) {
	released := make(chan struct{})
	finished := make(chan struct{})
	unwatch := context.AfterFunc(ctx, func() {
		defer close(finished)
		if until, gentle := cancel.Gentle(ctx); gentle {
			select {
			case <-until:
			case <-released:
				return
			}
		}
		select {
		case <-released:
		case <-time.After(timeout):
			w.giveUp()
		}
	})
	return func() {
		close(released)
		if !unwatch() {
			<-finished
		}
	}
}

// watch sends breaks from when ctx is done until stop is called.
func (w *wire) watch(ctx context.Context) (stop func()) {
	timeout := answerTimeout
	if w.session == nil {
		timeout = 0 // no break can be sent, so there is no answer to wait for
	}
	answered := w.closeUnanswered(ctx, timeout)
	unwatch := cancel.Watch(ctx, breakInterval, w.sendBreak)
	return func() {
		unwatch()
		answered()
	}
}

// settle returns when the server has consumed every break that was sent, so that
// none can hit the next statement on conn. A break that arrives after its
// statement stops the next call instead, which is the query here. The query
// returns its argument, because an answer that belongs to an earlier call means
// that go-ora lost its place in the stream. Must be called when no more breaks
// are sent.
func (w *wire) settle(ctx context.Context, conn *sql.Conn) {
	if !w.unsettled {
		return
	}
	w.unsettled = false
	defer w.closeUnanswered(ctx, answerTimeout)()
	for sent := 1; !w.lost.Load(); sent++ {
		var got int
		err := conn.QueryRowContext(context.WithoutCancel(ctx), "SELECT :1 FROM DUAL", sent).Scan(&got)
		if err == nil && got == sent {
			return
		}
		if !hasOracleCode(err, oraUserCanceled) {
			w.giveUp()
		}
	}
}

// conn is a go-ora connection whose calls can be interrupted.
type conn struct {
	*go_ora.Connection
	wire *wire
}

// IsValid implements [driver.Validator].
func (c *conn) IsValid() bool { return !c.wire.lost.Load() }

// guard protects a call that did not come through StatementContext, such as a
// catalog query for the editor. go-ora must not see its context, because it would
// send breaks that nothing orders or settles. A break costs the connection here.
func (c *conn) guard(ctx context.Context) (context.Context, func()) {
	if ctx.Done() == nil {
		return ctx, func() {}
	}
	stop := c.wire.watch(ctx)
	return context.WithoutCancel(ctx), func() {
		stop()
		if c.wire.unsettled {
			c.wire.giveUp()
		}
	}
}

// QueryContext implements [driver.QueryerContext].
func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	ctx, release := c.guard(ctx)
	defer release()
	return c.Connection.QueryContext(ctx, query, args)
}

// ExecContext implements [driver.ExecerContext].
func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	ctx, release := c.guard(ctx)
	defer release()
	return c.Connection.ExecContext(ctx, query, args)
}

// Ping implements [driver.Pinger].
func (c *conn) Ping(ctx context.Context) error {
	ctx, release := c.guard(ctx)
	defer release()
	return c.Connection.Ping(ctx)
}

// newConn returns opened with the network connection it was dialed on. Another
// driver's connection is returned as it is.
func newConn(opened driver.Conn, w *wire) driver.Conn {
	inner, ok := opened.(*go_ora.Connection)
	if !ok || w == nil {
		return opened
	}
	w.session = sessionOf(inner)
	return &conn{Connection: inner, wire: w}
}

// sessionOf returns the protocol session of c, or nil when it cannot be read.
// go-ora sends a break only for a context that ends before the first rows, and
// exports no other way to reach BreakConnection.
func sessionOf(c *go_ora.Connection) *network.Session {
	field := reflect.ValueOf(c).Elem().FieldByName("session")
	if !field.IsValid() || field.Type() != reflect.TypeFor[*network.Session]() {
		return nil
	}
	return (*network.Session)(field.UnsafePointer())
}

func wireOf(c *sql.Conn) (*wire, error) {
	var w *wire
	err := c.Raw(func(driverConn any) error {
		opened, ok := driverConn.(*conn)
		if !ok {
			return fmt.Errorf("oracle: unexpected connection type %T", driverConn)
		}
		w = opened.wire
		return nil
	})
	return w, err
}

// StatementContext makes a cancellation stop the running call with go-ora's own
// break, which the server answers with ORA-01013. The connection and its
// transaction are kept. The statement runs on a context detached from ctx,
// because go-ora's reaction to a done context ends with the first rows and races
// with its own reads.
//
// The server notices a break only while it works. A statement that waits, such
// as for a row lock, notices it when the wait ends. After answerTimeout the
// connection is closed, and the stop is not confirmed. A cancel.Gently cause
// postpones that.
//
// Outside a transaction the statement is pinned to one pooled connection,
// carried by the returned context.
func (d *oracleDriver) StatementContext(ctx context.Context) (context.Context, func() bool) {
	if d.nativeOnly {
		// ExecuteNative owns cancellation and never needs to recover the connection.
		return ctx, func() bool { return false }
	}
	if ctx.Done() == nil || ctx.Err() != nil { // the latter cannot start
		return cancel.Passthrough(ctx)
	}
	unconfirmed := func() bool { return false }
	c, outsideTx := d.txConn, d.currentTx == nil
	if outsideTx {
		c = d.pinned
	}
	borrow := c == nil
	if borrow {
		var err error
		if c, err = d.db.Conn(ctx); ctx.Err() != nil && err != nil {
			return cancel.Passthrough(ctx) // the statement cannot start
		} else if err != nil {
			return ctx, unconfirmed
		}
	}
	unpin := func() {
		if borrow {
			_ = c.Close()
		}
	}
	w, err := wireOf(c)
	if err != nil {
		unpin()
		return ctx, unconfirmed
	}
	stmtCtx, stopBreaks := breakOnDone(ctx, w, c)
	if outsideTx {
		stmtCtx = context.WithValue(stmtCtx, pinnedConnKey{}, c)
	}
	return stmtCtx, func() bool {
		stopBreaks()
		unpin()
		return !w.lost.Load()
	}
}

// breakOnDone sends breaks when ctx is done, until stopBreaks is called. That
// returns when a later statement on c is safe, or the connection is lost. The
// returned context carries it for work that must follow on the same connection.
func breakOnDone(ctx context.Context, w *wire, c *sql.Conn) (stmtCtx context.Context, stopBreaks func()) {
	stopWatching := w.watch(ctx)
	stopBreaks = sync.OnceFunc(func() {
		stopWatching()
		w.settle(ctx, c)
	})
	return context.WithValue(context.WithoutCancel(ctx), stopBreaksKey{}, stopBreaks), stopBreaks
}

// stopBreaks ends the breaks of the statement that runs under ctx, so that they
// cannot hit the end of its transaction.
func stopBreaks(ctx context.Context) {
	if stop, ok := ctx.Value(stopBreaksKey{}).(func()); ok {
		stop()
	}
}

// hasOracleCode reports whether the server refused a call with one of codes.
func hasOracleCode(err error, codes ...int) bool {
	var refused *network.OracleError
	return errors.As(err, &refused) && slices.Contains(codes, refused.ErrCode)
}
