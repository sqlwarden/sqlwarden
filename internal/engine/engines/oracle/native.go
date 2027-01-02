package oracle

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/bytebase/omni/oracle/ast"
	oracleparser "github.com/bytebase/omni/oracle/parser"
	"github.com/sijms/go-ora/v2/network"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.NativeStatement = (*oracleDriver)(nil)

// SupportsNativeSSH implements [transaction.NativeSSH].
func (*oracleDriver) SupportsNativeSSH(persistent bool) bool { return !persistent }

// CheckNative implements [transaction.NativeStatement].
func (*oracleDriver) CheckNative(ctx context.Context, sql string) error {
	_, err := nativeSQL(ctx, sql)
	return err
}

// nativeSQL picks the driver method, not the authorization class. Parse the
// original SQL rather than a script segment: Oracle receives the same bytes.
func nativeSQL(ctx context.Context, sql string) (returnsRows bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !utf8.ValidString(sql) || strings.ContainsAny(sql, oracleOnlySpacing) || hasNativeTerminator(sql) {
		return false, transaction.ErrNativeStatement
	}
	parsed, err := oracleparser.Parse(sql)
	if err != nil || parsed == nil || len(parsed.Items) != 1 {
		return false, transaction.ErrNativeStatement
	}
	raw, ok := parsed.Items[0].(*ast.RawStmt)
	if !ok {
		return false, transaction.ErrNativeStatement
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	switch raw.Stmt.(type) {
	case *ast.SelectStmt:
		return true, nil
	case *ast.InsertStmt, *ast.UpdateStmt, *ast.DeleteStmt, *ast.MergeStmt, *ast.CreateTableStmt, *ast.AlterTableStmt, *ast.DropStmt:
		return false, nil
	default:
		return false, transaction.ErrNativeStatement
	}
}

func hasNativeTerminator(sql string) bool {
	lexer := oracleparser.NewLexer(sql)
	for {
		tok := lexer.NextToken()
		if lexer.Err != nil || tok.Type == ';' {
			return true
		}
		if tok.Type == 0 {
			return false
		}
	}
}

// PinNative implements [transaction.NativeStatement].
func (d *oracleDriver) PinNative(ctx context.Context) error {
	if !d.nativeOnly || d.pinned != nil || d.currentTx != nil {
		return transaction.ErrNativeStatement
	}
	pin, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	w, err := wireOf(pin)
	if err != nil {
		_ = pin.Close()
		return err
	}
	d.pinned, d.nativeWire = pin, w
	return nil
}

// ExecuteNative implements [transaction.NativeStatement]. go-ora owns its
// auto-commit behavior. The socket is never reused, including after an error.
func (d *oracleDriver) ExecuteNative(ctx context.Context, sql string, opts cursor.ScanOptions) (*result.ResultSet, error) {
	read, err := nativeSQL(ctx, sql)
	if err != nil {
		return nil, err
	}
	if d.nativeWire == nil || d.nativeUsed {
		return nil, transaction.ErrNativeStatement
	}
	d.nativeUsed = true
	// Close the socket on cancellation, rather than issuing a break and an
	// editor recovery query. A lost answer cannot establish a write outcome.
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		d.nativeWire.giveUp()
	})
	defer func() {
		if !stop() {
			<-done
		}
	}()
	rs, err := d.submitNative(context.WithoutCancel(ctx), sql, read, opts)
	if ctx.Err() != nil {
		return nil, transaction.ErrNativeOutcome
	}
	if err != nil {
		if errors.Is(err, transaction.ErrNativeTarget) || nativeTargetError(err) {
			return nil, err
		}
		return nil, transaction.ErrNativeOutcome
	}
	rs.Exhausted = new(!rs.Truncated)
	return rs, nil
}

func (d *oracleDriver) submitNative(ctx context.Context, sql string, read bool, opts cursor.ScanOptions) (*result.ResultSet, error) {
	if read {
		// sql has passed nativeSQL, and native access requires exact conn:execute.
		// codeql[go/sql-injection]
		rows, err := d.pinned.QueryContext(ctx, sql)
		if err != nil {
			return nil, nativeOracleDiagnostic(err)
		}
		defer func() { _ = rows.Close() }()
		return cursor.ScanRows(rows, opts)
	}
	// sql has passed nativeSQL, and native access requires exact conn:execute.
	// codeql[go/sql-injection]
	r, err := d.pinned.ExecContext(ctx, sql)
	if err != nil {
		return nil, nativeOracleDiagnostic(err)
	}
	n, err := r.RowsAffected()
	if err != nil {
		return &result.ResultSet{}, nil
	}
	return result.NewExecutionResult(n), nil
}

func nativeOracleDiagnostic(err error) error {
	var target *network.OracleError
	if !nativeTargetError(err) || !errors.As(err, &target) {
		return err
	}
	code := target.ErrCode
	// go-ora also constructs OracleError locally. Only use the message read
	// from the server and exclude connection and authentication errors.
	if target.ErrMsg == "" || target.Bad() || code >= 12500 && code < 12700 || code >= 28000 && code < 29000 {
		return err
	}
	return transaction.NativeTargetError(target.ErrMsg)
}

func nativeTargetError(err error) bool {
	var target *network.OracleError
	return errors.As(err, &target) && target.ErrCode != 0 && !hasOracleCode(err, 28, 1012, 1013, 3113, 3114, 3135)
}
