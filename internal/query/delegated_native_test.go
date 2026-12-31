package query

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution"
)

func TestNativeStatementDiagnosticBudget(t *testing.T) {
	const message = `<missing "column">`
	batch := &NativeBatch{}
	batchWire, _ := json.Marshal(batch)
	messageWire, _ := json.Marshal(message)
	for _, tc := range []struct {
		name      string
		err       error
		batch     *NativeBatch
		remaining int64
		want      bool
	}{
		{"statement fits", transaction.NativeTargetError(message), nil, nativeErrorOverhead + int64(len(messageWire)), true},
		{"escaped JSON too large", transaction.NativeTargetError(message), nil, nativeErrorOverhead + int64(len(messageWire)-1), false},
		{"batch and message fit", transaction.NativeTargetError(message), batch, int64(len(batchWire) + len(messageWire)), true},
		{"batch takes priority", transaction.NativeTargetError(message), batch, int64(len(batchWire) + len(messageWire) - 1), false},
		{"message exceeds absolute cap", transaction.NativeTargetError(strings.Repeat("x", transaction.MaxStatementDiagnosticBytes+1)), nil, 1 << 20, false},
		{"unconfirmed outcome", transaction.ErrNativeOutcome, batch, 1 << 20, false},
		{"unclassified target error", &execution.TargetError{Err: errors.New(message)}, nil, 1 << 20, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := nativeStatementError(tc.err, tc.batch, tc.remaining)
			got, ok := AgentStatementDiagnostic(err)
			if ok != tc.want || ok && got != message || err.Error() != ErrNativeStatementFailed.Error() || !errors.Is(err, ErrNativeStatementFailed) {
				t.Fatalf("unexpected native error: %v; diagnostic present: %t", err, ok)
			}
		})
	}
}

func TestNativeSessionDeadlines(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := interactive{last: now, status: AgentStatus{Mode: "native"}}
	a.owner.Credential.ExpiresAt = now.Add(3 * time.Minute)
	auth := agentAuthorization{Deadline: now.Add(time.Hour), sessionIdle: 10 * time.Minute, transactionIdle: 2 * time.Minute}
	d := a.idleDeadlines(auth)
	if !d.closeDue(now.Add(2*time.Minute)) || d.rollbackDue(now.Add(2*time.Minute)) {
		t.Fatal("native session must close, not roll back and remain open")
	}
	auth.transactionIdle = 5 * time.Minute
	d = a.idleDeadlines(auth)
	if d.closeDue(now.Add(2*time.Minute)) || !d.closeDue(now.Add(3*time.Minute)) {
		t.Fatal("opening credential expiry must bound native session reuse")
	}
}

func TestNativeToolSupport(t *testing.T) {
	for _, tc := range []struct {
		driver  string
		optedIn bool
		perms   []string
		want    Support
	}{
		{"postgres", true, []string{access.PermConnExecute}, ToolConditional},
		{"postgres", false, []string{access.PermConnExecute}, ToolUnavailable},
		{"postgres", true, []string{access.PermConnDQL, access.PermConnDML, access.PermConnDDL}, ToolUnavailable},
		{"mysql", true, []string{access.PermConnExecute}, ToolConditional},
		{"mariadb", true, []string{access.PermConnExecute}, ToolConditional},
		{"tidb", true, []string{access.PermConnExecute}, ToolConditional},
		{"cockroachdb", true, []string{access.PermConnExecute}, ToolConditional},
		{"yugabyte", true, []string{access.PermConnExecute}, ToolConditional},
		{"sqlserver", true, []string{access.PermConnExecute}, ToolConditional},
		{"sqlserver", false, []string{access.PermConnExecute}, ToolUnavailable},
		{"sqlserver", true, []string{access.PermConnDQL, access.PermConnDML, access.PermConnDDL}, ToolUnavailable},
		{"oracle", true, []string{access.PermConnExecute}, ToolConditional},
		{"oracle", false, []string{access.PermConnExecute}, ToolUnavailable},
		{"oracle", true, []string{access.PermConnDQL, access.PermConnDML, access.PermConnDDL}, ToolUnavailable},
		{"neon", true, []string{access.PermConnExecute}, ToolUnavailable},
		{"supabase", true, []string{access.PermConnExecute}, ToolUnavailable},
		{"sqlite", true, []string{access.PermConnExecute}, ToolUnavailable},
	} {
		got := DelegatedTools(tc.driver, tc.perms).WithNative(tc.driver, tc.perms, tc.optedIn)
		persistent := tc.want
		if tc.driver == "oracle" {
			persistent = ToolUnavailable
		}
		if got.ExecuteNative != tc.want || got.OpenSession.Native != persistent {
			t.Errorf("%s (opt-in %v, operations %v): %+v, want one-shot %s, persistent %s", tc.driver, tc.optedIn, tc.perms, got, tc.want, persistent)
		}
	}
}
