package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"

	"github.com/sqlwarden/internal/platform/smtp"
	"github.com/sqlwarden/internal/settings"
	"github.com/sqlwarden/internal/validator"
	"github.com/sqlwarden/internal/web/response"
)

const statusClientClosedRequest = 499

const (
	apiErrorBadRequest                 = "bad_request"
	apiErrorAuthenticationRequired     = "authentication_required"
	apiErrorInvalidAuthenticationToken = "invalid_authentication_token"
	apiErrorNotPermitted               = "not_permitted"
	apiErrorNotFound                   = "not_found"
	apiErrorMethodNotAllowed           = "method_not_allowed"
	apiErrorValidationFailed           = "validation_failed"
	apiErrorConflict                   = "conflict"
	apiErrorResourceInUse              = "resource_in_use"
	apiErrorInternalServer             = "internal_server_error"
	apiErrorSettingsUnavailable        = "settings_unavailable"
	apiErrorConnectionTestFailed       = "connection_test_failed"
	apiErrorConnectionNeedsReentry     = "connection_needs_reentry"
	apiErrorConnectionActiveSessions   = "connection_active_sessions"
	apiErrorConnectionChanged          = "connection_changed"
	apiErrorTooManyClosingSessions     = "too_many_closing_sessions"
	apiErrorDatabaseSessionUnavailable = "database_session_unavailable"
	apiErrorTransactionUnavailable     = "transaction_unavailable"
	apiErrorInvitationExpired          = "invitation_expired"
	apiErrorQueryCancelled             = "query_cancelled"
	apiErrorQueryCancelUnconfirmed     = "query_cancel_unconfirmed"
	apiErrorFileStorageUnavailable     = "file_storage_unavailable"
	apiErrorRequestTooLarge            = "request_too_large"
	apiErrorPreconditionRequired       = "precondition_required"
	apiErrorNotSupported               = "not_supported"
)

func (app *application) reportServerError(r *http.Request, err error) {
	var (
		message = err.Error()
		method  = r.Method
		path    = requestPath(r)
		trace   = string(debug.Stack())
	)

	app.logger.ErrorContext(r.Context(), message,
		slog.Group("request", attrsToAny(app.requestAttrs(r))...),
		slog.Group("resource", attrsToAny(resourceAttrs(r))...),
		"trace", trace,
	)

	notificationEmail := ""
	baseURL := ""
	if settings, settingsErr := app.services.Settings.EffectiveForOrg(r.Context(), nil); settingsErr == nil {
		notificationEmail = settings.ErrorNotificationEmail
		baseURL = settings.BaseURL
	} else {
		app.logger.ErrorContext(r.Context(), "runtime settings unavailable for error notification", "error", settingsErr)
	}
	if notificationEmail != "" {
		data := newEmailData(baseURL)
		data["Message"] = message
		data["RequestMethod"] = method
		data["RequestURL"] = path
		data["Trace"] = trace

		err := app.services.Mailer.Send(notificationEmail, data, "error-notification.tmpl")
		if errors.Is(err, smtp.ErrDisabled) {
			return
		}
		if err != nil {
			trace = string(debug.Stack())
			app.logger.ErrorContext(r.Context(), err.Error(),
				slog.Group("request", attrsToAny(app.requestAttrs(r))...),
				slog.Group("resource", attrsToAny(resourceAttrs(r))...),
				"trace", trace,
			)
		}
	}
}

func (app *application) errorMessage(w http.ResponseWriter, r *http.Request, status int, message string, headers http.Header) {
	app.apiError(w, r, status, defaultAPIErrorCode(status), message, response.APIError{}, headers)
}

func (app *application) apiError(w http.ResponseWriter, r *http.Request, status int, code, message string, apiErr response.APIError, headers http.Header) {
	apiErr.Code = code
	apiErr.Message = message
	err := response.JSONWithHeaders(w, status, response.APIErrorEnvelope{Error: apiErr}, headers)
	if err != nil {
		app.reportServerError(r, err)
		w.WriteHeader(http.StatusInternalServerError)
	}
}

