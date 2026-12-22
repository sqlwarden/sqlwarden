package web

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/assert"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/validator"
)

func TestReportServerError(t *testing.T) {
	t.Run("Logs error with correct details", func(t *testing.T) {
		var buf bytes.Buffer
		app := newTestApplication(t)
		app.logger = slog.New(slog.NewTextHandler(&buf, nil))

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		app.reportServerError(req, errors.New("this is a test error"))
		assert.True(t, strings.Contains(buf.String(), "level=ERROR"))
		assert.True(t, strings.Contains(buf.String(), `msg="this is a test error"`))
		assert.True(t, strings.Contains(buf.String(), "request.method=GET"))
		assert.True(t, strings.Contains(buf.String(), "request.path=/test"))
	})

	t.Run("Does not send notification email when disabled", func(t *testing.T) {
		app := newTestApplication(t)
		updateInstanceSettingsForTest(t, app, func(settings *database.InstanceSettings) { settings.ErrorNotificationEmail = "" })

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		send(t, req, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			app.serverError(w, r, errors.New("this is a test error"))
		}))
		assert.Equal(t, len(testInfra(app).Mailer.Current().SentMessages), 0)
	})

	t.Run("Sends notification email when enabled", func(t *testing.T) {
		app := newTestApplication(t)
		updateInstanceSettingsForTest(t, app, func(settings *database.InstanceSettings) { settings.ErrorNotificationEmail = "zoe@example.com" })

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		send(t, req, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			app.serverError(w, r, errors.New("this is a test error"))
		}))
		assert.Equal(t, len(testInfra(app).Mailer.Current().SentMessages), 1)
		assert.True(t, strings.Contains(testInfra(app).Mailer.Current().SentMessages[0], "To: <zoe@example.com>"))
		assert.True(t, strings.Contains(testInfra(app).Mailer.Current().SentMessages[0], "Error message: this is a test error"))
		assert.True(t, strings.Contains(testInfra(app).Mailer.Current().SentMessages[0], "Request method: GET"))
		assert.True(t, strings.Contains(testInfra(app).Mailer.Current().SentMessages[0], "Request URL: /test"))
	})
}

func TestServerError(t *testing.T) {
	t.Run("Logs error and sends a 500 response without exposing error details", func(t *testing.T) {
		var buf bytes.Buffer
		app := newTestApplication(t)
		app.logger = slog.New(slog.NewTextHandler(&buf, nil))

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		res := send(t, req, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			app.serverError(w, r, errors.New("this is a test error"))
		}))

		assert.Equal(t, res.StatusCode, http.StatusInternalServerError)
		assert.Equal(t, res.Header.Get("Content-Type"), "application/json")
		assertAPIError(t, res, apiErrorInternalServer, "The server encountered a problem and could not process your request.")

		assert.True(t, strings.Contains(buf.String(), "level=ERROR"))
		assert.True(t, strings.Contains(buf.String(), `msg="this is a test error"`))
		assert.True(t, strings.Contains(buf.String(), "request.method=GET"))
		assert.True(t, strings.Contains(buf.String(), "request.path=/test"))
	})

	t.Run("Does not send notification email when disabled", func(t *testing.T) {
		app := newTestApplication(t)
		updateInstanceSettingsForTest(t, app, func(settings *database.InstanceSettings) { settings.ErrorNotificationEmail = "" })

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		send(t, req, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			app.serverError(w, r, errors.New("this is a test error"))
		}))
		assert.Equal(t, len(testInfra(app).Mailer.Current().SentMessages), 0)
	})

	t.Run("Sends notification email when enabled", func(t *testing.T) {
		app := newTestApplication(t)
		updateInstanceSettingsForTest(t, app, func(settings *database.InstanceSettings) { settings.ErrorNotificationEmail = "zoe@example.com" })

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		send(t, req, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			app.serverError(w, r, errors.New("this is a test error"))
		}))
		assert.Equal(t, len(testInfra(app).Mailer.Current().SentMessages), 1)
		assert.True(t, strings.Contains(testInfra(app).Mailer.Current().SentMessages[0], "To: <zoe@example.com>"))
		assert.True(t, strings.Contains(testInfra(app).Mailer.Current().SentMessages[0], "Error message: this is a test error"))
		assert.True(t, strings.Contains(testInfra(app).Mailer.Current().SentMessages[0], "Request method: GET"))
		assert.True(t, strings.Contains(testInfra(app).Mailer.Current().SentMessages[0], "Request URL: /test"))
	})
}

