package sqlite

import (
	"context"
	"errors"

	"github.com/rqlite/sql"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.AutoCommitSession = (*sqliteDriver)(nil)

var errNotAutoCommit = errors.New("sqlite: pinned connection cannot auto-commit")

// PinAutoCommit implements [transaction.AutoCommitSession].
func (d *sqliteDriver) PinAutoCommit(ctx context.Context) error {
	if err := d.PinAgent(ctx); err != nil {
		return err
	}
	return d.CheckAutoCommit(ctx)
}

// CheckAutoCommit implements [transaction.AutoCommitSession]. Transaction
// control is excluded by admission; SQLite does not start an explicit
// transaction for a plain read, row change or schema change.
func (d *sqliteDriver) CheckAutoCommit(ctx context.Context) error {
	if d.pinned == nil || d.InTransaction() {
		return errNotAutoCommit
	}
	var readOnly bool
	if err := d.pinned.QueryRowContext(ctx, "PRAGMA query_only").Scan(&readOnly); err != nil {
		return err
	}
	if readOnly {
		return errNotAutoCommit
	}
	return nil
}

// ClassifyAutoCommit implements [transaction.AutoCommitSession]. Row changes
// must not return rows, since the execution path returns only an affected count.
func (d *sqliteDriver) ClassifyAutoCommit(ctx context.Context, statement string) (classifier.Result, error) {
	cl, err := d.ClassifySession(ctx, statement, false)
	if err != nil || cl.StatementCount != 1 {
		return cl, err
	}
	parsed, _, err := parseSQLite(ctx, statement)
	if err != nil {
		return classifier.Result{}, err
	}
	switch node := parsed[0].(type) {
	case *sql.InsertStatement, *sql.UpdateStatement, *sql.DeleteStatement:
		if !ordinaryChange(node) {
			cl.Kind = classifier.KindUnknown
		}
	case *sql.SelectStatement, *sql.CreateTableStatement, *sql.CreateIndexStatement, *sql.AlterTableStatement,
		*sql.DropTableStatement, *sql.DropIndexStatement:
	default:
		cl.Kind = classifier.KindUnknown
	}
	return cl, nil
}
