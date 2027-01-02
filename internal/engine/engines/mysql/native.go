package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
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
			return nil, confirmNativeMySQLError(ctx, d.pinned, err)
		}
		return &result.ResultSet{Exhausted: new(true)}, nil
	}
	// SQL comes from an authorized native action and is limited to one parsed
	// statement. The binary protocol also requires one statement per prepare.
	// codeql[go/sql-injection]
	stmt, err := d.pinned.PrepareContext(ctx, sql)
	if err != nil {
		return nil, confirmNativeMySQLError(ctx, d.pinned, err)
	}
	rs, err := queryNative(ctx, stmt, opts)
	if closeErr := stmt.Close(); closeErr != nil || ctx.Err() != nil {
		return nil, transaction.ErrNativeOutcome
	}
	if err != nil {
		return nil, confirmNativeMySQLError(ctx, d.pinned, err)
	}
	return rs, nil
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

func queryNative(ctx context.Context, stmt *sql.Stmt, opts cursor.ScanOptions) (out *result.ResultSet, outcomeErr error) {
	rows, err := stmt.QueryContext(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if rows.Close() != nil {
			out, outcomeErr = nil, transaction.ErrNativeOutcome
		}
	}()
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
		// In v1.9.3 a binary row ERR packet detaches the rows. An ERR
		// between result sets clears the driver's pending-results flag.
		return nil, err
	}
	if moreSets && !rs.Truncated {
		rs.Truncated, rs.TruncationReason = true, "additional_result_sets"
	}
	rs.Exhausted = new(!rs.Truncated)
	return rs, nil
}

func confirmNativeMySQLError(ctx context.Context, pin *sql.Conn, err error) error {
	outcome := nativeMySQLError(ctx, err)
	if outcome == transaction.ErrNativeOutcome {
		return outcome
	}
	// A packet sequence error can close the connection and still surface an
	// ERR packet. IsValid checks for closure and unread buffered data without
	// sending another command or changing the target's transaction state.
	if err := pin.Raw(func(raw any) error {
		if conn, ok := raw.(driver.Validator); !ok || !conn.IsValid() {
			return transaction.ErrNativeOutcome
		}
		return nil
	}); err != nil || ctx.Err() != nil {
		return transaction.ErrNativeOutcome
	}
	return outcome
}

func nativeMySQLError(ctx context.Context, err error) error {
	// go-sql-driver/mysql and the pinned database/sql calls return ERR
	// packets directly. A wrapper could describe a failed drain or cleanup.
	target, ok := err.(*mysqlconfig.MySQLError)
	if ctx.Err() != nil || !ok || target == nil || !isMySQLStatementError(target) {
		return transaction.ErrNativeOutcome
	}
	return transaction.NativeTargetError(target.Message)
}

func isMySQLStatementError(err *mysqlconfig.MySQLError) bool {
	state := string(err.SQLState[:])
	if strings.HasPrefix(state, "08") || state == "70100" || state == "HYT00" || state == "HYT01" {
		return false // Connection exception, interruption or timeout.
	}
	if err.Number == 0 || (err.Number >= 2000 && err.Number < 3000) {
		return false // No server error code, or the reserved client-error range.
	}
	switch err.Number {
	case 1043, 1047, 1053, 1080, 1184, 1835, 1927, 3169, 4031:
		return false // Handshake, unknown command, shutdown, disconnect, malformed packet or killed session.
	case 1152, 1153, 1154, 1155, 1156, 1157, 1158, 1159, 1160, 1161:
		return false // Aborted connection or packet transport errors.
	case 1317, 1969, 3024, 3782, 8253, 8254:
		return false // Query interrupted or killed; includes MariaDB and TiDB variants.
	default:
		return true
	}
}