func TestNotFound(t *testing.T) {
	t.Run("Sends a 404 response and error message", func(t *testing.T) {
		app := newTestApplication(t)

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		res := send(t, req, http.HandlerFunc(app.notFound))
		assert.Equal(t, res.StatusCode, http.StatusNotFound)
		assertAPIError(t, res, apiErrorNotFound, "The requested resource could not be found.")
	})
}

func TestMethodNotAllowed(t *testing.T) {
	t.Run("Sends a 405 response and error message", func(t *testing.T) {
		app := newTestApplication(t)

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		res := send(t, req, http.HandlerFunc(app.methodNotAllowed))
		assert.Equal(t, res.StatusCode, http.StatusMethodNotAllowed)
		assertAPIError(t, res, apiErrorMethodNotAllowed, "The GET method is not supported for this resource.")
	})
}

func TestBadRequest(t *testing.T) {
	t.Run("Sends a 400 response including the error message", func(t *testing.T) {
		app := newTestApplication(t)

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		res := send(t, req, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			app.badRequest(w, r, errors.New("This is a baaaad request."))
		}))
		assert.Equal(t, res.StatusCode, http.StatusBadRequest)
		assertAPIError(t, res, apiErrorBadRequest, "This is a baaaad request.")
	})
}

func TestFailedValidation(t *testing.T) {
	t.Run("Sends a 422 response including the validation failures", func(t *testing.T) {
		app := newTestApplication(t)

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		res := send(t, req, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var v validator.Validator
			v.AddError("This is an validation failure message")
			app.failedValidation(w, r, v)
		}))

		assert.Equal(t, res.StatusCode, http.StatusUnprocessableEntity)
		errorValue := res.BodyFields["error"].(map[string]any)
		assert.Equal(t, fmt.Sprint(errorValue["errors"]), "[This is an validation failure message]")
		assert.Equal(t, errorValue["code"], apiErrorValidationFailed)
	})
}

func TestInvalidAuthenticationToken(t *testing.T) {
	t.Run("Sends a 401 response including a WWW-Authenticate header", func(t *testing.T) {
		app := newTestApplication(t)

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		res := send(t, req, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			app.invalidAuthenticationToken(w, r)
		}))

		assert.Equal(t, res.StatusCode, http.StatusUnauthorized)
		assert.Equal(t, res.Header.Get("WWW-Authenticate"), "Bearer")
		assertAPIError(t, res, apiErrorInvalidAuthenticationToken, "Invalid authentication token.")
	})
}

func TestAuthenticationRequired(t *testing.T) {
	t.Run("Sends a 401 response including a WWW-Authenticate header", func(t *testing.T) {
		app := newTestApplication(t)

		req := newTestRequest(t, http.MethodGet, "/test", nil)

		res := send(t, req, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			app.authenticationRequired(w, r)
		}))

		assert.Equal(t, res.StatusCode, http.StatusUnauthorized)
		assert.Equal(t, res.Header.Get("WWW-Authenticate"), "Bearer")
		assertAPIError(t, res, apiErrorAuthenticationRequired, "You must be authenticated to access this resource.")
	})
}

// Statuses passed to errorMessage take their code from defaultAPIErrorCode, so
// each one needs a named code there or an explicit apiError call instead.
func TestErrorMessageStatusesHaveNamedCodes(t *testing.T) {
	t.Parallel()
	statuses := map[string]int{}
	for status := 400; status < 600; status++ {
		if text := http.StatusText(status); text != "" {
			statuses["Status"+strings.NewReplacer(" ", "", "-", "", "'", "").Replace(text)] = status
		}
	}

	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	calls := 0
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			method, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || method.Sel.Name != "errorMessage" {
				return true
			}
			calls++
			position := fset.Position(call.Pos())
			selector, ok := call.Args[2].(*ast.SelectorExpr)
			if !ok {
				t.Errorf("%s: pass an http.Status constant to errorMessage, or name the code with apiError", position)
				return true
			}
			status, known := statuses[selector.Sel.Name]
			if !known {
				t.Errorf("%s: unknown status %s", position, selector.Sel.Name)
			} else if code := defaultAPIErrorCode(status); strings.HasPrefix(code, "http_") {
				t.Errorf("%s: status %d has no named error code", position, status)
			}
			return true
		})
	}
	if calls == 0 {
		t.Fatal("found no errorMessage calls")
	}
}
