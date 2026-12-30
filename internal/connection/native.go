package connection

import (
	"context"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

// Native reports whether this private session is isolated from managed SQL operations.
func (s *Session) Native() bool { return s.agentNative }

// ExecuteNative submits one native statement or batch on a native database
// session. It tracks cancellation but never manages the target's transaction.
func (s *Session) ExecuteNative(ctx context.Context, sql string, opts cursor.ScanOptions) (out result.NativeExecution, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	driver := transaction.NativeCapability(s.Conn, false)
	if !s.agentNative || driver == nil || s.Ended() {
		return out, ErrSessionClosed
	}
	stmtCtx, finish := s.beginStatement(ctx)
	defer func() { err = finish(err) }()
	if ctx.Err() != nil || !start(ctx, false) {
		return out, notStarted(ctx)
	}
	switch d := driver.(type) {
	case transaction.NativeBatch:
		out.Batch, err = d.ExecuteNativeBatch(stmtCtx, sql, opts)
	case transaction.NativeStatement:
		out.Statement, err = d.ExecuteNative(stmtCtx, sql, opts)
	default:
		return out, ErrSessionClosed
	}
	return out, err
}
