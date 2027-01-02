package cockroachdb

import (
	"context"
	"fmt"

	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.SavepointController = (*driver)(nil)

// keepOpenBeforeDDL turns autocommit_before_ddl off until the transaction ends.
// Selecting from pg_settings changes nothing on a version without the setting,
// where naming it directly would abort the transaction.
const keepOpenBeforeDDL = "SELECT pg_catalog.set_config(name, 'off', true) FROM pg_catalog.pg_settings WHERE name = 'autocommit_before_ddl'"

// BeginTx implements [transaction.Controller]. While autocommit_before_ddl is
// on, the default in CockroachDB 25.4, the target commits the transaction
// before a schema change. BeginTx turns it off for this transaction only, so a
// schema change joins the transaction or fails. If that is not possible, BeginTx
// fails and leaves no transaction open.
func (d *driver) BeginTx(ctx context.Context) error {
	if d.manual != nil {
		return d.beginManual(ctx)
	}
	if err := d.Driver.BeginTx(ctx); err != nil {
		return err
	}
	if _, err := d.Execute(ctx, keepOpenBeforeDDL); err != nil {
		_ = d.Rollback(context.WithoutCancel(ctx))
		return fmt.Errorf("cockroachdb: begin tx: %w", err)
	}
	return nil
}
