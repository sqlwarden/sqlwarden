package database

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sqlwarden/internal/platform/observability"
	"github.com/uptrace/bun"
)

// slowQueryDetectorHook is a [bun.QueryHook] that detects slow queries and logs them.
// Slow queries are defined as queries that take longer than a specified threshold in milliseconds to execute.
type slowQueryDetectorHook struct {
	threshold int64        // threshold in milliseconds
	logger    *slog.Logger // logger to use for logging slow queries
}

// AfterQuery implements [bun.QueryHook].
func (s *slowQueryDetectorHook) AfterQuery(ctx context.Context, event *bun.QueryEvent) {
	duration := time.Since(event.StartTime)
	if duration.Milliseconds() <= s.threshold {
		return
	}

	attrs := []slog.Attr{
		slog.String("duration", duration.String()),
		slog.String("operation", slowQueryOperation(event)),
	}
	// GetTableName can render a TableExpr with bound values.
	model, ok := event.Model.(bun.TableModel)
	if !ok && event.IQuery != nil {
		model, ok = event.IQuery.GetModel().(bun.TableModel)
	}
	if ok && model.Table() != nil && model.Table().Name != "" {
		attrs = append(attrs, slog.String("table", model.Table().Name))
	}
	if requestID := observability.RequestID(ctx); requestID != "" {
		attrs = append(attrs, slog.String("request_id", requestID))
	}
	s.logger.LogAttrs(ctx, slog.LevelWarn, "slow query detected", attrs...)
}

func slowQueryOperation(event *bun.QueryEvent) string {
	op := event.Operation()
	if event.IQuery != nil {
		return op
	}
	// For raw SQL, Bun can return the first 16 bytes of the statement.
	switch strings.ToUpper(op) {
	case "SELECT", "INSERT", "UPDATE", "DELETE", "MERGE", "WITH", "VALUES", "EXPLAIN",
		"CREATE", "ALTER", "DROP", "TRUNCATE", "BEGIN", "COMMIT", "ROLLBACK", "SET", "PRAGMA":
		return op
	}
	return "UNKNOWN"
}

// BeforeQuery implements [bun.QueryHook].
func (s *slowQueryDetectorHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	return ctx
}

var _ bun.QueryHook = (*slowQueryDetectorHook)(nil) // enforce that slowQueryDetectorHook implements bun.QueryHook

// debugQueryLoggerHook is a [bun.QueryHook] that logs all queries for debugging purposes.
type debugQueryLoggerHook struct {
	logger  *slog.Logger // logger to use for logging queries
	enabled *atomic.Bool
}

// AfterQuery implements [bun.QueryHook].
func (d *debugQueryLoggerHook) AfterQuery(ctx context.Context, event *bun.QueryEvent) {
	if d.enabled != nil && !d.enabled.Load() {
		return
	}
	var rowsAffected int64
	if event.Result != nil {
		rowsAffected, _ = event.Result.RowsAffected()
	}

	attrs := []slog.Attr{
		slog.String("duration", time.Since(event.StartTime).String()),
		slog.String("query", traceQuery(event)),
		slog.Int64("rows_affected", rowsAffected),
	}
	if requestID := observability.RequestID(ctx); requestID != "" {
		attrs = append(attrs, slog.String("request_id", requestID))
	}
	if event.Err != nil {
		attrs = append(attrs, slog.Any("error", event.Err))
	}
	d.logger.LogAttrs(ctx, slog.LevelDebug, "executed query", attrs...)
}

// BeforeQuery implements [bun.QueryHook].
func (d *debugQueryLoggerHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	return ctx
}

var _ bun.QueryHook = (*debugQueryLoggerHook)(nil) // enforce that debugQueryLoggerHook implements bun.QueryHook

// traceQuery returns SQL including bound values only for opt-in debug tracing.
func traceQuery(event *bun.QueryEvent) string {
	if event.Query != "" {
		return event.Query
	}
	return event.QueryTemplate
}
