package connection

import (
	"context"

	"github.com/sqlwarden/internal/engine/cursor"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

// Native reports whether this private session is isolated from managed SQL operations.
func (s *Session) Native() bool { return s.agentNative }

// ExecuteNative submits one statement on a native database session. It tracks
// cancellation but never tracks or issues transaction statements of its own.
func (s *Session) ExecuteNative(ctx context.Context, sql string, opts cursor.ScanOptions) (rs *result.ResultSet, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	driver, ok := s.Conn.(transaction.NativeStatement)
	if !s.agentNative || !ok || s.Ended() {
		return nil, ErrSessionClosed
	}
	stmtCtx, finish := s.beginStatement(ctx)
	defer func() { err = finish(err) }()
	if ctx.Err() != nil || !start(ctx, false) {
		return nil, notStarted(ctx)
	}
	return driver.ExecuteNative(stmtCtx, sql, opts)
}
