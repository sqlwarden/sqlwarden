package web

import (
	"errors"
	"net/http"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/exportjob"
	"github.com/sqlwarden/internal/files"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/jobs"
	"github.com/sqlwarden/internal/orgs"
	queryapp "github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/rbac"
	"github.com/sqlwarden/internal/response"
	"github.com/sqlwarden/internal/settings"
	"github.com/sqlwarden/internal/validator"
)

func (app *application) catalogService() *catalog.Service { return app.services.Catalog }

func (app *application) queryService() *queryapp.Service { return app.services.Query }

func (app *application) exportService() *exportjob.Service { return app.services.Exports }

func (app *application) jobService() *jobs.Service { return app.services.Jobs }

func (app *application) workspaceFileService() *files.Service { return app.services.Files }

// serviceError is the shared fallback for every domain error mapper: it owns
// the authorization and validation envelopes and treats anything else as an
// internal failure.
func (app *application) serviceError(w http.ResponseWriter, r *http.Request, err error) {
	if !app.sharedServiceError(w, r, err) {
		app.serverError(w, r, err)
	}
}

// sharedServiceError writes the response for authorization, validation and
// connection re-entry failures that every service reports the same way, and
// reports whether it handled err.
func (app *application) sharedServiceError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, access.ErrNotFound):
		app.notFound(w, r)
	case errors.Is(err, access.ErrForbidden):
		app.logWarn(r, "access denied")
		app.notPermitted(w, r)
	case errors.Is(err, credentials.ErrNeedsReentry):
		app.logInfo(r, "connection needs re-entry")
		app.apiError(w, r, http.StatusConflict, apiErrorConnectionNeedsReentry, "This connection was saved in an older format that could not be upgraded. Edit the connection and enter its settings again.", response.APIError{}, nil)
	default:
		fields, ok := validationFields(err)
		if !ok {
			return false
		}
		app.failedValidation(w, r, fields)
	}
	return true
}

func validationFields(err error) (validator.Validator, bool) {
	var (
		catalogErr  *catalog.ValidationError
		queryErr    *queryapp.ValidationError
		rbacErr     *rbac.ValidationError
		orgsErr     *orgs.ValidationError
		identityErr *identity.ValidationError
		exportErr   *exportjob.ValidationError
		jobsErr     *jobs.ValidationError
		settingsErr *settings.ValidationError
	)
	switch {
	case errors.As(err, &catalogErr):
		return fieldErrors(catalogErr.Fields), true
	case errors.As(err, &queryErr):
		return fieldErrors(queryErr.Fields), true
	case errors.As(err, &rbacErr):
		return fieldErrors(rbacErr.Fields), true
	case errors.As(err, &orgsErr):
		return fieldErrors(orgsErr.Fields), true
	case errors.As(err, &identityErr):
		return fieldErrors(identityErr.Fields), true
	case errors.As(err, &exportErr):
		return fieldErrors(exportErr.Fields), true
	case errors.As(err, &jobsErr):
		return fieldErrors(jobsErr.Fields), true
	case errors.As(err, &settingsErr):
		return settingsErr.Validator, true
	}
	return validator.Validator{}, false
}

// queryError maps query service failures to the standard error envelope.
func (app *application) queryError(w http.ResponseWriter, r *http.Request, err error) {
	if !app.queryDomainError(w, r, err) {
		app.serviceError(w, r, err)
	}
}

// queryRuntimeError maps query service failures from operations that reach
// the execution runtime; anything that is not a domain failure is a runtime
// failure.
func (app *application) queryRuntimeError(w http.ResponseWriter, r *http.Request, err error) {
	if !app.queryDomainError(w, r, err) && !app.sharedServiceError(w, r, err) {
		app.executionError(w, r, err)
	}
}

func (app *application) queryDomainError(w http.ResponseWriter, r *http.Request, err error) bool {
	var disabled *queryapp.DisabledError
	var unsafe *queryapp.UnsafeError
	switch {
	case errors.As(err, &disabled):
		v := validator.Validator{}
		v.AddError(disabled.Message)
		app.failedValidation(w, r, v)
	case errors.As(err, &unsafe):
		app.apiError(w, r, http.StatusUnprocessableEntity,
			"unsafe_query_confirmation_required",
			"This statement has no WHERE clause and will affect every row. Confirm to run it anyway.",
			response.APIError{Details: unsafe.Statements},
			nil,
		)
	case errors.Is(err, queryapp.ErrSessionRequired):
		app.errorMessage(w, r, http.StatusBadRequest, "X-Warden-Session header is required.", nil)
	case errors.Is(err, queryapp.ErrExplainUnsupported):
		app.errorMessage(w, r, http.StatusUnprocessableEntity, "This connection does not support EXPLAIN.", nil)
	case errors.Is(err, queryapp.ErrExplainAnalyzeUnsupported):
		app.errorMessage(w, r, http.StatusUnprocessableEntity, "This connection does not support EXPLAIN ANALYZE.", nil)
	case errors.Is(err, queryapp.ErrExplainMultiple):
		app.errorMessage(w, r, http.StatusUnprocessableEntity, "EXPLAIN requires exactly one statement.", nil)
	case errors.Is(err, queryapp.ErrExplainAlready):
		app.errorMessage(w, r, http.StatusUnprocessableEntity, "This statement is already an EXPLAIN statement.", nil)
	default:
		return false
	}
	return true
}
