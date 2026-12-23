package app

import (
	"context"
	"log/slog"

	"github.com/sqlwarden/internal/database"
)

// reportOwnerLevelCustomRoles logs the custom roles that hold a permission only
// the builtin owner role can be given. It changes nothing and never stops
// startup.
func reportOwnerLevelCustomRoles(ctx context.Context, logger *slog.Logger, db *database.DB) {
	roles, err := db.ListOwnerLevelCustomRoles(ctx)
	if err != nil {
		logger.Warn("check for custom roles with owner-level permissions failed", "error", err)
		return
	}
	if len(roles) == 0 {
		return
	}
	logger.Warn("custom roles can delete their organization or transfer its ownership; they keep working but cannot be assigned to anyone else",
		"roles", roles,
		"action", "give the built-in Owner role to those who need these permissions, then remove the permissions from the custom role or delete it")
}
