package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/catalog"
	"github.com/sqlwarden/internal/exports"
	"github.com/sqlwarden/internal/files"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/jobs"
	"github.com/sqlwarden/internal/orgs"
	queryapp "github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/rbac"
	"github.com/sqlwarden/internal/settings"
	"github.com/sqlwarden/internal/validator"
)

type errorEnvelope struct {
	Error struct {
		Code        string            `json:"code"`
		Message     string            `json:"message"`
		FieldErrors map[string]string `json:"field_errors"`
	} `json:"error"`
}

func recordError(t *testing.T, write func(http.ResponseWriter, *http.Request)) (int, errorEnvelope) {
	t.Helper()
	rec := httptest.NewRecorder()
	write(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	var body errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return rec.Code, body
}

func settingsValidationError() error {
	v := validator.Validator{}
	v.AddFieldError("name", "Name is required.")
	return &settings.ValidationError{Validator: v}
}

func TestServiceErrorOwnsAccessAndValidationEnvelopes(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t)
	fields := map[string]string{"name": "Name is required."}

	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
		wantField  bool
	}{
		{name: "not found", err: fmt.Errorf("lookup: %w", access.ErrNotFound), wantStatus: http.StatusNotFound, wantCode: apiErrorNotFound},
		{name: "forbidden", err: fmt.Errorf("check: %w", access.ErrForbidden), wantStatus: http.StatusForbidden, wantCode: apiErrorNotPermitted},
		{name: "catalog validation", err: &catalog.ValidationError{Fields: fields}, wantStatus: http.StatusUnprocessableEntity, wantCode: apiErrorValidationFailed, wantField: true},
		{name: "query validation", err: &queryapp.ValidationError{Fields: fields}, wantStatus: http.StatusUnprocessableEntity, wantCode: apiErrorValidationFailed, wantField: true},
		{name: "rbac validation", err: &rbac.ValidationError{Fields: fields}, wantStatus: http.StatusUnprocessableEntity, wantCode: apiErrorValidationFailed, wantField: true},
		{name: "orgs validation", err: &orgs.ValidationError{Fields: fields}, wantStatus: http.StatusUnprocessableEntity, wantCode: apiErrorValidationFailed, wantField: true},
		{name: "identity validation", err: &identity.ValidationError{Fields: fields}, wantStatus: http.StatusUnprocessableEntity, wantCode: apiErrorValidationFailed, wantField: true},
		{name: "export validation", err: &exports.ValidationError{Fields: fields}, wantStatus: http.StatusUnprocessableEntity, wantCode: apiErrorValidationFailed, wantField: true},
		{name: "jobs validation", err: &jobs.ValidationError{Fields: fields}, wantStatus: http.StatusUnprocessableEntity, wantCode: apiErrorValidationFailed, wantField: true},
		{name: "settings validation", err: settingsValidationError(), wantStatus: http.StatusUnprocessableEntity, wantCode: apiErrorValidationFailed, wantField: true},
		{name: "wrapped validation", err: fmt.Errorf("create: %w", &catalog.ValidationError{Fields: fields}), wantStatus: http.StatusUnprocessableEntity, wantCode: apiErrorValidationFailed, wantField: true},
		{name: "unclassified", err: errors.New("boom"), wantStatus: http.StatusInternalServerError, wantCode: apiErrorInternalServer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := recordError(t, func(w http.ResponseWriter, r *http.Request) { app.serviceError(w, r, tt.err) })
			if status != tt.wantStatus || body.Error.Code != tt.wantCode {
				t.Fatalf("got %d %q, want %d %q", status, body.Error.Code, tt.wantStatus, tt.wantCode)
			}
			if tt.wantField && body.Error.FieldErrors["name"] != "Name is required." {
				t.Fatalf("field_errors = %v, want the name error", body.Error.FieldErrors)
			}
		})
	}
}

func TestSharedServiceErrorLeavesUnclassifiedErrorsUnwritten(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t)
	rec := httptest.NewRecorder()
	if app.sharedServiceError(rec, httptest.NewRequest(http.MethodGet, "/", nil), errors.New("boom")) {
		t.Fatal("sharedServiceError handled an unclassified error")
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("body = %q, want nothing written", rec.Body.String())
	}
}

