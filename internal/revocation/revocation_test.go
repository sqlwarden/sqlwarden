package revocation_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/sqlwarden/internal/revocation"
)

type call struct{ kind, scope, account string }

type fakeRevoker struct {
	mu     sync.Mutex
	calls  []call
	result revocation.Status
	err    error
	ctxs   []context.Context
}

func (f *fakeRevoker) record(ctx context.Context, c call) (revocation.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
	f.ctxs = append(f.ctxs, ctx)
	return f.result, f.err
}

func (f *fakeRevoker) RevokeConnection(ctx context.Context, connectionID string) (revocation.Status, error) {
	return f.record(ctx, call{"connection", connectionID, ""})
}

func (f *fakeRevoker) RevokeWorkspaceAccount(ctx context.Context, workspaceID, accountID string) (revocation.Status, error) {
	return f.record(ctx, call{"workspace", workspaceID, accountID})
}

func (f *fakeRevoker) RevokeOrgAccount(ctx context.Context, orgID, accountID string) (revocation.Status, error) {
	return f.record(ctx, call{"org", orgID, accountID})
}

func (f *fakeRevoker) RevokeGrant(ctx context.Context, grantID string) (revocation.Status, error) {
	return f.record(ctx, call{"grant", grantID, ""})
}

func TestRevokeDispatchesEachTargetOnce(t *testing.T) {
	r := &fakeRevoker{result: revocation.Status{Revoked: 2}}
	status := revocation.Revoke(context.Background(), r, nil,
		revocation.Connection(7),
		revocation.WorkspaceAccount(3, 9),
		revocation.OrgAccount(1, 9),
		revocation.WorkspaceAccount(3, 9),
		revocation.Grant("g:1"),
		revocation.Grant("h"),
		revocation.Grant("g:1"),
	)
	want := []call{{"connection", "7", ""}, {"workspace", "3", "9"}, {"org", "1", "9"}, {"grant", "g:1", ""}, {"grant", "h", ""}}
	if len(r.calls) != len(want) {
		t.Fatalf("calls = %+v, want %+v", r.calls, want)
	}
	for _, c := range want {
		if !slices.Contains(r.calls, c) {
			t.Fatalf("calls = %+v, want %+v among them", r.calls, c)
		}
	}
	if status.Revoked != 10 || status.Pending {
		t.Fatalf("status = %+v, want 10 revoked and nothing pending", status)
	}
}

func TestRevokeReportsPendingFromRevoker(t *testing.T) {
	r := &fakeRevoker{result: revocation.Status{Pending: true}}
	status := revocation.Revoke(context.Background(), r, nil, revocation.Connection(1))
	if !status.Pending {
		t.Fatalf("status = %+v, want pending", status)
	}
}

func TestRevokeReportsPendingOnError(t *testing.T) {
	r := &fakeRevoker{err: errors.New("queue down")}
	status := revocation.Revoke(context.Background(), r, nil, revocation.OrgAccount(1, 2), revocation.OrgAccount(1, 3))
	if !status.Pending || status.Revoked != 0 {
		t.Fatalf("status = %+v, want pending with nothing revoked", status)
	}
	if len(r.calls) != 2 {
		t.Fatalf("calls = %d, want every target attempted after a failure", len(r.calls))
	}
}

func TestRevokeIgnoresCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := &fakeRevoker{}
	revocation.Revoke(ctx, r, nil, revocation.Connection(1))
	if len(r.ctxs) != 1 || r.ctxs[0].Err() != nil {
		t.Fatalf("revoker context was canceled; want it detached from the caller")
	}
}

func TestRevokeWithNilRevokerIsNoop(t *testing.T) {
	status := revocation.Revoke(context.Background(), nil, nil, revocation.Connection(1))
	if status != (revocation.Status{}) {
		t.Fatalf("status = %+v, want zero", status)
	}
}

func TestStatusMerge(t *testing.T) {
	got := revocation.Status{Revoked: 1}.Merge(revocation.Status{Revoked: 2, Pending: true})
	if got.Revoked != 3 || !got.Pending {
		t.Fatalf("merge = %+v", got)
	}
}

// blockingRevoker does not finish one connection until it is released.
type blockingRevoker struct {
	fakeRevoker
	slow    string
	release chan struct{}
	done    chan string
}

func (r *blockingRevoker) RevokeConnection(_ context.Context, connectionID string) (revocation.Status, error) {
	if connectionID == r.slow {
		<-r.release
	}
	r.done <- connectionID
	return revocation.Status{Revoked: 1}, nil
}

func TestRevokeDoesNotWaitForASlowTargetToStartTheOthers(t *testing.T) {
	r := &blockingRevoker{slow: "1", release: make(chan struct{}), done: make(chan string, 3)}
	result := make(chan revocation.Status, 1)
	go func() {
		result <- revocation.Revoke(context.Background(), r, nil, revocation.Connection(1), revocation.Connection(2), revocation.Connection(3))
	}()
	for range 2 {
		select {
		case id := <-r.done:
			if id == r.slow {
				t.Fatal("the slow target ended before it was released")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a target waited for the slow one")
		}
	}
	close(r.release)
	if status := <-result; status.Revoked != 3 || status.Pending {
		t.Fatalf("status = %+v, want 3 revoked", status)
	}
}
