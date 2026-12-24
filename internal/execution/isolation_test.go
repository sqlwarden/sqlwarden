package execution

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
)

// gatedProvider returns credentials only after it was released.
type gatedProvider struct {
	fakeProvider
	entered chan struct{}
	release chan struct{}
}

func (p *gatedProvider) Resolve(ctx context.Context, ref credentials.ConnectionRef) (credentials.Credentials, error) {
	close(p.entered)
	<-p.release
	return p.fakeProvider.Resolve(ctx, ref)
}

// The settings that an open has already read can be from before a connection
// update, whose revocation finds no session yet.
func TestRevocationStopsAnOpenThatIsReadingItsCredentials(t *testing.T) {
	ctx := context.Background()
	for name, revoke := range map[string]func(r *LocalRuntime) (int, error){
		"connection":        func(r *LocalRuntime) (int, error) { return r.RevokeConnection(ctx, "c1") },
		"workspace account": func(r *LocalRuntime) (int, error) { return r.RevokeWorkspaceAccount(ctx, "w1", "a1") },
		"org account":       func(r *LocalRuntime) (int, error) { return r.RevokeOrgAccount(ctx, "o1", "a1") },
		"grant":             func(r *LocalRuntime) (int, error) { return r.RevokeGrant(ctx, "g") },
	} {
		for _, ephemeral := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				p := &gatedProvider{entered: make(chan struct{}), release: make(chan struct{})}
				p.creds = credentials.Credentials{Driver: "sqlite", DSN: ":memory:"}
				r := NewLocal(LocalConfig{Credentials: p, Policy: allowAll(), IdleTimeout: time.Hour})
				defer r.Shutdown()
				opened := make(chan error, 1)
				scope := baseScope
				if name == "grant" {
					scope.GrantID = "g"
				}
				go func() {
					_, err := r.Open(ctx, OpenRequest{Scope: scope, Ephemeral: ephemeral})
					opened <- err
				}()
				<-p.entered
				if _, err := revoke(r); err != nil {
					t.Fatal(err)
				}
				close(p.release)
				err := <-opened
				var failure *Failure
				if !errors.Is(err, ErrOpenRevoked) || !errors.As(err, &failure) || failure.Code != FailureSessionNotFound {
					t.Fatalf("Open = %v, want ErrOpenRevoked as session_not_found", err)
				}
				if n, _ := r.CountForConnection(ctx, "c1"); n != 0 {
					t.Fatalf("CountForConnection = %d after the revocation", n)
				}
			})
		}
	}
}

// Tom connects to a database that does not answer. Ana goes on working.
func TestASlowConnectDoesNotStopOtherUsers(t *testing.T) {
	ctx := context.Background()
	r, _ := newTestRuntime(t, allowAll())
	ana := mustOpen(t, r, baseScope)

	started, release := make(chan struct{}), make(chan struct{})
	tom := make(chan error, 1)
	go func() {
		_, _, err := r.manager.GetOrCreate("tom", "slow", func() (engine.Driver, func(), error) {
			close(started)
			<-release
			return nil, nil, errors.New("no answer")
		})
		tom <- err
	}()
	<-started

	res, err := r.Query(ctx, baseScope, QueryRequest{SessionID: ana.ID, SQL: "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 50) SELECT i FROM n", UseCursor: true, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Fetch(ctx, baseScope, FetchRequest{SessionID: ana.ID, CursorID: res.CursorID, PageSize: 10}); err != nil {
		t.Fatal(err)
	}
	mustOpen(t, r, scopeOf("o1", "w1", "a1", "c2"))
	if err := r.Close(ctx, baseScope, ana.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-tom:
		t.Fatalf("the slow connect ended early: %v", err)
	default:
	}
	close(release)
	if err := <-tom; err == nil {
		t.Fatal("the slow connect succeeded")
	}
}

type slowCloseDriver struct {
	capturingDriver
	release chan struct{}
}

func (d *slowCloseDriver) Close() error {
	<-d.release
	return nil
}

func TestRevocationReportsSessionsThatHaveNotEnded(t *testing.T) {
	manager := connection.New(time.Hour)
	defer manager.Close()
	r := NewLocal(LocalConfig{Policy: allowAll(), Manager: manager})
	defer r.Shutdown()
	driver := &slowCloseDriver{capturingDriver{cfg: &atomic.Pointer[engine.ConnectionConfig]{}}, make(chan struct{})}
	meta := connection.SessionMetadata{OrgID: "o1", WorkspaceID: "w1", Driver: "mock"}
	if _, _, err := manager.GetOrCreateWithMetadata("a1", "c1", meta, func() (engine.Driver, func(), error) { return driver, nil, nil }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if n, err := r.RevokeConnection(ctx, "c1"); n != 1 || !errors.Is(err, ErrStillClosing) {
		t.Fatalf("RevokeConnection = %d, %v, want 1 and ErrStillClosing", n, err)
	}
	close(driver.release)
	if n, err := r.RevokeConnection(context.Background(), "c1"); n != 0 || err != nil {
		t.Fatalf("RevokeConnection = %d, %v after the session ended", n, err)
	}
}

func TestMapErrorForAClosedSession(t *testing.T) {
	for op, want := range map[operation]FailureCode{
		opQuery: FailureSessionNotFound, opExecute: FailureSessionNotFound, opDDL: FailureSessionNotFound,
		opCommit: FailureTransactionLost, opTransaction: FailureTransactionLost,
	} {
		var failure *Failure
		if err := mapError(connection.ErrSessionClosed, op); !errors.As(err, &failure) || failure.Code != want {
			t.Errorf("mapError(ErrSessionClosed, %d) = %v, want %s", op, err, want)
		}
	}
}