func TestDomainMappersFallThroughToServiceError(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t)

	mappers := map[string]func(http.ResponseWriter, *http.Request, error){
		"identity":       app.identityError,
		"orgs":           func(w http.ResponseWriter, r *http.Request, err error) { app.orgError(w, r, err, "last owner") },
		"rbac":           app.rbacError,
		"jobs":           app.jobError,
		"settings":       app.settingsError,
		"exports":        app.exportError,
		"catalog":        app.catalogError,
		"engines":        app.engineError,
		"workspace file": app.workspaceFileError,
		"query":          app.queryError,
		"query runtime":  app.queryRuntimeError,
		"schema":         app.schemaError,
		"schema runtime": app.schemaRuntimeError,
	}
	shared := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{name: "not found", err: fmt.Errorf("x: %w", access.ErrNotFound), wantStatus: http.StatusNotFound, wantCode: apiErrorNotFound},
		{name: "forbidden", err: fmt.Errorf("x: %w", access.ErrForbidden), wantStatus: http.StatusForbidden, wantCode: apiErrorNotPermitted},
		{name: "foreign validation", err: &rbac.ValidationError{Fields: map[string]string{"name": "Name is required."}}, wantStatus: http.StatusUnprocessableEntity, wantCode: apiErrorValidationFailed},
	}
	for mapperName, mapper := range mappers {
		for _, tt := range shared {
			t.Run(mapperName+"/"+tt.name, func(t *testing.T) {
				status, body := recordError(t, func(w http.ResponseWriter, r *http.Request) { mapper(w, r, tt.err) })
				if status != tt.wantStatus || body.Error.Code != tt.wantCode {
					t.Fatalf("got %d %q, want %d %q", status, body.Error.Code, tt.wantStatus, tt.wantCode)
				}
			})
		}
	}
}

func TestRequestPrincipalWithoutPrincipalIsUnauthenticated(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t)
	rec := httptest.NewRecorder()
	if _, ok := app.requestPrincipal(rec, httptest.NewRequest(http.MethodGet, "/", nil)); ok {
		t.Fatal("requestPrincipal reported a principal on a bare request")
	}
	var body errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusUnauthorized || body.Error.Code != apiErrorAuthenticationRequired {
		t.Fatalf("got %d %q, want 401 %q", rec.Code, body.Error.Code, apiErrorAuthenticationRequired)
	}
}

func TestCompletionTooLargeIsRequestEntityTooLarge(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t)
	status, body := recordError(t, func(w http.ResponseWriter, r *http.Request) {
		app.completionError(w, r, fmt.Errorf("complete: %w", queryapp.ErrCompletionTooLarge))
	})
	if status != http.StatusRequestEntityTooLarge || body.Error.Code != apiErrorRequestTooLarge || body.Error.Message != "SQL exceeds the completion limit." {
		t.Fatalf("got %d %+v", status, body.Error)
	}
}

func TestWorkspaceFileErrorCodes(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t)
	for _, tc := range []struct {
		err        error
		wantStatus int
		wantCode   string
	}{
		{files.ErrStorageBackendUnavailable, http.StatusServiceUnavailable, apiErrorFileStorageUnavailable},
		{files.ErrPreconditionRequired, http.StatusPreconditionRequired, apiErrorPreconditionRequired},
	} {
		status, body := recordError(t, func(w http.ResponseWriter, r *http.Request) { app.workspaceFileError(w, r, tc.err) })
		if status != tc.wantStatus || body.Error.Code != tc.wantCode {
			t.Fatalf("%v: got %d %q, want %d %q", tc.err, status, body.Error.Code, tc.wantStatus, tc.wantCode)
		}
	}
}

func TestForbiddenServiceErrorLogsAccessDenied(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	app := newTestApplication(t)
	app.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	status, _ := recordError(t, func(w http.ResponseWriter, r *http.Request) { app.serviceError(w, r, access.ErrForbidden) })
	if status != http.StatusForbidden {
		t.Fatalf("status = %d", status)
	}
	rec := findLog(logRecords(t, &logs), "access denied")
	if rec == nil || rec["level"] != "WARN" {
		t.Fatalf("no access denied warning in %s", logs.String())
	}
}

func TestCatalogConnectionConflictsHaveDistinctCodes(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t)
	for err, code := range map[error]string{
		catalog.ErrConnectionChanged: "connection_changed",
		catalog.ErrActiveSessions:    "connection_active_sessions",
	} {
		status, body := recordError(t, func(w http.ResponseWriter, r *http.Request) {
			app.catalogError(w, r, fmt.Errorf("update: %w", err))
		})
		if status != http.StatusConflict || body.Error.Code != code || body.Error.Message == "" {
			t.Fatalf("%v: status = %d, error = %+v, want 409 %s", err, status, body.Error, code)
		}
	}
}
