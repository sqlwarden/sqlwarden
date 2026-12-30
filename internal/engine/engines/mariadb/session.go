package mariadb

import (
	"context"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/engines/mysql"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.ReadOnlySession = (*driver)(nil)

// PinAgent implements [transaction.ReadOnlySession].
func (d *driver) PinAgent(ctx context.Context) error {
	return mysql.PinSession(ctx, &d.Driver)
}

// ReleaseLocks implements [transaction.ReadOnlySession]. A function that a read
// calls can set completion_type, and the ROLLBACK that ends the read then opens
// another transaction. The explicit NO CHAIN ends that one too.
func (d *driver) ReleaseLocks(ctx context.Context) error {
	if _, err := d.Execute(ctx, "ROLLBACK AND NO CHAIN NO RELEASE"); err != nil {
		return err
	}
	_, err := d.Execute(ctx, "SELECT RELEASE_ALL_LOCKS()")
	return err
}

// ClassifySession implements [transaction.ReadOnlySession]. It admits nothing in
// manual commit mode, which these sessions do not support.
func (d *driver) ClassifySession(ctx context.Context, sql string, manual bool) (classifier.Result, error) {
	if manual {
		return classifier.Result{Kind: classifier.KindUnknown}, nil
	}
	return mysql.ClassifySession(ctx, &d.Driver, sql, false)
}
