package oracle

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/bytebase/omni/oracle/ast"
	oracleparser "github.com/bytebase/omni/oracle/parser"

	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.ManualCommitSession = (*oracleDriver)(nil)

// PinManualCommit implements [transaction.ManualCommitSession]. It verifies
// rollback and the absence of a local transaction and user locks before reuse.
func (d *oracleDriver) PinManualCommit(ctx context.Context) error {
	if err := d.PinAgent(ctx); err != nil {
		return err
	}
	w, err := wireOf(d.pinned)
	if err != nil {
		return err
	}
	d.manualWire = w
	if err := d.BeginTx(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	if err := d.Savepoint(ctx, transaction.NewSavepointName(0)); err != nil {
		// Discard the socket before rollback, which must not wait for a reply.
		w.giveUp()
		_ = d.Rollback(context.WithoutCancel(ctx))
		return err
	}
	return d.Rollback(ctx)
}

// finishManualCommit uses the editor's transaction call but drops the pinned
// connection if it cannot confirm the reply. Sending a break during a commit
// would not establish whether the target committed.
func (d *oracleDriver) finishManualCommit(ctx context.Context, end func() error) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, answerTimeout)
		defer cancel()
	}
	w := d.manualWire
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		w.giveUp()
	})
	err := end()
	if !stop() {
		<-done
	}
	d.endTx()
	if err == nil {
		err = d.ReleaseLocks(ctx)
	}
	if err != nil {
		w.giveUp()
	}
	return err
}

// ClassifyManualCommit implements [transaction.ManualCommitSession]. Admission
// covers direct SQL only; an Oracle object can invoke code of its own.
func (*oracleDriver) ClassifyManualCommit(ctx context.Context, sql string) (classifier.Result, error) {
	unknown := classifier.Result{Kind: classifier.KindUnknown, Source: "omni"}
	if err := ctx.Err(); err != nil {
		return unknown, err
	}
	if !utf8.ValidString(sql) || strings.ContainsAny(sql, oracleOnlySpacing) {
		return unknown, nil
	}
	statement := trimTrailingSemicolon(sql)
	if hasNativeTerminator(statement) {
		return unknown, nil
	}
	parsed, err := oracleparser.Parse(statement)
	if err := ctx.Err(); err != nil {
		return unknown, err
	}
	if err != nil || parsed == nil || len(parsed.Items) != 1 {
		return unknown, nil
	}
	raw, ok := parsed.Items[0].(*ast.RawStmt)
	if !ok {
		return unknown, nil
	}
	root := raw.Stmt
	kind := manualRootKind(root)
	if kind == classifier.KindUnknown {
		return unknown, nil
	}
	allowed := true
	ast.Inspect(root, func(node ast.Node) bool {
		allowed = allowed && (node == root || manualChild(node, kind == classifier.KindDQL))
		return allowed
	})
	if !allowed {
		return unknown, nil
	}
	return classifier.Result{Kind: kind, Source: "omni", StatementCount: 1}, nil
}

func manualRootKind(node ast.Node) classifier.Kind {
	switch n := node.(type) {
	case *ast.SelectStmt:
		if manualSelect(n) {
			return classifier.KindDQL
		}
	case *ast.InsertStmt:
		if n.Table != nil && n.Dblink == "" && n.Values != nil && n.Returning == nil {
			return classifier.KindDML
		}
	case *ast.UpdateStmt:
		if n.Table != nil && n.Dblink == "" && n.FromClause == nil && n.Returning == nil {
			return classifier.KindDML
		}
	case *ast.DeleteStmt:
		if n.Table != nil && n.Dblink == "" && n.Returning == nil {
			return classifier.KindDML
		}
	}
	return classifier.KindUnknown
}

func manualSelect(n *ast.SelectStmt) bool {
	return n.Into == nil && n.IntoVars == nil && n.ForUpdate == nil && n.WithClause == nil
}

// Keep this an allow-list so new AST expression types cannot introduce calls,
// database links, hints, or procedural work into this mode by default.
func manualChild(node ast.Node, read bool) bool {
	switch n := node.(type) {
	case *ast.List, *ast.String, *ast.Star, *ast.Alias, *ast.ResTarget,
		*ast.NumberLiteral, *ast.StringLiteral, *ast.DateTimeLiteral, *ast.NullLiteral,
		*ast.BinaryExpr, *ast.UnaryExpr, *ast.BoolExpr, *ast.ParenExpr,
		*ast.BetweenExpr, *ast.InExpr, *ast.LikeExpr, *ast.IsExpr,
		*ast.SortBy, *ast.FetchFirstClause, *ast.JoinClause:
		return true
	case *ast.ObjectName:
		return n.DBLink == ""
	case *ast.ColumnRef:
		return !strings.EqualFold(n.Column, "NEXTVAL") && !strings.EqualFold(n.Column, "CURRVAL")
	case *ast.TableRef:
		return n.Dblink == ""
	case *ast.SetClause:
		return n.Column != nil && n.Columns == nil
	case *ast.FuncCallExpr:
		return read && n.Star && n.FuncName != nil && n.FuncName.Schema == "" && n.FuncName.DBLink == "" && strings.EqualFold(n.FuncName.Name, "COUNT")
	case *ast.SelectStmt:
		return read && manualSelect(n)
	default:
		return false
	}
}
