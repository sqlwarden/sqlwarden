package oracle

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	go_ora "github.com/sijms/go-ora/v2"
	"github.com/sijms/go-ora/v2/network"

	"github.com/sqlwarden/internal/engine/cancel"
)

// When this fails after an upgrade of go-ora, no cancel stops a statement any
// more: sessionOf must find the session at its new place.
func TestSessionOfMatchesGoOra(t *testing.T) {
	field, ok := reflect.TypeFor[go_ora.Connection]().FieldByName("session")
	if !ok || field.Type != reflect.TypeFor[*network.Session]() {
		t.Fatalf("go_ora.Connection.session = %v, want a *network.Session", field.Type)
	}
}

// settleTarget answers the query of settle.
type settleTarget struct {
	driver.Conn
	answer func(sent int64) (int64, error)
	asked  int
}

func (c *settleTarget) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c *settleTarget) Driver() driver.Driver                        { return nil }
func (c *settleTarget) Close() error                                 { return nil }

func (c *settleTarget) QueryContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Rows, error) {
	c.asked++
	got, err := c.answer(args[0].Value.(int64))
	if err != nil {
		return nil, err
	}
	return &settleRows{value: got}, nil
}

type settleRows struct {
	value int64
	read  bool
}

func (r *settleRows) Columns() []string { return []string{"n"} }
func (r *settleRows) Close() error      { return nil }

func (r *settleRows) Next(dest []driver.Value) error {
	if r.read {
		return io.EOF
	}
	r.read = true
	dest[0] = r.value
	return nil
}

func TestSettle(t *testing.T) {
	canceled := network.NewOracleError(oraUserCanceled)
	near, far := net.Pipe()
	defer func() { _ = far.Close() }()
	for name, tt := range map[string]struct {
		answer func(sent int64) (int64, error)
		asked  int
		lost   bool
	}{
		"no late break": {func(sent int64) (int64, error) { return sent, nil }, 1, false},
		"two late breaks": {func(sent int64) (int64, error) {
			if sent < 3 {
				return 0, canceled
			}
			return sent, nil
		}, 3, false},
		"the answer to another call": {func(sent int64) (int64, error) { return sent - 1, nil }, 1, true},
		"another error":              {func(int64) (int64, error) { return 0, errors.New("broken stream") }, 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			target := &settleTarget{answer: tt.answer}
			w := &wire{Conn: near, session: &network.Session{}, unsettled: true}
			settleOn(t, w, target)
			if target.asked != tt.asked || w.lost.Load() != tt.lost {
				t.Fatalf("asked %d times, lost = %v, want %d and %v", target.asked, w.lost.Load(), tt.asked, tt.lost)
			}
			settleOn(t, w, target)
			if target.asked != tt.asked {
				t.Fatal("a connection without a new break was checked again")
			}
		})
	}
}

func settleOn(t *testing.T, w *wire, target *settleTarget) {
	t.Helper()
	db := sql.OpenDB(target)
	defer func() { _ = db.Close() }()
	c, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	ctx, cancelStatement := context.WithCancel(context.Background())
	cancelStatement()
	w.settle(ctx, c)
}

// A server that does not answer must not hold up a user, and must not cost a
// transaction whose owner asked to keep it.
func TestSettleOnASilentServer(t *testing.T) {
	for name, gentle := range map[string]bool{"cancel by the user": false, "gentle stop": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				near, far := net.Pipe()
				defer func() { _ = far.Close() }()
				w := &wire{Conn: near, session: &network.Session{}, unsettled: true}
				target := &settleTarget{answer: func(int64) (int64, error) {
					_, err := w.Read(make([]byte, 1))
					return 0, err
				}}
				db := sql.OpenDB(target)
				defer func() { _ = db.Close() }()
				c, err := db.Conn(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancelStatement := context.WithCancelCause(t.Context())
				want := answerTimeout
				var cause error
				if gentle {
					until, abandon := context.WithTimeout(t.Context(), time.Hour)
					defer abandon()
					cause = cancel.Gently(until, errors.New("stop"))
					want += time.Hour
				}
				cancelStatement(cause)
				start := time.Now()
				w.settle(ctx, c)
				if took := time.Since(start); took != want || !w.lost.Load() {
					t.Fatalf("settle returned after %s, lost = %v, want %s and a lost connection", took, w.lost.Load(), want)
				}
			})
		})
	}
}

// deadlineless is a connection of an SSH tunnel.
type deadlineless struct{ net.Conn }

var errNoDeadline = errors.New("deadline not supported")

func (deadlineless) SetReadDeadline(time.Time) error  { return errNoDeadline }
func (deadlineless) SetWriteDeadline(time.Time) error { return errNoDeadline }

func TestWireDeadlines(t *testing.T) {
	w := &wire{Conn: deadlineless{}}
	for name, set := range map[string]func(time.Time) error{"read": w.SetReadDeadline, "write": w.SetWriteDeadline} {
		if err := set(time.Time{}); err != nil {
			t.Errorf("clearing the %s deadline = %v", name, err)
		}
		if err := set(time.Now()); !errors.Is(err, errNoDeadline) {
			t.Errorf("setting a %s deadline = %v, want the refusal", name, err)
		}
	}
}
