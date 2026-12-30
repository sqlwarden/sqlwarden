package sqlserver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"

	"github.com/bytebase/omni/mssql/ast"

	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/parser"
)

// ReadOnly implements [engine.ReadOnlyDriver]. SQL Server only rolls back the
// transaction. A view can still run a query on a linked server.
func (d *Driver) ReadOnly() (engine.ReadOnlyQueries, error) {
	if d.InTransaction() {
		return nil, engine.ErrReadOnlyTransactionOpen
	}
	return engine.SQLReadOnly{Classifier: agentActionClassifier{}, PrepareReadOnly: d.prepareReadOnly}, nil
}

type agentActionClassifier struct{}

// Classify implements [classifier.Classifier].
func (agentActionClassifier) Classify(ctx context.Context, req classifier.Request) (classifier.Result, error) {
	// go-mssqldb prepares on the client and accepts whole batches.
	statements, _, err := parseSQLServer(ctx, req.SQL)
	if err != nil {
		var syntax *parser.SyntaxError
		if errors.As(err, &syntax) {
			return classifier.Result{}, engine.ErrReadOnlyViolation
		}
		return classifier.Result{}, err
	}
	if len(statements) != 1 {
		return classifier.Result{}, engine.ErrReadOnlyViolation
	}
	node := statements[0].AST
	kind := classifySQLServerNode(node)
	refused := false
	ast.Inspect(node, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.NextValueForExpr:
			refused = true
		case *ast.TableRef:
			refused = refused || v.Server != ""
		case *ast.ColumnRef:
			refused = refused || v.Server != ""
		case *ast.FuncCallExpr:
			if v.Name != nil {
				switch strings.ToUpper(v.Name.Object) {
				case "OPENQUERY", "OPENROWSET", "OPENDATASOURCE":
					refused = true
				}
			}
		}
		return !refused
	})
	if refused {
		return classifier.Result{}, engine.ErrReadOnlyViolation
	}
	return classifier.Result{Kind: kind, StatementCount: 1, Source: "omni"}, nil
}

func (d *Driver) prepareReadOnly(ctx context.Context, query string) (*sql.Stmt, func() error, error) {
	c, err := d.db.Conn(ctx)
	if err != nil {
		return nil, nil, errors.Join(engine.ErrStatementProtection, err)
	}
	if _, err = c.ExecContext(ctx, "BEGIN TRANSACTION"); err != nil {
		_ = c.Raw(func(any) error { return driver.ErrBadConn })
		return nil, nil, errors.Join(engine.ErrStatementProtection, err)
	}
	stmt, err := c.PrepareContext(ctx, query)
	finish := func() error {
		if stmt != nil {
			_ = stmt.Close()
		}
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelAnswerTimeout)
		defer cancel()
		// An attention with XACT_ABORT on already ended the transaction.
		_, err := c.ExecContext(rollbackCtx, "IF @@TRANCOUNT > 0 ROLLBACK TRANSACTION")
		if err != nil {
			_ = c.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = c.Close()
		return err
	}
	if err != nil {
		_ = finish()
		return nil, nil, err
	}
	return stmt, finish, nil
}
