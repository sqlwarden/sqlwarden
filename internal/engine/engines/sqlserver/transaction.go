package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.SavepointController = (*Driver)(nil)

var errAlreadyInTransaction = errors.New("transaction already open")

// errNoTransaction is the number of the server's error for a ROLLBACK without
// a transaction.
const errNoTransaction = 3903

// BeginTx implements [transaction.Controller]. Beginning a second transaction
// is an error.
func (d *Driver) BeginTx(ctx context.Context) error {
	if d.currentTx != nil {
		return fmt.Errorf("sqlserver: begin tx: %w", errAlreadyInTransaction)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sqlserver: begin tx: %w", err)
	}
	d.currentTx = tx
	d.xactAbort = false
	return nil
}

// Commit implements [transaction.Controller].
func (d *Driver) Commit(ctx context.Context) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	err := d.currentTx.Commit()
	d.currentTx = nil
	if err != nil {
		return fmt.Errorf("sqlserver: commit: %w", err)
	}
	return nil
}

// Rollback implements [transaction.Controller].
func (d *Driver) Rollback(ctx context.Context) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	err := d.currentTx.Rollback()
	d.currentTx = nil
	var serverErr mssql.Error
	if errors.As(err, &serverErr) && serverErr.Number == errNoTransaction {
		return nil // the server has already rolled it back
	}
	if err != nil {
		return fmt.Errorf("sqlserver: rollback: %w", err)
	}
	return nil
}

// InTransaction implements [transaction.Controller].
func (d *Driver) InTransaction() bool {
	return d.currentTx != nil
}

// Savepoint uses T-SQL's SAVE TRANSACTION, not the SAVEPOINT keyword
// mysql/postgres use. It also reads the user's XACT_ABORT setting, which decides
// what stopping the statement after the savepoint does to the transaction.
func (d *Driver) Savepoint(ctx context.Context, name string) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	// name always comes from transaction.NewSavepointName, never user input.
	rows, err := d.currentTx.QueryContext(ctx, "SELECT @@OPTIONS & 16384; SAVE TRANSACTION ["+name+"]")
	if err != nil {
		return fmt.Errorf("sqlserver: savepoint: %w", err)
	}
	defer func() { _ = rows.Close() }()
	// A setting such as SHOWPLAN_XML replaces the answer. Without an answer the
	// transaction is treated as one that a stop would abort.
	d.xactAbort = true
	for more := true; more; more = rows.NextResultSet() {
		for rows.Next() {
			var option sql.NullInt64
			if rows.Scan(&option) == nil && option.Valid {
				d.xactAbort = option.Int64 != 0
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sqlserver: savepoint: %w", err)
	}
	return nil
}

// RollbackToSavepoint uses T-SQL's ROLLBACK TRANSACTION <savepoint name>,
// not ROLLBACK TO SAVEPOINT.
func (d *Driver) RollbackToSavepoint(ctx context.Context, name string) error {
	if d.currentTx == nil {
		return transaction.ErrNoOpenTransaction
	}
	if _, err := d.currentTx.ExecContext(ctx, "ROLLBACK TRANSACTION ["+name+"]"); err != nil {
		return fmt.Errorf("sqlserver: rollback to savepoint: %w", err)
	}
	return nil
}
