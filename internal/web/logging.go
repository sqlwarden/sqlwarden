package web

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/sqlwarden/internal/web/response"
)

const requestIDHeader = "X-Request-ID"

type requestLogContext struct {
	RequestID     string
	AccountID     int64
	AuthSessionID string
	OrgID         int64
	OrgSlug       string
	WorkspaceID   int64
	EnvironmentID int64
	ConnectionID  int64
}

func accessLogLevel(status int) slog.Level {
	switch {
	case status >= http.StatusInternalServerError:
		return slog.LevelError
	case status >= http.StatusBadRequest:
		return slog.LevelWarn
	default:
		return slog.LevelInfo
	}
}

func (app *application) requestAttrs(r *http.Request) []slog.Attr {
	meta := contextGetRequestLogContext(r)
	attrs := []slog.Attr{
		slog.String("method", r.Method),
		slog.String("path", requestPath(r)),
		slog.String("proto", r.Proto),
		slog.String("remote_ip", app.clientIP(r)),
	}
	if route := routePattern(r); route != "" {
		attrs = append(attrs, slog.String("route", route))
	}
	if meta != nil && meta.RequestID != "" {
		attrs = append(attrs, slog.String("id", meta.RequestID))
	}
	if ua := r.UserAgent(); ua != "" {
		attrs = append(attrs, slog.String("user_agent", ua))
	}
	return attrs
}

func resourceAttrs(r *http.Request) []slog.Attr {
	meta := contextGetRequestLogContext(r)
	if meta == nil {
		return nil
	}

	attrs := make([]slog.Attr, 0, 8)
	if meta.AccountID != 0 {
		attrs = append(attrs, slog.Int64("account_id", meta.AccountID))
	}
	if meta.AuthSessionID != "" {
		attrs = append(attrs, slog.String("auth_session_id", meta.AuthSessionID))
	}
	if meta.OrgID != 0 {
		attrs = append(attrs, slog.Int64("org_id", meta.OrgID))
	}
	if meta.OrgSlug != "" {
		attrs = append(attrs, slog.String("org_slug", meta.OrgSlug))
	}
	if meta.WorkspaceID != 0 {
		attrs = append(attrs, slog.Int64("workspace_id", meta.WorkspaceID))
	}
	if meta.EnvironmentID != 0 {
		attrs = append(attrs, slog.Int64("environment_id", meta.EnvironmentID))
	}
	if meta.ConnectionID != 0 {
		attrs = append(attrs, slog.Int64("connection_id", meta.ConnectionID))
	}
	return attrs
}

func (app *application) accessLogAttrs(r *http.Request, mw *response.MetricsResponseWriter, duration time.Duration) []slog.Attr {
	return []slog.Attr{
		slog.Group("request", attrsToAny(app.requestAttrs(r))...),
		slog.Group("response",
			slog.Int("status", mw.StatusCode),
			slog.Int("size", mw.BytesCount),
			slog.Int64("duration_ms", duration.Milliseconds()),
		),
		slog.Group("resource", attrsToAny(resourceAttrs(r))...),
	}
}

// logInfo records a successful domain event with the same request/resource
// correlation fields used by access and error logs.
func (app *application) logInfo(r *http.Request, message string, attrs ...slog.Attr) {
	if app.logger == nil {
		return
	}
	base := []slog.Attr{
		slog.Group("request", attrsToAny(app.requestAttrs(r))...),
		slog.Group("resource", attrsToAny(resourceAttrs(r))...),
	}
	base = append(base, attrs...)
	app.logger.LogAttrs(r.Context(), slog.LevelInfo, message, base...)
}

// logDebug records low-volume diagnostic events with request/resource
// correlation. Use this for capability resolution, cache decisions, and other
// read-only paths that are useful during troubleshooting but too noisy for info.
func (app *application) logDebug(r *http.Request, message string, attrs ...slog.Attr) {
	if app.logger == nil {
		return
	}
	base := []slog.Attr{
		slog.Group("request", attrsToAny(app.requestAttrs(r))...),
		slog.Group("resource", attrsToAny(resourceAttrs(r))...),
	}
	base = append(base, attrs...)
	app.logger.LogAttrs(r.Context(), slog.LevelDebug, message, base...)
}

// logWarn records a high-signal blocked or degraded domain event with request
// correlation. Routine 4xx responses are still covered by access logs.
func (app *application) logWarn(r *http.Request, message string, attrs ...slog.Attr) {
	if app.logger == nil {
		return
	}
	base := []slog.Attr{
		slog.Group("request", attrsToAny(app.requestAttrs(r))...),
		slog.Group("resource", attrsToAny(resourceAttrs(r))...),
	}
	base = append(base, attrs...)
	app.logger.LogAttrs(r.Context(), slog.LevelWarn, message, base...)
}

func attrsToAny(attrs []slog.Attr) []any {
	out := make([]any, 0, len(attrs))
	for _, attr := range attrs {
		out = append(out, attr)
	}
	return out
}

func requestPath(r *http.Request) string {
	if r.URL == nil {
		return ""
	}
	path := r.URL.EscapedPath()
	if path == "" {
		return "/"
	}
	if rest, ok := strings.CutPrefix(path, "/api/v1/invitations/"); ok {
		return redactPathSegment(path, rest)
	}
	// A caller can paste the secret in place of the token ID.
	if rest, ok := strings.CutPrefix(path, "/api/v1/account/tokens/"); ok && rest != "" {
		return redactPathSegment(path, rest)
	}
	if orgPath, ok := strings.CutPrefix(path, "/api/v1/orgs/"); ok {
		_, resource, _ := strings.Cut(orgPath, "/")
		if rest, ok := strings.CutPrefix(resource, "tokens/"); ok && rest != "" {
			return redactPathSegment(path, rest)
		}
	}
	return path
}

func redactPathSegment(path, rest string) string {
	segment, _, _ := strings.Cut(rest, "/")
	return strings.TrimSuffix(path, rest) + "[redacted]" + rest[len(segment):]
}

func routePattern(r *http.Request) string {
	routeCtx := chi.RouteContext(r.Context())
	if routeCtx == nil {
		return ""
	}
	return routeCtx.RoutePattern()
}
