package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/web/response"
)

const sessionHeader = "X-Warden-Session"

const (
	sessionGoneMessage     = "The database session has expired or does not exist."
	transactionGoneMessage = "The transaction is no longer available because its database session ended. Reconnect and run it again."
)

func requestSessionID(r *http.Request) execution.SessionID {
	return execution.SessionID(r.Header.Get(sessionHeader))
}

func isRequestCanceled(r *http.Request, err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || r.Context().Err() != nil
}

// executionError writes the response for a runtime error. Lost database
// sessions and transactions answer 410 because the client must reconnect; a
// cancelled or interrupted statement answers 499; an error the target itself
// returned answers 422 with the target's message. Anything unclassified is
// internal and answers 500 without echoing its text.
func (app *application) executionError(w http.ResponseWriter, r *http.Request, err error) {
	var failure *execution.Failure
	if errors.As(err, &failure) {
		switch failure.Code {
		case execution.FailureSessionNotFound:
			app.logDebug(r, "execution session unavailable", slog.String("failure_code", string(failure.Code)))
			app.databaseSessionUnavailable(w, r)
			return
		case execution.FailureTransactionLost:
			app.logDebug(r, "execution transaction unavailable", slog.String("failure_code", string(failure.Code)))
			app.apiError(w, r, http.StatusGone, apiErrorTransactionUnavailable, transactionGoneMessage, response.APIError{}, nil)
			return
		case execution.FailureCursorLost:
			app.logDebug(r, "query cursor unavailable", slog.String("failure_code", string(failure.Code)))
			app.queryCursorUnavailable(w, r, err)
			return
		case execution.FailureExecutionOutcomeUnknown:
			app.logDebug(r, "execution cancelled with unknown outcome", slog.String("failure_code", string(failure.Code)))
			app.queryCancelled(w, r, err)
			return
		case execution.FailureLimitExceeded:
			app.logInfo(r, "execution limit exceeded", slog.String("failure_code", string(failure.Code)))
			app.errorMessage(w, r, http.StatusUnprocessableEntity, "The result exceeded the configured size limit.", nil)
			return
		}
	}
	if isRequestCanceled(r, err) {
		app.queryCancelled(w, r, err)
		return
	}
	var target *execution.TargetError
	switch {
	case errors.As(err, &target):
		app.errorMessage(w, r, http.StatusUnprocessableEntity, target.Error(), nil)
	case errors.Is(err, execution.ErrTooManyClosing):
		app.apiError(w, r, http.StatusConflict, apiErrorTooManyClosingSessions, "The database is still busy with several queries that you cancelled on this connection. Wait until one of them has ended, then connect again.", response.APIError{}, nil)
	case errors.Is(err, execution.ErrCursorsUnsupported):
		app.errorMessage(w, r, http.StatusUnprocessableEntity, "This database does not support query cursors.", nil)
	case errors.Is(err, execution.ErrTransactionOpen):
		app.errorMessage(w, r, http.StatusConflict, "Commit or roll back the open transaction first.", nil)
	case errors.Is(err, execution.ErrNoOpenTransaction):
		app.errorMessage(w, r, http.StatusConflict, "No open transaction.", nil)
	case errors.Is(err, execution.ErrDDLUnsupported):
		app.errorMessage(w, r, http.StatusNotImplemented, "This database does not support structured DDL.", nil)
	case errors.Is(err, execution.ErrSchemaUnsupported):
		app.errorMessage(w, r, http.StatusNotImplemented, "This database does not support schema inspection.", nil)
	case errors.Is(err, execution.ErrRelationshipsUnsupported):
		app.errorMessage(w, r, http.StatusNotImplemented, "This database does not support schema relationships.", nil)
	case errors.Is(err, execution.ErrDefinitionUnsupported):
		app.errorMessage(w, r, http.StatusNotImplemented, "This database does not support on-demand object definitions.", nil)
	default:
		app.serverError(w, r, err)
	}
}

func (app *application) databaseSessionUnavailable(w http.ResponseWriter, r *http.Request) {
	app.apiError(w, r, http.StatusGone, apiErrorDatabaseSessionUnavailable, sessionGoneMessage, response.APIError{}, nil)
}

// interruptedDetails are the error details of a cancelled statement that ended
// more than itself.
type interruptedDetails struct {
	SessionClosed         bool `json:"session_closed,omitempty"`
	TransactionRolledBack bool `json:"transaction_rolled_back,omitempty"`
}

// interruption returns the details of an interrupted statement and a sentence
// about them, or nil and no text when only the statement ended.
func interruption(err error) (any, string) {
	var interrupted *execution.InterruptedError
	if !errors.As(err, &interrupted) {
		return nil, ""
	}
	details := interruptedDetails{SessionClosed: interrupted.SessionClosed, TransactionRolledBack: interrupted.TransactionRolledBack}
	switch {
	case details.SessionClosed && details.TransactionRolledBack:
		return details, " The database session was closed. Its open transaction is rolled back once the database has ended the query, and can hold locks until then."
	case details.SessionClosed:
		return details, " The database session was closed."
	default:
		return details, " The database also rolled back the open transaction."
	}
}

// queryCancelled answers for an interrupted statement. It says that the query
// was cancelled only when the target is known to have stopped it, and what else
// the cancel ended.
func (app *application) queryCancelled(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, execution.ErrNotStarted) {
		app.apiError(w, r, statusClientClosedRequest, apiErrorQueryCancelled, "Cancelled before it started. Nothing was changed, and the database session is kept.", response.APIError{}, nil)
		return
	}
	details, ended := interruption(err)
	if errors.Is(err, execution.ErrStopUnconfirmed) {
		app.apiError(w, r, statusClientClosedRequest, apiErrorQueryCancelUnconfirmed, "Cancel was requested, but the database did not confirm that the query stopped. It may still be running."+ended, response.APIError{Details: details}, nil)
		return
	}
	app.apiError(w, r, statusClientClosedRequest, apiErrorQueryCancelled, "Query was cancelled."+ended, response.APIError{Details: details}, nil)
}

// executionErrorKind classifies a runtime error for logs without its text,
// which can carry SQL fragments or row values echoed by the target.
func executionErrorKind(err error) string {
	var failure *execution.Failure
	var target *execution.TargetError
	switch {
	case errors.As(err, &failure):
		return string(failure.Code)
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &target):
		return "target_error"
	default:
		return "internal"
	}
}
