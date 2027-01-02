package oracle

import (
	"context"
	"database/sql"
	"errors"

	"github.com/sqlwarden/internal/engine"
)

// ReadOnly implements [engine.ReadOnlyDriver].
func (d *oracleDriver) ReadOnly() (engine.ReadOnlyQueries, error) {
	if d.InTransaction() {
		return nil, engine.ErrReadOnlyTransactionOpen
	}
	return engine.SQLReadOnly{Classifier: d, PrepareReadOnly: d.prepareReadOnly, IsViolation: func(err error) bool {
		// A change of the transaction mode, a change of a table or a locking
		// read, a change inside a function, and a commit, rollback or DDL inside
		// a function.
		return hasOracleCode(err, 1453, 1456, 14551, 14552)
	}}, nil
}

// prepareReadOnly starts the read-only mode with a statement, because go-ora
// refuses the transaction option for it.
func (d *oracleDriver) prepareReadOnly(ctx context.Context, query string) (stmt *sql.Stmt, finish func() error, err error) {
	conn, pinned := ctx.Value(pinnedConnKey{}).(*sql.Conn)
	if d.pinned != nil {
		conn, pinned = d.pinned, true
	}
	if !pinned {
		if conn, err = d.db.Conn(ctx); err != nil {
			return nil, nil, errors.Join(engine.ErrStatementProtection, err)
		}
	}
	var tx *sql.Tx
	w, err := wireOf(conn)
	if err == nil {
		tx, err = conn.BeginTx(context.WithoutCancel(ctx), nil)
	}
	if err != nil {
		if !pinned {
			_ = conn.Close()
		}
		return nil, nil, errors.Join(engine.ErrStatementProtection, err)
	}
	finish = func() error {
		stopBreaks(ctx)
		// go-ora has no time limit for a rollback. A done context starts ours.
		started, start := context.WithCancel(context.Background())
		start()
		answered := w.closeUnanswered(started, answerTimeout)
		err := tx.Rollback()
		answered()
		if err != nil {
			w.giveUp()
		}
		if !pinned {
			_ = conn.Close()
		}
		return err
	}
	if _, err = tx.ExecContext(ctx, "SET TRANSACTION READ ONLY"); err != nil {
		err = errors.Join(engine.ErrStatementProtection, err)
	} else {
		// The rollback closes the statement.
		stmt, err = tx.PrepareContext(ctx, trimTrailingSemicolon(query))
	}
	if err != nil {
		_ = finish()
		return nil, nil, err
	}
	return stmt, finish, nil
}
