package cockroachdb

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/engines/postgres"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.ReadOnlySession = (*driver)(nil)

var errTransactionLeft = errors.New("cockroachdb: a transaction is still open")

// PinAgent implements [transaction.ReadOnlySession].
func (d *driver) PinAgent(ctx context.Context) error {
	if err := postgres.PinSession(ctx, &d.Driver); err != nil {
		return err
	}
	return d.settle(ctx)
}

// ReleaseLocks implements [transaction.ReadOnlySession]. CockroachDB has no
// advisory locks: its unlock functions do nothing, so they would prove nothing.
// The end of the transaction releases everything else.
func (d *driver) ReleaseLocks(ctx context.Context) error {
	return d.settle(ctx)
}

// settle prepares the pinned connection for the next read, or fails. The target
// must report that no transaction is open. SHOW TRANSACTION STATUS cannot tell:
// it also counts the implicit transaction that it runs in itself.
//
// Since 25.1, CockroachDB by default commits an open transaction before a schema
// change and runs the change outside it, even if that transaction is read-only.
// With autocommit_before_ddl off, the read-only transaction refuses the change.
// A read can turn the setting on again. A version without the setting always
// refuses the change.
func (d *driver) settle(ctx context.Context) error {
	rs, err := d.QueryWithOptions(ctx, "SHOW transaction_status", cursor.ScanOptions{})
	if err != nil {
		return err
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].Text != "NoTxn" {
		return errTransactionLeft
	}
	_, err = d.Execute(ctx, "SELECT pg_catalog.set_config(name, 'off', false) FROM pg_catalog.pg_settings WHERE name = 'autocommit_before_ddl'")
	return err
}

// ClassifySession implements [transaction.ReadOnlySession]. It admits nothing in
// manual commit mode, which these sessions do not support.
func (d *driver) ClassifySession(ctx context.Context, sql string, manual bool) (classifier.Result, error) {
	if manual {
		return classifier.Result{Kind: classifier.KindUnknown}, nil
	}
	return postgres.ClassifySession(ctx, &d.Driver, sql, false)
}
