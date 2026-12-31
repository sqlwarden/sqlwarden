package mysql

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/bytebase/omni/mysql/ast"
	mysqlconfig "github.com/go-sql-driver/mysql"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.NativeSession = (*registeredDriver)(nil)

// SupportsNativeSSH implements [transaction.NativeSSH].
func (*registeredDriver) SupportsNativeSSH(bool) bool { return true }

// PersistentNative implements [transaction.NativeSession].
func (*registeredDriver) PersistentNative() {}

func openPool(dsn string, native, tunnelled bool) (*sql.DB, error) {
	if !native {
		return sql.Open("mysql", dsn)
	}
	cfg, err := mysqlconfig.ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MultiStatements = false
	cfg.AllowAllFiles = false
	// Closing a healthy pinned connection writes COM_QUIT without a context.
	// An SSH channel has no deadlines; runtime closes its private tunnel first.
	if !tunnelled && (cfg.WriteTimeout == 0 || cfg.WriteTimeout > 5*time.Second) {
		cfg.WriteTimeout = 5 * time.Second
	}
	connector, err := mysqlconfig.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(connector), nil
}

// CheckNative implements [transaction.NativeSession].
func (*registeredDriver) CheckNative(ctx context.Context, sql string) error {
	return CheckNativeStatement(ctx, sql)
}

// CheckNativeStatement validates one MySQL-family statement. Client file uploads
// are not part of the native SQL tool.
func CheckNativeStatement(ctx context.Context, sql string) error {
	if strings.ContainsRune(sql, 0) {
		return transaction.ErrNativeStatement
	}
	tree, _, err := parseMySQL(ctx, sql)
	if err != nil || tree.Len() != 1 {
		return transaction.ErrNativeStatement
	}
	if load, ok := tree.Items[0].(*ast.LoadDataStmt); ok && load.Local {
		return transaction.ErrNativeStatement
	}
	return nil
}

// PinNative implements [transaction.NativeSession].
func (d *registeredDriver) PinNative(ctx context.Context) error {
	return PinNativeSession(ctx, &d.Driver)
}

// PinNativeSession reserves one connection from a native-only pool until Close.
// Unlike a managed session it preserves the target's transaction settings.
func PinNativeSession(ctx context.Context, d *Driver) error {
	if !d.native || d.pinned != nil {
		return transaction.ErrNativeStatement
	}
	c, err := d.db.Conn(ctx)
	if err != nil {
		return err
	}
	d.pinned = c
	// On release the connection is physically closed rather than reused.
	d.db.SetMaxIdleConns(0)
	return nil
}

// ExecuteNative implements [transaction.NativeSession].
func (d *registeredDriver) ExecuteNative(ctx context.Context, sql string, opts cursor.ScanOptions) (*result.ResultSet, error) {
	return ExecuteNativeStatement(ctx, &d.Driver, sql, opts)
}

// ExecuteNativeStatement runs SQL on the native pin. The server-side prepare
// enforces one statement regardless of server SQL modes or parser differences.
func ExecuteNativeStatement(ctx context.Context, d *Driver, sql string, opts cursor.ScanOptions) (*result.ResultSet, error) {
	if err := CheckNativeStatement(ctx, sql); err != nil {
		return nil, err
	}
	if !d.native || d.pinned == nil {
		return nil, transaction.ErrNativeOutcome
	}
	if nativeTxCommand(sql) {
		// Some target versions cannot prepare these transaction commands. Only
		// fixed single-statement forms can use the text protocol.
		// codeql[go/sql-injection]
		if _, err := d.pinned.ExecContext(ctx, sql); err != nil {
			return nil, nativeMySQLError(err)
		}
		return &result.ResultSet{Exhausted: new(true)}, nil
	}
	// SQL comes from an authorized native action and is limited to one parsed
	// statement. The binary protocol also requires one statement per prepare.
	// codeql[go/sql-injection]
	stmt, err := d.pinned.PrepareContext(ctx, sql)
	if err != nil {
		return nil, nativeMySQLError(err)
	}
	rs, err := queryNative(ctx, stmt, opts)
	if closeErr := stmt.Close(); closeErr != nil {
		return nil, transaction.ErrNativeOutcome
	}
	return rs, err
}

func nativeTxCommand(sql string) bool {
	command := strings.Trim(strings.TrimSuffix(strings.Trim(sql, " \t\r\n"), ";"), " \t\r\n")
	if strings.IndexFunc(command, func(r rune) bool { return r > 127 }) >= 0 {
		return false
	}
	switch strings.ToUpper(command) {
	case "BEGIN", "BEGIN WORK", "START TRANSACTION", "COMMIT", "COMMIT WORK", "ROLLBACK", "ROLLBACK WORK":
		return true
	default:
		return false
	}
}

func queryNative(ctx context.Context, stmt *sql.Stmt, opts cursor.ScanOptions) (*result.ResultSet, error) {
	rows, err := stmt.QueryContext(ctx)
	if err != nil {
		return nil, nativeMySQLError(err)
	}
	defer func() { _ = rows.Close() }()
	moreSets := false
	rs, err := cursor.ScanRowsClosing(rows, opts, func(rows *sql.Rows) error {
		// Drain while the driver's cancellation watcher is still active. Close
		// itself disables the watcher before discarding unread packets.
		for {
			for rows.Next() {
			}
			if !rows.NextResultSet() {
				return rows.Err()
			}
			moreSets = true
		}
	})
	if err != nil {
		return nil, transaction.ErrNativeOutcome
	}
	if moreSets && !rs.Truncated {
		rs.Truncated, rs.TruncationReason = true, "additional_result_sets"
	}
	rs.Exhausted = new(!rs.Truncated)
	return rs, nil
}

func nativeMySQLError(err error) error {
	var target *mysqlconfig.MySQLError
	if errors.As(err, &target) {
		switch target.Number {
		case 1048, 1052, 1054, 1062, 1064, 1146, 1295:
			return transaction.NativeTargetError(target.Message)
		}
	}
	return transaction.ErrNativeOutcome
}
