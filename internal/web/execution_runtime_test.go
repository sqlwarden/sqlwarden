package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/execution"
)

func TestExecutionErrorMapping(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	internal := errors.New("credentials: load connection: sql: connection refused at 10.0.0.5")
	failure := func(code execution.FailureCode, err error) error {
		return &execution.Failure{Code: code, Err: err}
	}

	tests := []struct {
		name       string
		err        error
		cancelled  bool
		wantStatus int
		wantCode   string
		wantMsg    string
	}{
		{name: "session not found", err: failure(execution.FailureSessionNotFound, execution.ErrSessionNotFound), wantStatus: http.StatusGone, wantCode: apiErrorDatabaseSessionUnavailable, wantMsg: "The database session has expired or does not exist."},
		{name: "transaction lost", err: failure(execution.FailureTransactionLost, execution.ErrTransactionLost), wantStatus: http.StatusGone, wantCode: apiErrorTransactionUnavailable, wantMsg: transactionGoneMessage},
		{name: "cursor lost", err: failure(execution.FailureCursorLost, execution.ErrCursorLost), wantStatus: http.StatusGone, wantCode: apiErrorQueryCursorUnavailable},
		{name: "outcome unknown", err: failure(execution.FailureExecutionOutcomeUnknown, execution.ErrOutcomeUnknown), wantStatus: statusClientClosedRequest, wantCode: apiErrorQueryCancelled, wantMsg: "Query was cancelled."},
		{name: "limit exceeded", err: failure(execution.FailureLimitExceeded, execution.ErrLimitExceeded), wantStatus: http.StatusUnprocessableEntity, wantMsg: "The result exceeded the configured size limit."},
		{name: "unknown failure code", err: failure("future_code", internal), wantStatus: http.StatusInternalServerError},
		{name: "stop unconfirmed", err: fmt.Errorf("%w: %w", execution.ErrStopUnconfirmed, context.Canceled), wantStatus: statusClientClosedRequest, wantCode: apiErrorQueryCancelUnconfirmed, wantMsg: "Cancel was requested, but the database did not confirm that the query stopped. It may still be running."},
		{name: "context cancelled", err: context.Canceled, wantStatus: statusClientClosedRequest, wantCode: apiErrorQueryCancelled, wantMsg: "Query was cancelled."},
		{name: "request cancelled", err: internal, cancelled: true, wantStatus: statusClientClosedRequest, wantCode: apiErrorQueryCancelled, wantMsg: "Query was cancelled."},
		{name: "target error", err: &execution.TargetError{Err: errors.New(`relation "missing" does not exist`)}, wantStatus: http.StatusUnprocessableEntity, wantMsg: `relation "missing" does not exist`},
		{name: "cursors unsupported", err: execution.ErrCursorsUnsupported, wantStatus: http.StatusUnprocessableEntity, wantMsg: "This database does not support query cursors."},
		{name: "not started", err: fmt.Errorf("%w: %w", execution.ErrNotStarted, context.Canceled), wantStatus: statusClientClosedRequest, wantCode: apiErrorQueryCancelled, wantMsg: "Cancelled before it started. Nothing was changed, and the database session is kept."},
		{name: "too many closing sessions", err: execution.ErrTooManyClosing, wantStatus: http.StatusConflict, wantCode: apiErrorTooManyClosingSessions, wantMsg: "Too many database sessions are still closing on this connection. Try connecting again after one finishes closing."},
		{name: "transaction open", err: execution.ErrTransactionOpen, wantStatus: http.StatusConflict},
		{name: "no open transaction", err: execution.ErrNoOpenTransaction, wantStatus: http.StatusConflict},
		{name: "ddl unsupported", err: execution.ErrDDLUnsupported, wantStatus: http.StatusNotImplemented, wantCode: apiErrorNotSupported},
		{name: "schema unsupported", err: execution.ErrSchemaUnsupported, wantStatus: http.StatusNotImplemented, wantCode: apiErrorNotSupported},
		{name: "relationships unsupported", err: execution.ErrRelationshipsUnsupported, wantStatus: http.StatusNotImplemented, wantCode: apiErrorNotSupported},
		{name: "definition unsupported", err: execution.ErrDefinitionUnsupported, wantStatus: http.StatusNotImplemented, wantCode: apiErrorNotSupported},
		{name: "unclassified", err: internal, wantStatus: http.StatusInternalServerError},
		{name: "invalid tx mode", err: execution.ErrInvalidTxMode, wantStatus: http.StatusInternalServerError},
		{name: "ddl requires apply", err: execution.ErrDDLRequiresApply, wantStatus: http.StatusInternalServerError},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.cancelled {
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelled
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/query", nil)
			rec := httptest.NewRecorder()
			app.executionError(rec, req, tc.err)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			var body struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if tc.wantCode != "" && body.Error.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q", body.Error.Code, tc.wantCode)
			}
			if tc.wantMsg != "" && body.Error.Message != tc.wantMsg {
				t.Fatalf("message = %q, want %q", body.Error.Message, tc.wantMsg)
			}
			if strings.Contains(rec.Body.String(), "10.0.0.5") {
				t.Fatalf("internal error text leaked: %s", rec.Body.String())
			}
		})
	}
}

func TestCancelledQuerySaysWhatElseEnded(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	unconfirmed := fmt.Errorf("%w: %w", execution.ErrStopUnconfirmed, context.Canceled)
	const (
		notConfirmed = "Cancel was requested, but the database did not confirm that the query stopped. It may still be running."
		closed       = " The database session was closed."
		closedInTx   = " The database session was closed. Its open transaction is rolled back once the database has ended the query, and can hold locks until then."
		rolledBack   = " The database also rolled back the open transaction."
	)
	tests := []struct {
		name        string
		err         error
		wantCode    string
		wantMessage string
		wantDetails map[string]any
	}{
		{"nothing", context.Canceled, apiErrorQueryCancelled, "Query was cancelled.", nil},
		{"transaction", &execution.InterruptedError{TransactionRolledBack: true, Err: context.Canceled}, apiErrorQueryCancelled, "Query was cancelled." + rolledBack, map[string]any{"transaction_rolled_back": true}},
		{"session", &execution.InterruptedError{SessionClosed: true, Err: unconfirmed}, apiErrorQueryCancelUnconfirmed, notConfirmed + closed, map[string]any{"session_closed": true}},
		{"session and transaction", &execution.InterruptedError{SessionClosed: true, TransactionRolledBack: true, Err: unconfirmed}, apiErrorQueryCancelUnconfirmed, notConfirmed + closedInTx, map[string]any{"session_closed": true, "transaction_rolled_back": true}},
		{"write", &execution.InterruptedError{TransactionRolledBack: true, Err: &execution.Failure{Code: execution.FailureExecutionOutcomeUnknown, Err: context.Canceled}}, apiErrorQueryCancelled, "Query was cancelled." + rolledBack, map[string]any{"transaction_rolled_back": true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			app.executionError(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/query", nil), tt.err)
			var body struct {
				Error struct {
					Code    string         `json:"code"`
					Message string         `json:"message"`
					Details map[string]any `json:"details"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if rec.Code != statusClientClosedRequest || body.Error.Code != tt.wantCode || body.Error.Message != tt.wantMessage || !maps.Equal(body.Error.Details, tt.wantDetails) {
				t.Fatalf("answer = %d %+v, want %+v", rec.Code, body.Error, tt)
			}
		})
	}
}
