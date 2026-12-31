package cockroachdb

import (
	"context"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/engines/postgres"
)

// ClassifyManualCommit implements [transaction.ManualCommitSession].
func (*driver) ClassifyManualCommit(ctx context.Context, sql string) (classifier.Result, error) {
	return postgres.ClassifyBasicManualStatement(ctx, sql)
}
