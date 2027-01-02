package postgres

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.NativeSession = (*registeredDriver)(nil)

// SupportsNativeSSH implements [transaction.NativeSSH].
func (*registeredDriver) SupportsNativeSSH(bool) bool { return true }

// PersistentNative implements [transaction.NativeSession].
func (*registeredDriver) PersistentNative() {}

// CheckNative implements [transaction.NativeSession].
func (*registeredDriver) CheckNative(ctx context.Context, sql string) error {
	return CheckNativeStatement(ctx, sql)
}

// CheckNativeStatement rejects empty input, NUL, and COPY before submission.
// The target's extended protocol parses the original SQL and rejects scripts.
func CheckNativeStatement(ctx context.Context, sql string) error {
	if ctx.Err() != nil || strings.ContainsRune(sql, 0) {
		return transaction.ErrNativeStatement
	}
	sql = nativeStatementStart(sql)
	if sql == "" {
		return transaction.ErrNativeStatement
	}
	if sql[0] == '(' {
		return nil // A parenthesized query is not a COPY command.
	}
	n := 0
	for n < len(sql) && (sql[n] >= 'a' && sql[n] <= 'z' || sql[n] >= 'A' && sql[n] <= 'Z') {
		n++
	}
	// COPY is a top-level command. Its client streaming forms require a
	// different wire exchange; do not try to identify them from the suffix.
	if n == 0 || strings.EqualFold(sql[:n], "COPY") {
		return transaction.ErrNativeStatement
	}
	return nil
}

// nativeStatementStart removes PostgreSQL trivia for inspection only.
func nativeStatementStart(text string) string {
	for {
		text = strings.TrimLeft(text, " \t\r\n\f\v;")
		switch {
		case strings.HasPrefix(text, "--"):
			i := strings.IndexAny(text, "\r\n")
			if i < 0 {
				return ""
			}
			text = text[i+1:]
		case strings.HasPrefix(text, "/*"):
			text = skipNativeBlockComment(text)
		default:
			return text
		}
	}
}

func skipNativeBlockComment(text string) string {
	depth := 1
	for i := 2; i+1 < len(text); i++ {
		switch text[i : i+2] {
		case "/*":
			depth++
			i++
		case "*/":
			depth--
			if depth == 0 {
				return text[i+2:]
			}
			i++
		}
	}
	return ""
}

// PinNative implements [transaction.NativeSession].
func (d *registeredDriver) PinNative(ctx context.Context) error {
	return PinNativeSession(ctx, &d.Driver)
}

// PinNativeSession reserves one connection from a private PostgreSQL wire pool
// and ensures that Close physically discards it without issuing SQL.
func PinNativeSession(ctx context.Context, d *Driver) error {
	return pinDiscardableSession(ctx, d)
}

func pinDiscardableSession(ctx context.Context, d *Driver) error {
	if err := PinSession(ctx, d); err != nil {
		return err
	}
	// This pool belongs to this open only. Returning the pin must physically
	// close it, even if raw SQL left a transaction or other state on it.
	d.db.SetMaxIdleConns(0)
	return nil
}

// ExecuteNative implements [transaction.NativeSession].
func (d *registeredDriver) ExecuteNative(ctx context.Context, sql string, opts cursor.ScanOptions) (*result.ResultSet, error) {
	return ExecuteNativeStatement(ctx, &d.Driver, sql, opts)
}

// ExecuteNativeStatement submits one statement over the pinned PostgreSQL wire
// connection and drains its response. It never uses the pool to retry.
func ExecuteNativeStatement(ctx context.Context, d *Driver, sql string, opts cursor.ScanOptions) (*result.ResultSet, error) {
	if err := CheckNativeStatement(ctx, sql); err != nil {
		return nil, err
	}
	if d.pinned == nil {
		return nil, transaction.ErrNativeOutcome
	}
	var rs *result.ResultSet
	err := d.pinned.Raw(func(raw any) error {
		c, ok := raw.(*stdlib.Conn)
		if !ok {
			return transaction.ErrNativeOutcome
		}
		conn := c.Conn()
		// The extended protocol has exactly one Parse/Bind/Execute, even if
		// the connection configuration defaults to the simple protocol.
		rr := conn.PgConn().ExecParams(ctx, sql, nil, nil, nil, nil)
		var err error
		rs, err = collectNative(conn, rr, opts)
		if err != nil {
			return nativePostgresError(conn.PgConn().IsClosed(), err)
		}
		return nil
	})
	if err != nil && !errors.Is(err, transaction.ErrNativeTarget) {
		return nil, transaction.ErrNativeOutcome
	}
	return rs, err
}

func nativePostgresError(closed bool, err error) error {
	var target *pgconn.PgError
	if !closed && errors.As(err, &target) && target.SeverityUnlocalized == "ERROR" &&
		!strings.HasPrefix(target.Code, "08") && target.Code != "40003" && target.Code != "57014" {
		return transaction.NativeTargetError(target.Message)
	}
	return transaction.ErrNativeOutcome
}

func collectNative(conn *pgx.Conn, rr *pgconn.ResultReader, opts cursor.ScanOptions) (*result.ResultSet, error) {
	fields := rr.FieldDescriptions()
	rs := &result.ResultSet{Columns: make([]result.Column, 0, len(fields)), Rows: []result.Row{}}
	for _, field := range fields {
		name := strconv.FormatUint(uint64(field.DataTypeOID), 10)
		if typ, ok := conn.TypeMap().TypeForOID(field.DataTypeOID); ok {
			name = typ.Name
		}
		rs.Columns = append(rs.Columns, result.Column{Name: field.Name, RawType: name, Type: result.NormalizeColumnType(name), Nullable: true})
	}
	for rr.NextRow() {
		if opts.MaxRows > 0 && len(rs.Rows) == opts.MaxRows {
			rs.TruncationReason = cursor.TruncationReasonMaxRows
			break
		}
		row := make(result.Row, len(fields))
		for i, raw := range rr.Values() {
			row[i] = nativeCell(raw, fields[i].DataTypeOID)
		}
		n := cursor.RowSize(row)
		if opts.MaxBytes > 0 && n > opts.MaxBytes-rs.BytesReturned {
			rs.TruncationReason = cursor.TruncationReasonMaxBytes
			break
		}
		rs.Rows = append(rs.Rows, row)
		rs.BytesReturned += n
	}
	tag, err := rr.Close()
	if err != nil {
		return nil, err
	}
	rs.CommandTag = tag.String()
	if tag.Insert() || tag.Update() || tag.Delete() || strings.HasPrefix(rs.CommandTag, "MERGE ") {
		rs.RowsAffected = new(tag.RowsAffected())
	}
	rs.RowsReturned = len(rs.Rows)
	rs.Truncated = rs.TruncationReason != ""
	rs.Exhausted = new(!rs.Truncated)
	return rs, nil
}

func nativeCell(raw []byte, oid uint32) result.Value {
	if raw == nil {
		return cursor.NormalizeValue(nil)
	}
	value := string(raw)
	switch oid {
	case pgtype.Int2OID, pgtype.Int4OID, pgtype.Int8OID:
		if n, err := strconv.ParseInt(value, 10, 64); err == nil {
			return cursor.NormalizeValue(n)
		}
	case pgtype.BoolOID:
		if value == "t" || value == "f" {
			return cursor.NormalizeValue(value == "t")
		}
	}
	return cursor.NormalizeValue(value)
}
