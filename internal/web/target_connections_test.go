package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"testing"

	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/settings"
)

// targetDenials pairs every target policy rejection with the message users
// read for it.
var targetDenials = []struct {
	name    string
	err     error
	message string
}{
	{"sqlite file", fmt.Errorf("open: %w", settings.ErrSQLiteFileTargetDisabled), "SQLite file connections are disabled for this instance."},
	{"sqlite in-memory", settings.ErrSQLiteInMemoryTargetDisabled, "In-memory SQLite connections are disabled for this instance."},
	{"unsupported driver", settings.ErrUnsupportedDriver, "This database type is not supported."},
	{"settings unavailable", fmt.Errorf("%w: instance settings unavailable", settings.ErrTargetDenied), "This database type is not supported."},
}

func TestCatalogErrorReportsTargetDenialOnDriverField(t *testing.T) {
	t.Parallel()
	app := newTestApplication(t)
	for _, tt := range targetDenials {
		t.Run(tt.name, func(t *testing.T) {
			status, body := recordError(t, func(w http.ResponseWriter, r *http.Request) { app.catalogError(w, r, tt.err) })
			if status != http.StatusUnprocessableEntity || body.Error.Code != apiErrorValidationFailed || body.Error.Message != tt.message {
				t.Fatalf("got %d %+v, want 422 %q", status, body.Error, tt.message)
			}
			if len(body.Error.FieldErrors) != 1 || body.Error.FieldErrors["driver"] != tt.message {
				t.Fatalf("field_errors = %v, want only driver = %q", body.Error.FieldErrors, tt.message)
			}
		})
	}
}

// switchableOpenRuntime fails Open with the error err points to.
type switchableOpenRuntime struct {
	execution.Runtime
	err *error
}

func (r switchableOpenRuntime) Open(context.Context, execution.OpenRequest) (execution.SessionInfo, error) {
	return execution.SessionInfo{}, *r.err
}

func TestConnectFailureResponsesAndLogCategories(t *testing.T) {
	const password = "connect-category-secret"
	var (
		logs    bytes.Buffer
		openErr error
	)
	app, org, ws, tok := setupWorkspaceOwnerWith(t, testAppOptions{
		logger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		runtime: func(rt execution.Runtime) execution.Runtime {
			return switchableOpenRuntime{Runtime: rt, err: &openErr}
		},
	})
	envID := defaultEnvironmentID(t, app, ws.ID)
	connID := createPostgresConnectionWithPassword(t, app, org.Slug, ws.ID, envID, tok, password)
	connect := func(t *testing.T, err error) testResponse {
		t.Helper()
		openErr = err
		logs.Reset()
		return send(t, newAuthRequest(t, http.MethodPost, orgConnectionURL(org.Slug, ws.ID, connID)+"/connect", nil, tok), app.routes())
	}

	for _, tt := range targetDenials {
		t.Run("denied "+tt.name, func(t *testing.T) {
			res := connect(t, tt.err)
			if res.StatusCode != http.StatusUnprocessableEntity || res.ErrorCode() != apiErrorValidationFailed || res.errorField("message") != tt.message {
				t.Fatalf("got %d %s, want 422 %q", res.StatusCode, res.BodyBytes, tt.message)
			}
			if findLog(logRecords(t, &logs), "database session open failed") != nil {
				t.Fatalf("a policy denial was logged as a connect failure: %s", logs.String())
			}
		})
	}

	failures := []struct {
		name         string
		err          error
		wantMessage  string
		wantCategory string
	}{
		{"refused", &execution.ConnectError{Err: errors.New("refused " + password), Driver: "postgres"}, "refused [redacted]", "target_unreachable"},
		{"timeout", &execution.ConnectError{Err: context.DeadlineExceeded, Driver: "postgres"}, "context deadline exceeded", "timeout"},
		{"cancelled", &execution.ConnectError{Err: context.Canceled, Driver: "postgres"}, "context canceled", "cancelled"},
		{"tunnel timeout", &execution.TunnelError{Err: context.DeadlineExceeded, Driver: "postgres"}, "ssh tunnel: context deadline exceeded", "timeout"},
	}
	for _, tt := range failures {
		t.Run(tt.name, func(t *testing.T) {
			res := connect(t, tt.err)
			if res.StatusCode != http.StatusUnprocessableEntity || res.ErrorCode() != apiErrorValidationFailed || res.errorField("message") != tt.wantMessage {
				t.Fatalf("got %d %s, want 422 %q", res.StatusCode, res.BodyBytes, tt.wantMessage)
			}
			rec := findLog(logRecords(t, &logs), "database session open failed")
			if rec == nil || rec["error_category"] != tt.wantCategory || rec["driver"] != "postgres" {
				t.Fatalf("log record = %v, want category %q", rec, tt.wantCategory)
			}
		})
	}
}

