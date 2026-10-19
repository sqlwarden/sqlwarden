package web

import (
	"errors"
	"log/slog"
	"mime"
	"net/http"

	"github.com/sqlwarden/internal/exportjob"
	"github.com/sqlwarden/internal/request"
	"github.com/sqlwarden/internal/response"
)

type exportRequest struct {
	SQL      string `json:"sql"`
	Format   string `json:"format"`
	Filename string `json:"filename"`
}

func (r exportRequest) input() exportjob.RequestInput {
	return exportjob.RequestInput{SQL: r.SQL, Format: r.Format, Filename: r.Filename}
}

func (app *application) createConnectionExport(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	var input exportRequest
	if err := request.DecodeJSON(w, r, &input); err != nil {
		app.badRequest(w, r, err)
		return
	}
	ref := connectionRef(r)
	requestInput := input.input()
	requestInput.Ref = ref
	job, err := app.exportService().Request(r.Context(), principal, requestInput)
	if err != nil {
		app.exportError(w, r, err)
		return
	}
	app.logInfo(r, "export job queued", slog.String("job.id", job.ID), slog.Int64("connection_id", ref.ConnectionID), slog.String("format", exportjob.NormalizedFormat(input.Format)))
	if err := response.JSON(w, http.StatusCreated, job); err != nil {
		app.serverError(w, r, err)
	}
}

func (app *application) downloadConnectionExport(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	var input exportRequest
	if err := request.DecodeJSON(w, r, &input); err != nil {
		app.badRequest(w, r, err)
		return
	}
	ref := connectionRef(r)
	sessionID := requestSessionID(r)
	started := false
	result, err := app.exportService().Download(r.Context(), principal, exportjob.DownloadInput{Ref: ref, ID: sessionID, RequestInput: input.input(), W: w, OnStart: func(filename string) {
		started = true
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
		w.WriteHeader(http.StatusOK)
	}})
	if err != nil {
		if !started {
			app.exportError(w, r, err)
			return
		}
		app.logWarn(r, "synchronous export failed", slog.Int64("connection_id", ref.ConnectionID), slog.String("session_id", string(sessionID)), slog.String("error", exportjob.ErrorCategory(err)))
		// The 200 status is already sent, so aborting the connection is the
		// only way to keep a client from mistaking a truncated file for a
		// complete one.
		panic(http.ErrAbortHandler)
	}
	app.logInfo(r, "synchronous export completed", slog.Int64("connection_id", ref.ConnectionID), slog.String("session_id", string(sessionID)), slog.Int64("rows", result.Rows), slog.Int64("bytes", result.Bytes))
}

// exportError maps export service failures to the standard error envelope.
// Failures that are not export domain, authorization, or validation errors
// come from the execution runtime.
func (app *application) exportError(w http.ResponseWriter, r *http.Request, err error) {
	if app.sharedServiceError(w, r, err) {
		return
	}
	switch {
	case errors.Is(err, exportjob.ErrClassifierUnavailable):
		app.errorMessage(w, r, http.StatusNotImplemented, exportjob.ClassifierUnavailableMessage, nil)
	case errors.Is(err, exportjob.ErrSessionRequired):
		app.errorMessage(w, r, http.StatusBadRequest, "X-Warden-Session header is required.", nil)
	default:
		app.executionError(w, r, err)
	}
}
