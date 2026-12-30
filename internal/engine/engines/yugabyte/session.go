package yugabyte

import (
	"context"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/engines/postgres"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.ReadOnlySession = (*driver)(nil)

// PinAgent implements [transaction.ReadOnlySession].
func (d *driver) PinAgent(ctx context.Context) error {
	if err := postgres.PinSession(ctx, &d.Driver); err != nil {
		return err
	}
	return d.ReleaseLocks(ctx)
}

// ReleaseLocks implements [transaction.ReadOnlySession].
func (d *driver) ReleaseLocks(ctx context.Context) error {
	return postgres.CheckPinnedIdleAndReleaseLocks(ctx, &d.Driver)
}

// ClassifySession implements [transaction.ReadOnlySession].
func (d *driver) ClassifySession(ctx context.Context, sql string, manual bool) (classifier.Result, error) {
	if manual {
		return classifier.Result{Kind: classifier.KindUnknown}, nil
	}
	cl, err := postgres.ClassifySession(ctx, &d.Driver, sql, false)
	if cl.Kind != classifier.KindDQL {
		cl.Kind = classifier.KindUnknown
	}
	return cl, err
}
