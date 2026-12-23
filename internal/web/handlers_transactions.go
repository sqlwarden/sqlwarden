package web

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/sqlwarden/internal/execution"
	queryapp "github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/web/request"
	"github.com/sqlwarden/internal/web/response"
)

// transactionStatusView is the JSON shape shared by the transaction endpoints
// and embedded as "transaction" on /query and DDL-apply responses.
type transactionStatusView struct {
	Mode              string   `json:"mode"`
	Open              bool     `json:"open"`
	PendingStatements int      `json:"pending_statements"`
	Statements        []string `json:"statements"`
	// StoppedCursors holds the result cursors that other work in their
	// transaction stopped most recently.
	StoppedCursors []stoppedCursorView `json:"stopped_cursors,omitempty"`
	// CancelDiscardsChanges is set when cancelling a statement would close the
	// database session and roll back changes that are not committed.
	CancelDiscardsChanges bool `json:"cancel_discards_changes,omitempty"`
}

type stoppedCursorView struct {
	QueryCursorID string `json:"query_cursor_id"`
	StoppedBy     string `json:"stopped_by"`
}

func newTransactionStatusView(status execution.TxStatus) transactionStatusView {
	statements := status.Statements
	if statements == nil {
		statements = []string{}
	}
	var stopped []stoppedCursorView
	for _, cursor := range status.StoppedCursors {
		stopped = append(stopped, stoppedCursorView{QueryCursorID: string(cursor.ID), StoppedBy: string(cursor.Reason)})
	}
	return transactionStatusView{
		Mode:              string(status.Mode),
		Open:              status.Open,
		PendingStatements: status.PendingStatements,
		Statements:        statements,
		StoppedCursors:    stopped,

		CancelDiscardsChanges: status.CancelDiscardsChanges,
	}
}

func (app *application) writeTransactionStatus(w http.ResponseWriter, r *http.Request, status execution.TxStatus) {
	if err := response.JSON(w, http.StatusOK, newTransactionStatusView(status)); err != nil {
		app.serverError(w, r, err)
	}
}

func (app *application) setTransactionMode(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	// Mode is decoded untyped so a wrongly typed value reaches the service,
	// which validates it only after authorizing the database session.
	var input struct {
		Mode any `json:"mode"`
	}
	if err := request.DecodeJSON(w, r, &input); err != nil {
		app.badRequest(w, r, err)
		return
	}
	mode, _ := input.Mode.(string)
	sessionID := requestSessionID(r)
	status, err := app.queryService().SetTransactionMode(r.Context(), principal, queryapp.SetTransactionModeInput{Ref: connectionRef(r), ID: sessionID, Mode: mode})
	if err != nil {
		var failure *execution.Failure
		switch {
		case errors.Is(err, execution.ErrTransactionOpen):
			app.errorMessage(w, r, http.StatusConflict, "Commit or roll back the open transaction before switching to auto-commit.", nil)
		case errors.As(err, &failure):
			app.executionError(w, r, err)
		default:
			app.queryError(w, r, err)
		}
		return
	}
	app.logInfo(r, "transaction mode changed", slog.String("session_id", string(sessionID)), slog.String("mode", mode))
	app.writeTransactionStatus(w, r, status)
}

func (app *application) commitTransaction(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	sessionID := requestSessionID(r)
	status, err := app.queryService().Commit(r.Context(), principal, queryapp.CommitInput{Ref: connectionRef(r), ID: sessionID})
	if err != nil {
		if errors.Is(err, execution.ErrNoOpenTransaction) {
			app.errorMessage(w, r, http.StatusConflict, "No open transaction to commit.", nil)
			return
		}
		app.queryRuntimeError(w, r, err)
		return
	}
	app.logInfo(r, "transaction committed", slog.String("session_id", string(sessionID)))
	app.writeTransactionStatus(w, r, status)
}

func (app *application) rollbackTransaction(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	sessionID := requestSessionID(r)
	status, err := app.queryService().Rollback(r.Context(), principal, queryapp.RollbackInput{Ref: connectionRef(r), ID: sessionID})
	if err != nil {
		if errors.Is(err, execution.ErrNoOpenTransaction) {
			app.errorMessage(w, r, http.StatusConflict, "No open transaction to roll back.", nil)
			return
		}
		app.queryRuntimeError(w, r, err)
		return
	}
	app.logInfo(r, "transaction rolled back", slog.String("session_id", string(sessionID)))
	app.writeTransactionStatus(w, r, status)
}

func (app *application) getTransactionStatus(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	status, err := app.queryService().TransactionStatus(r.Context(), principal, queryapp.TransactionStatusInput{Ref: connectionRef(r), ID: requestSessionID(r)})
	if err != nil {
		app.queryRuntimeError(w, r, err)
		return
	}
	app.writeTransactionStatus(w, r, status)
}
