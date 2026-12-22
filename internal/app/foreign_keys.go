package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/sqlwarden/internal/database"
)

// reportForeignKeyViolations logs how many metadata rows reference a missing
// parent row, by table. It repairs nothing and never stops startup.
func reportForeignKeyViolations(ctx context.Context, logger *slog.Logger, db *database.DB) {
	startedAt := time.Now()
	violations, err := db.ForeignKeyViolations(ctx)
	duration := slog.Int64("duration_ms", time.Since(startedAt).Milliseconds())
	if err != nil {
		logger.Warn("metadata foreign key check failed", "error", err, duration)
		return
	}
	if len(violations) == 0 {
		logger.Debug("metadata foreign key check found no violations", duration)
		return
	}
	var total int64
	tables := make([]any, 0, len(violations))
	for _, violation := range violations {
		total += violation.Rows
		tables = append(tables, slog.Int64(violation.Table, violation.Rows))
	}
	logger.Warn("metadata rows reference missing records; nothing was changed",
		"rows", total, slog.Group("rows_by_table", tables...), duration)
}
