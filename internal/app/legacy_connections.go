package app

import (
	"context"
	"log/slog"

	"github.com/sqlwarden/internal/credentials"
)

// legacyConverter converts legacy connection rows to the structured format.
type legacyConverter interface {
	ConvertLegacy(ctx context.Context) (credentials.ConversionReport, error)
}

// convertLegacyConnections converts legacy connection rows before the process
// serves. It never fails startup: rows it cannot read stay in the legacy
// format, are reported to users as needing re-entry, and are retried on the
// next start.
func convertLegacyConnections(ctx context.Context, logger *slog.Logger, converter legacyConverter) {
	report, err := converter.ConvertLegacy(ctx)
	if err != nil {
		logger.ErrorContext(ctx, "legacy connection conversion stopped; remaining legacy connections need re-entry until the next start",
			slog.Int("converted", report.Converted), slog.String("error", err.Error()))
		return
	}
	if report.Converted > 0 || report.Skipped > 0 {
		logger.InfoContext(ctx, "legacy connections converted",
			slog.Int("converted", report.Converted), slog.Int("converted_elsewhere", report.Skipped))
	}
	if len(report.NeedsReentry) > 0 {
		logger.WarnContext(ctx, "legacy connections could not be converted and need re-entry; configure the previous encryption key if one was rotated out",
			slog.Int("count", len(report.NeedsReentry)), slog.Any("connection_ids", report.NeedsReentry))
	}
}