func TestTargetPolicySQLiteFilePolicy(t *testing.T) { //nolint:funlen // declarative policy table
	t.Parallel()

	tests := []struct {
		name       string
		configure  func(*testing.T, *application)
		driverName string
		dsn        string
		wantErr    bool
		wantErrIs  error
	}{
		{
			name:       "default instance allows sqlite file targets",
			driverName: "sqlite",
			dsn:        "/tmp/customer.db",
		},
		{
			name: "disabled instance rejects sqlite file targets",
			configure: func(t *testing.T, app *application) {
				updateInstanceSettingsForTest(t, app, func(settings *database.InstanceSettings) {
					settings.SQLiteLocalTargetsEnabled = false
				})
			},
			driverName: "sqlite",
			dsn:        "/tmp/customer.db",
			wantErr:    true,
			wantErrIs:  settings.ErrSQLiteFileTargetDisabled,
		},
		{
			name: "in-memory sqlite targets allowed when file targets are disabled",
			configure: func(t *testing.T, app *application) {
				updateInstanceSettingsForTest(t, app, func(settings *database.InstanceSettings) {
					settings.SQLiteLocalTargetsEnabled = false
				})
			},
			driverName: "sqlite",
			dsn:        ":memory:",
		},
		{
			name:       "in-memory sqlite targets are allowed when enabled",
			driverName: "sqlite",
			dsn:        ":memory:",
		},
		{
			name:       "shared in-memory sqlite targets are allowed when enabled",
			driverName: "sqlite",
			dsn:        "file::memory:?cache=shared",
		},
		{
			name: "disabled instance rejects in-memory sqlite targets",
			configure: func(t *testing.T, app *application) {
				updateInstanceSettingsForTest(t, app, func(settings *database.InstanceSettings) {
					settings.SQLiteInMemoryTargetsEnabled = false
				})
			},
			driverName: "sqlite",
			dsn:        ":memory:",
			wantErr:    true,
			wantErrIs:  settings.ErrSQLiteInMemoryTargetDisabled,
		},
		{
			name: "disabled instance rejects shared in-memory sqlite targets",
			configure: func(t *testing.T, app *application) {
				updateInstanceSettingsForTest(t, app, func(settings *database.InstanceSettings) {
					settings.SQLiteInMemoryTargetsEnabled = false
				})
			},
			driverName: "sqlite",
			dsn:        "file::memory:?cache=shared",
			wantErr:    true,
			wantErrIs:  settings.ErrSQLiteInMemoryTargetDisabled,
		},
		{
			name: "file targets still allowed when in-memory targets are disabled",
			configure: func(t *testing.T, app *application) {
				updateInstanceSettingsForTest(t, app, func(settings *database.InstanceSettings) {
					settings.SQLiteInMemoryTargetsEnabled = false
				})
			},
			driverName: "sqlite",
			dsn:        "/tmp/customer.db",
		},
		{
			name:       "non-sqlite registered drivers are unaffected",
			driverName: "postgres",
			dsn:        "host=localhost user=test dbname=test",
		},
		{
			name:       "unknown driver remains unsupported",
			driverName: "db2",
			dsn:        "example",
			wantErr:    true,
			wantErrIs:  settings.ErrUnsupportedDriver,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app := newTestApp(t)
			if tt.configure != nil {
				tt.configure(t, app)
			}

			err := settings.NewTargetPolicy(testDB(app)).Check(context.Background(), tt.driverName, tt.dsn)
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("target policy returned error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("target policy returned nil error")
			}
			if tt.wantErrIs != nil && !errors.Is(err, tt.wantErrIs) {
				t.Fatalf("target policy error = %v, want %v", err, tt.wantErrIs)
			}
		})
	}
}
