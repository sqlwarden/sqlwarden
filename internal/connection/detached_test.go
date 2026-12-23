package connection

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/engine/result"
)

// stubbornDriver ignores the context of a query until release is closed, and
// then panics.
type stubbornDriver struct {
	mockDriver
	started chan struct{}
	release chan struct{}
}

func (d *stubbornDriver) Query(context.Context, string, ...any) (*result.ResultSet, error) {
	close(d.started)
	<-d.release
	panic("driver bug")
}

// Nobody waits for an abandoned call any more, so its panic must neither end the
// process nor go unnoticed.
func TestPanicOfAnAbandonedCallIsReported(t *testing.T) {
	m := New(time.Hour)
	defer m.Close()
	failures := make(chan error, 1)
	m.SetOnCloseFailure(func(_, _ string, err error) { failures <- err })
	d := &stubbornDriver{started: make(chan struct{}), release: make(chan struct{})}
	sess, _, err := m.GetOrCreate("alice", "conn", openerOf(d, nil))
	if err != nil {
		t.Fatal(err)
	}
	queried := make(chan error, 1)
	go func() {
		_, err := Detached(context.Background(), sess, func(ctx context.Context) (*result.ResultSet, error) {
			return sess.Query(ctx, "SELECT 1")
		})
		queried <- err
	}()
	<-d.started
	m.RemoveInBackground(sess.ID)
	if err := <-queried; !errors.Is(err, ErrStopUnconfirmed) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Detached() = %v, want an unconfirmed stop", err)
	}
	if d.mockDriver.closed {
		t.Fatal("the driver was closed while it was busy")
	}
	close(d.release)
	select {
	case err := <-failures:
		if !strings.Contains(err.Error(), "driver bug") {
			t.Fatalf("reported %v, want the panic of the driver", err)
		}
	case <-time.After(patience):
		t.Fatal("the panic was not reported")
	}
}
