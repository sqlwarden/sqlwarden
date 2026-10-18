package revocation_test

import (
	"context"
	"errors"
	"testing"

	"github.com/sqlwarden/internal/revocation"
)

type call struct{ kind, scope, account string }

type fakeRevoker struct {
	calls  []call
	result revocation.Status
	err    error
	ctxs   []context.Context
}

func (f *fakeRevoker) record(ctx context.Context, c call) (revocation.Status, error) {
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

func TestRevokeDispatchesEachTargetOnce(t *testing.T) {
	r := &fakeRevoker{result: revocation.Status{Revoked: 2}}
	status := revocation.Revoke(context.Background(), r, nil,
		revocation.Connection(7),
		revocation.WorkspaceAccount(3, 9),
		revocation.OrgAccount(1, 9),
		revocation.WorkspaceAccount(3, 9),
	)
	want := []call{{"connection", "7", ""}, {"workspace", "3", "9"}, {"org", "1", "9"}}
	if len(r.calls) != len(want) {
		t.Fatalf("calls = %+v, want %+v", r.calls, want)
	}
	for i := range want {
		if r.calls[i] != want[i] {
			t.Fatalf("calls[%d] = %+v, want %+v", i, r.calls[i], want[i])
		}
	}
	if status.Revoked != 6 || status.Pending {
		t.Fatalf("status = %+v, want 6 revoked and nothing pending", status)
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
