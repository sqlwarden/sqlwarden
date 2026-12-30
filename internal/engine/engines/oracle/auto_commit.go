package oracle

import (
	"context"
	"database/sql"
	"errors"

	"github.com/bytebase/omni/oracle/ast"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.AutoCommitSession = (*oracleDriver)(nil)

var errNotAutoCommit = errors.New("oracle: pinned connection has an open transaction")

// PinAutoCommit implements [transaction.AutoCommitSession].
func (d *oracleDriver) PinAutoCommit(ctx context.Context) error {
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	d.pinned = conn
	return d.CheckAutoCommit(ctx)
}

// CheckAutoCommit implements [transaction.AutoCommitSession]. The SQL function
// does not start a transaction or commit one, unlike a PL/SQL call made with
// go-ora's auto-commit flag.
func (d *oracleDriver) CheckAutoCommit(ctx context.Context) error {
	if d.pinned == nil || d.InTransaction() {
		return errNotAutoCommit
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	stmtCtx, stopped := d.StatementContext(ctx)
	var id sql.NullString
	err := d.pinned.QueryRowContext(stmtCtx, "SELECT DBMS_TRANSACTION.LOCAL_TRANSACTION_ID FROM DUAL").Scan(&id)
	confirmed := stopped()
	if err != nil {
		return err
	}
	if id.Valid || !confirmed {
		return errNotAutoCommit
	}
	return nil
}

// ClassifyAutoCommit implements [transaction.AutoCommitSession]. It does not
// admit PL/SQL or procedure calls, or statements that set session state.
func (d *oracleDriver) ClassifyAutoCommit(ctx context.Context, statement string) (classifier.Result, error) {
	cl, err := d.Classify(ctx, classifier.Request{SQL: statement, AgentChange: true})
	if err != nil || cl.StatementCount != 1 {
		return cl, err
	}
	parsed, _, err := parseOracle(ctx, statement)
	if err != nil {
		return classifier.Result{}, err
	}
	switch parsed[0].AST.(type) {
	case *ast.SelectStmt, *ast.InsertStmt, *ast.UpdateStmt, *ast.DeleteStmt, *ast.CreateTableStmt, *ast.AlterTableStmt, *ast.DropStmt:
	default:
		cl.Kind = classifier.KindUnknown
	}
	return cl, nil
}
