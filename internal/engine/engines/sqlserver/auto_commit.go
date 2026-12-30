package sqlserver

import (
	"context"
	"errors"

	"github.com/bytebase/omni/mssql/ast"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.AutoCommitSession = (*Driver)(nil)

var errNotAutoCommit = errors.New("sqlserver: pinned connection is not in auto-commit mode")

// PinAutoCommit implements [transaction.AutoCommitSession].
func (d *Driver) PinAutoCommit(ctx context.Context) error {
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	d.pinned = conn
	// The options match the ordinary auto-commit path on a new connection.
	if _, err := conn.ExecContext(ctx, "SET IMPLICIT_TRANSACTIONS OFF"); err != nil {
		return err
	}
	return d.CheckAutoCommit(ctx)
}

// CheckAutoCommit implements [transaction.AutoCommitSession].
func (d *Driver) CheckAutoCommit(ctx context.Context) error {
	if d.pinned == nil || d.InTransaction() {
		return errNotAutoCommit
	}
	var depth, implicit int
	if err := d.pinned.QueryRowContext(ctx, "SELECT @@TRANCOUNT, @@OPTIONS & 2").Scan(&depth, &implicit); err != nil {
		return err
	}
	if depth != 0 || implicit != 0 {
		return errNotAutoCommit
	}
	return nil
}

// ClassifyAutoCommit implements [transaction.AutoCommitSession]. It admits
// plain reads and bounded classes of changes, with no OUTPUT result set.
func (d *Driver) ClassifyAutoCommit(ctx context.Context, sql string) (classifier.Result, error) {
	cl, err := d.Classify(ctx, classifier.Request{SQL: sql, AgentChange: true})
	if err != nil || cl.StatementCount != 1 {
		return cl, err
	}
	parsed, _, err := parseSQLServer(ctx, sql)
	if err != nil {
		return classifier.Result{}, err
	}
	node := parsed[0].AST
	if !autoCommitNode(node, cl.Kind) {
		cl.Kind = classifier.KindUnknown
	}
	// For SQL Server ReturnsRows also describes ordinary SELECTs.
	cl.ReturnsRows = false
	return cl, nil
}

func autoCommitNode(node ast.Node, kind classifier.Kind) bool {
	switch node := node.(type) {
	case *ast.SelectStmt:
		return kind == classifier.KindDQL
	case *ast.InsertStmt:
		return node.OutputClause == nil
	case *ast.UpdateStmt:
		return node.OutputClause == nil
	case *ast.DeleteStmt:
		return node.OutputClause == nil
	case *ast.CreateTableStmt, *ast.AlterTableStmt:
		return true
	case *ast.DropStmt:
		return node.ObjectType == ast.DropTable
	default:
		return false
	}
}
