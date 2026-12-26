package executiontest

import (
	"context"
	"errors"
	"testing"

	"github.com/sqlwarden/internal/execution"
)

// testGrantIsolation runs reads under two grants of one account while the
// account has an open transaction of its own on the same connection.
func testGrantIsolation(t *testing.T, rt execution.Runtime, fx Fixture, browser execution.Scope) {
	ctx := context.Background()
	browser.AccountID += "-grant"
	browserID := open(t, rt, browser).ID
	exec(t, rt, browser, browserID, fx.widgetsDDL())
	exec(t, rt, browser, browserID, "INSERT INTO widgets(name) VALUES ('a')")
	if _, err := rt.SetMode(ctx, browser, browserID, execution.TxModeManual); err != nil {
		t.Fatal(err)
	}
	if n := rowCount(t, rt, browser, browserID); n != 1 {
		t.Fatalf("rows = %d, want 1", n)
	}
	underGrant := func(grant string) (execution.Scope, execution.SessionID) {
		scope := browser
		scope.GrantID = grant
		first, second := open(t, rt, scope), open(t, rt, scope)
		if first.Reused || second.Reused || first.ID == second.ID || first.ID == browserID || first.Scope != scope {
			t.Fatalf("sessions under %s = %+v, %+v, want two private ones", grant, first, second)
		}
		return scope, first.ID
	}
	g, gID := underGrant("g")
	h, hID := underGrant("h")

	const unknown = execution.SessionID("no-such-session")
	for name, tc := range map[string]struct {
		intruder execution.Scope
		foreign  execution.SessionID
	}{"h uses g": {h, gID}, "browser uses g": {browser, gID}, "g uses browser": {g, browserID}} {
		t.Run(name, func(t *testing.T) { testForeignSessionLooksUnknown(t, rt, tc.intruder, tc.foreign, unknown) })
	}
	testForeignGrantCursor(t, rt, g, gID, h, browser)
	if n, err := rt.CountForConnection(ctx, browser.ConnectionID); err != nil || n != 1 {
		t.Fatalf("CountForConnection() = %d, %v, want the one account", n, err)
	}
	listed, err := rt.List(ctx, execution.SessionFilter{AccountID: browser.AccountID, WorkspaceID: browser.WorkspaceID})
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range listed {
		if info.Scope.GrantID != "" {
			t.Errorf("List() returned a session of grant %q", info.Scope.GrantID)
		}
	}

	reading := cancelSession{rt: rt, fx: fx, scope: g, id: gID}
	stopped := reading.start(ctx, t, func(ctx context.Context) error {
		_, err := rt.Query(ctx, g, execution.QueryRequest{SessionID: gID, SQL: fx.slowQuery()})
		return err
	})
	for _, want := range []int{2, 0} {
		if n, err := rt.RevokeGrant(ctx, "g"); err != nil || n != want {
			t.Fatalf("RevokeGrant() = %d, %v, want %d", n, err, want)
		}
	}
	if err := awaitStopped(t, stopped); !errors.Is(err, context.Canceled) || errors.Is(err, execution.ErrStopUnconfirmed) {
		t.Fatalf("read under the revoked grant = %v, want a confirmed stop", err)
	}
	reading.requireNothingRunning(t)
	if n, err := rt.RevokeGrant(ctx, ""); err != nil || n != 0 {
		t.Fatalf("RevokeGrant() without a grant = %d, %v, want 0", n, err)
	}
	if n := rowCount(t, rt, h, hID); n != 1 {
		t.Fatalf("rows under the other grant = %d, want 1", n)
	}
	if status, err := rt.Commit(ctx, browser, browserID); err != nil || status.Open {
		t.Fatalf("browser Commit() after the revocation = %+v, %v", status, err)
	}

	if n, err := rt.RevokeOrgAccount(ctx, browser.OrgID, browser.AccountID); err != nil || n != 3 {
		t.Fatalf("RevokeOrgAccount() = %d, %v, want the browser session and both of the other grant", n, err)
	}
	_, err = rt.Get(ctx, h, hID)
	requireCode(t, err, execution.FailureSessionNotFound)
}

func testForeignGrantCursor(t *testing.T, rt execution.Runtime, owner execution.Scope, id execution.SessionID, intruders ...execution.Scope) {
	t.Helper()
	ctx := context.Background()
	page := execution.Limits{MaxRows: 1, MaxBytes: 1 << 20}
	query, err := rt.Query(ctx, owner, execution.QueryRequest{SessionID: id, SQL: "SELECT id FROM widgets", UseCursor: true, PageSize: 1, Limits: page})
	if err != nil || query.CursorID == "" {
		t.Fatalf("Query() = %+v, %v, want an open cursor", query, err)
	}
	for _, intruder := range intruders {
		_, err := rt.Fetch(ctx, intruder, execution.FetchRequest{CursorID: query.CursorID, PageSize: 1, Limits: page})
		requireCode(t, err, execution.FailureCursorLost)
		// A foreign cursor must look like a missing one, even to an agent action.
		var want error
		if intruder.GrantID != "" {
			want = execution.ErrStopUnconfirmed
		}
		for _, cursorID := range []execution.CursorID{query.CursorID, "missing"} {
			if err := rt.CloseCursor(ctx, intruder, id, cursorID); !errors.Is(err, want) {
				t.Fatalf("CloseCursor(%q) = %v, want %v", cursorID, err, want)
			}
		}
		if err := rt.Cancel(ctx, intruder, id); err != nil {
			t.Fatal(err)
		}
		if err := rt.Close(ctx, intruder, id); err != nil {
			t.Fatal(err)
		}
	}
	last, err := rt.Fetch(ctx, owner, execution.FetchRequest{SessionID: id, CursorID: query.CursorID, PageSize: 1, Limits: page})
	if err != nil || !last.Exhausted {
		t.Fatalf("owner Fetch() after foreign attempts = %+v, %v", last, err)
	}
}
