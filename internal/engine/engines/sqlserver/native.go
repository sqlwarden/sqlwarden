package sqlserver

import (
	"context"
	"database/sql"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/golang-sql/sqlexp"
	mssql "github.com/microsoft/go-mssqldb"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

var _ transaction.NativeBatch = (*Driver)(nil)
var _ transaction.NativeSession = (*Driver)(nil)

// SupportsNativeSSH implements [transaction.NativeSSH].
func (*Driver) SupportsNativeSSH(bool) bool { return true }

// PersistentNative implements [transaction.NativeSession].
func (d *Driver) PersistentNative() {}

// CheckNative implements [transaction.NativeBatch]. It excludes text the driver
// can reinterpret as a procedure name or client bulk-copy command.
func (d *Driver) CheckNative(ctx context.Context, sql string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !utf8.ValidString(sql) || strings.TrimSpace(sql) == "" || clientBulkCopy(sql) || !languageBatch(sql) {
		return transaction.ErrNativeStatement
	}
	return nil
}

// The driver's prepare path treats this prefix as a client bulk-copy request.
func clientBulkCopy(sql string) bool {
	const prefix = "INSERTBULK"
	return len(sql) > len(prefix) && strings.EqualFold(sql[:len(prefix)], prefix)
}

func languageBatch(sql string) bool {
	// go-mssqldb 1.9.8 uses a language batch for these exact built-in commands
	// as well as text with a SQL delimiter outside bracketed identifiers.
	switch strings.ToUpper(sql) {
	case "COMMIT", "ROLLBACK", "CHECKPOINT", "RECONFIGURE", "SHUTDOWN":
		return true
	}
	if strings.HasPrefix(sql, "/*") || strings.HasPrefix(sql, "--") {
		return true
	}
	for len(sql) != 0 {
		before, bracket, _ := strings.Cut(sql, "[")
		if strings.ContainsAny(before, ";'(") || strings.ContainsFunc(before, unicode.IsSpace) {
			return true
		}
		for bracket != "" {
			_, after, found := strings.Cut(bracket, "]")
			if !found || !strings.HasPrefix(after, "]") {
				bracket = after
				break
			}
			bracket = after[1:]
		}
		sql = bracket
	}
	return false
}

// PinNative implements [transaction.NativeBatch].
func (d *Driver) PinNative(ctx context.Context) error {
	if !d.native || d.pinned != nil || d.currentTx != nil {
		return transaction.ErrNativeStatement
	}
	var err error
	d.pinned, err = d.db.Conn(ctx)
	return err
}

// ExecuteNativeBatch implements [transaction.NativeBatch].
func (d *Driver) ExecuteNativeBatch(ctx context.Context, sql string, opts cursor.ScanOptions) (*result.NativeBatch, error) {
	if err := d.CheckNative(ctx, sql); err != nil {
		return nil, err
	}
	if d.pinned == nil || !d.native {
		return nil, transaction.ErrNativeStatement
	}
	batch := newBatchOutput(opts)
	if opts.MaxBytes > 0 && batch.bytes > opts.MaxBytes {
		return nil, transaction.ErrNativeBatchBudget
	}
	messages := &sqlexp.ReturnMessage{}
	// ReturnMessage is stripped by the driver. With no SQL parameters, this
	// submits the unchanged text once as a TDS language batch on the pinned connection.
	// codeql[go/sql-injection]
	rows, err := d.pinned.QueryContext(ctx, sql, messages)
	if err != nil {
		return nil, transaction.ErrNativeOutcome
	}
	defer func() { _ = rows.Close() }()
	return batch.collect(ctx, rows, messages)
}

type batchMessages struct {
	ordered <-chan sqlexp.RawMessage
	failure atomic.Pointer[batchFailure]
}

type batchFailure struct{ err error }

func (s *batchMessages) recordError(err error) {
	target, ok := err.(mssql.Error)
	if !ok {
		s.failure.Store(&batchFailure{transaction.ErrNativeOutcome})
		return
	}
	if s.failure.Load() != nil {
		return
	}
	failure := transaction.ErrNativeTarget
	if target.Class >= 11 && target.Class < 20 {
		failure = transaction.NativeTargetError(target.Message)
	}
	// Keep only the first target error; a later stream error takes precedence.
	s.failure.CompareAndSwap(nil, &batchFailure{failure})
}

func startBatchMessages(ctx context.Context, messages *sqlexp.ReturnMessage) *batchMessages {
	// Consume notices and diagnostics even while Rows.Next or NextResultSet
	// waits for a token. A full sqlexp queue would block the driver from
	// delivering that token. Structural messages have at most two markers per
	// token plus the end marker; go-mssqldb 1.9.8 buffers five tokens.
	ordered := make(chan sqlexp.RawMessage, 16)
	stream := &batchMessages{ordered: ordered}
	go func() {
		defer close(ordered)
		for ctx.Err() == nil {
			msg := messages.Message(ctx)
			switch m := msg.(type) {
			case sqlexp.MsgError:
				stream.recordError(m.Error)
			case sqlexp.MsgNext, sqlexp.MsgNextResultSet, sqlexp.MsgRowsAffected:
				select {
				case ordered <- msg:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return stream
}

func (b *batchOutput) collect(ctx context.Context, rows *sql.Rows, messages *sqlexp.ReturnMessage) (*result.NativeBatch, error) {
	msgCtx, stop := context.WithCancel(ctx)
	defer stop()
	stream := startBatchMessages(msgCtx, messages)
	// Advance to the first metadata or DONE token, so transport errors before
	// any message also reach Rows.Err. MsgNext then means metadata is ready.
	if !rows.NextResultSet() {
		return b.result, transaction.ErrNativeOutcome
	}
	for msg := range stream.ordered {
		if ctx.Err() != nil {
			break
		}
		switch m := msg.(type) {
		case sqlexp.MsgRowsAffected:
			b.add(result.NativeEntry{Type: "affected_count", RowsAffected: &m.Count})
		case sqlexp.MsgNext:
			if err := b.scanRows(rows); err != nil {
				return b.result, transaction.ErrNativeOutcome
			}
		case sqlexp.MsgNextResultSet:
			if !rows.NextResultSet() {
				return b.completed(ctx, rows, stream)
			}
		}
	}
	return b.result, transaction.ErrNativeOutcome
}

func (b *batchOutput) completed(ctx context.Context, rows *sql.Rows, stream *batchMessages) (*result.NativeBatch, error) {
	if ctx.Err() != nil || rows.Err() != nil {
		return b.result, transaction.ErrNativeOutcome
	}
	if failure := stream.failure.Load(); failure != nil {
		return b.result, failure.err
	}
	return b.result, nil
}
