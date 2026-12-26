package tidb

import (
	"context"
	"database/sql"
	"strings"

	"github.com/bytebase/omni/mysql/ast"
	"github.com/bytebase/omni/mysql/parser"

	"github.com/sqlwarden/internal/engine"
)

// ReadOnly implements [engine.ReadOnlyDriver]. TiDB only rolls back the
// transaction. A view can still advance a sequence.
func (d *driver) ReadOnly() (engine.ReadOnlyQueries, error) {
	if d.InTransaction() {
		return nil, engine.ErrReadOnlyTransactionOpen
	}
	// Rollback does not release named locks or reset session variables.
	d.DB().SetMaxIdleConns(0)
	return engine.SQLReadOnly{Classifier: d, PrepareReadOnly: d.prepareReadOnly}, nil
}

func (d *driver) prepareReadOnly(ctx context.Context, query string) (*sql.Stmt, func() error, error) {
	tree, err := parser.Parse(query)
	if err != nil || tree.Len() != 1 {
		return nil, nil, engine.ErrReadOnlyViolation
	}
	usesSequence := false
	ast.Inspect(tree, func(node ast.Node) bool {
		if call, ok := node.(*ast.FuncCallExpr); ok {
			switch strings.ToUpper(call.Name) {
			case "NEXTVAL", "SETVAL", "LASTVAL":
				usesSequence = true
			}
		}
		return !usesSequence
	})
	if usesSequence {
		return nil, nil, engine.ErrReadOnlyViolation
	}
	return d.PrepareAgentAction(ctx, query, false)
}
