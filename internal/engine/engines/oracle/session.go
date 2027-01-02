package oracle

import (
	"context"
	"errors"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.ReadOnlySessionPreflight = (*oracleDriver)(nil)

var errReadSessionUnsettled = errors.New("oracle: protected session cleanup unconfirmed")

// RequiresReadOnlySessionPreflight implements [transaction.ReadOnlySessionPreflight].
func (*oracleDriver) RequiresReadOnlySessionPreflight() {}

// PinAgent implements [transaction.ReadOnlySession].
func (d *oracleDriver) PinAgent(ctx context.Context) error {
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	d.pinned = conn
	return d.ReleaseLocks(ctx)
}

// ReleaseLocks implements [transaction.ReadOnlySession]. Oracle cannot release
// arbitrary user locks by session, so a held lock ends the database session.
func (d *oracleDriver) ReleaseLocks(ctx context.Context) error {
	if d.pinned == nil || d.InTransaction() {
		return errReadSessionUnsettled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	stmt, finish := d.StatementContext(ctx)
	var idle int
	err := d.pinned.QueryRowContext(stmt, `SELECT CASE WHEN SYS.DBMS_TRANSACTION.LOCAL_TRANSACTION_ID IS NULL
		AND NOT EXISTS (SELECT 1 FROM SYS.V_$LOCK WHERE SID = TO_NUMBER(SYS_CONTEXT('USERENV', 'SID'))
		AND TYPE = 'UL' AND LMODE > 0) THEN 1 ELSE 0 END FROM SYS.DUAL`).Scan(&idle)
	confirmed := finish()
	if err != nil {
		return err
	}
	if !confirmed || idle != 1 {
		return errReadSessionUnsettled
	}
	return nil
}

// ClassifySession implements [transaction.ReadOnlySession].
func (d *oracleDriver) ClassifySession(ctx context.Context, sql string, manual bool) (classifier.Result, error) {
	if manual {
		return classifier.Result{Kind: classifier.KindUnknown}, nil
	}
	cl, err := d.ClassifyAutoCommit(ctx, sql)
	if cl.Kind != classifier.KindDQL {
		cl.Kind = classifier.KindUnknown
	}
	return cl, err
}