func (app *application) serverError(w http.ResponseWriter, r *http.Request, err error) {
	app.reportServerError(r, err)
	if errors.Is(err, settings.ErrUnavailable) {
		app.apiError(w, r, http.StatusServiceUnavailable, apiErrorSettingsUnavailable, "Runtime settings are temporarily unavailable.", response.APIError{}, nil)
		return
	}

	message := "The server encountered a problem and could not process your request."
	app.errorMessage(w, r, http.StatusInternalServerError, message, nil)
}

func (app *application) notFound(w http.ResponseWriter, r *http.Request) {
	message := "The requested resource could not be found."
	app.errorMessage(w, r, http.StatusNotFound, message, nil)
}

func (app *application) methodNotAllowed(w http.ResponseWriter, r *http.Request) {
	message := fmt.Sprintf("The %s method is not supported for this resource.", r.Method)
	app.errorMessage(w, r, http.StatusMethodNotAllowed, message, nil)
}

func (app *application) badRequest(w http.ResponseWriter, r *http.Request, err error) {
	app.errorMessage(w, r, http.StatusBadRequest, err.Error(), nil)
}

func (app *application) failedValidation(w http.ResponseWriter, r *http.Request, v validator.Validator) {
	app.apiError(w, r, http.StatusUnprocessableEntity, apiErrorValidationFailed, firstValidationMessage(v), response.APIError{
		FieldErrors: v.FieldErrors,
		Errors:      v.Errors,
	}, nil)
}

func (app *application) failedDuplicateField(w http.ResponseWriter, r *http.Request, field, message string) {
	v := validator.Validator{}
	v.AddFieldError(field, message)
	app.failedValidation(w, r, v)
}

func (app *application) invalidAuthenticationToken(w http.ResponseWriter, r *http.Request) {
	app.rejectCredential(w, r, "")
}

func (app *application) rejectCredential(w http.ResponseWriter, r *http.Request, reason string) {
	headers := make(http.Header)
	headers.Set("WWW-Authenticate", "Bearer")

	app.apiError(w, r, http.StatusUnauthorized, apiErrorInvalidAuthenticationToken, "Invalid authentication token.", response.APIError{Reason: reason}, headers)
}

func (app *application) notPermitted(w http.ResponseWriter, r *http.Request) {
	message := "You do not have permission to perform this action."
	app.apiError(w, r, http.StatusForbidden, apiErrorNotPermitted, message, response.APIError{}, nil)
}

func (app *application) authenticationRequired(w http.ResponseWriter, r *http.Request) {
	headers := make(http.Header)
	headers.Set("WWW-Authenticate", "Bearer")

	app.apiError(w, r, http.StatusUnauthorized, apiErrorAuthenticationRequired, "You must be authenticated to access this resource.", response.APIError{}, headers)
}

func firstValidationMessage(v validator.Validator) string {
	for _, message := range v.FieldErrors {
		if strings.TrimSpace(message) != "" {
			return message
		}
	}
	for _, message := range v.Errors {
		if strings.TrimSpace(message) != "" {
			return message
		}
	}
	return "Request validation failed."
}

func defaultAPIErrorCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return apiErrorBadRequest
	case http.StatusUnauthorized:
		return apiErrorAuthenticationRequired
	case http.StatusForbidden:
		return apiErrorNotPermitted
	case http.StatusNotFound:
		return apiErrorNotFound
	case http.StatusMethodNotAllowed:
		return apiErrorMethodNotAllowed
	case http.StatusUnprocessableEntity:
		return apiErrorValidationFailed
	case http.StatusConflict:
		return apiErrorConflict
	case http.StatusRequestEntityTooLarge:
		return apiErrorRequestTooLarge
	case http.StatusPreconditionRequired:
		return apiErrorPreconditionRequired
	case http.StatusInternalServerError:
		return apiErrorInternalServer
	case http.StatusNotImplemented:
		return apiErrorNotSupported
	default:
		return fmt.Sprintf("http_%d", status)
	}
}
