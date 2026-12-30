package execution

import (
	"context"
	"errors"
	"time"

	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
)

// NativeRuntime isolates native access from all managed query and transaction
// methods. Only a session opened with AgentNative can use these methods.
type NativeRuntime interface {
	// ExecuteNative executes one validated statement. settled runs once if the
	// attempt reached the executor, even if the caller left while it ran.
	ExecuteNative(ctx context.Context, scope Scope, req ExecuteRequest, settled func()) (*result.ResultSet, error)
	// CloseNative interrupts and discards a native session, waiting at most
	// until ctx ends. It never reports that any transaction rolled back.
	CloseNative(ctx context.Context, scope Scope, id SessionID) error
	// RevokeNativeAgents stops native actions, sessions and openings in one org.
	RevokeNativeAgents(ctx context.Context, orgID string) (int, error)
}

func canOpenNative(driver string, tunnelled, persistent bool) bool {
	// SSH channels do not implement the socket deadlines used for native cleanup.
	if tunnelled {
		return false
	}
	d, err := engine.New(driver)
	if err != nil {
		return false
	}
	return transaction.NativeCapability(d, persistent) != nil
}

func nativeActionEnded(ctx context.Context) bool {
	if end, ok := ctx.Deadline(); ok && !time.Now().Before(end) {
		return true
	}
	return ctx.Err() != nil
}

// ExecuteNative implements [NativeRuntime].
func (r *LocalRuntime) ExecuteNative(ctx context.Context, scope Scope, req ExecuteRequest, settled func()) (*result.ResultSet, error) {
	sess, err := r.sessionFor(scope, req.SessionID, true)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	rs, err := connection.Detached(ctx, sess, func(ctx context.Context) (*result.ResultSet, error) {
		return runNative(ctx, sess, req, settled)
	})
	switch {
	case errors.Is(err, connection.ErrNotStarted), errors.Is(err, connection.ErrSessionClosed):
		return nil, mapError(err, opExecute)
	case sess.Ended(), nativeActionEnded(ctx), errors.Is(err, connection.ErrStopUnconfirmed), errors.Is(err, transaction.ErrNativeOutcome):
		r.manager.RemoveInBackground(sess.ID)
		return nil, ErrOutcomeUnknown
	case errors.Is(err, transaction.ErrNativeStatement):
		return nil, err
	case err != nil:
		return nil, mapError(err, opExecute)
	}
	rs.DurationMs = time.Since(started).Milliseconds()
	return rs, nil
}

func runNative(ctx context.Context, sess *connection.Session, req ExecuteRequest, settled func()) (rs *result.ResultSet, err error) {
	defer func() {
		if recover() != nil {
			rs, err = nil, transaction.ErrNativeOutcome
		}
	}()
	defer func() {
		if settled != nil && !errors.Is(err, connection.ErrNotStarted) && !errors.Is(err, transaction.ErrNativeStatement) {
			settled()
		}
	}()
	return sess.ExecuteNative(ctx, req.SQL, scanOptions(req.Limits.MaxRows, req.Limits))
}

// CloseNative implements [NativeRuntime].
func (r *LocalRuntime) CloseNative(ctx context.Context, scope Scope, id SessionID) error {
	sess, err := r.sessionFor(scope, id, true)
	if isSessionNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return r.manager.RemoveWithin(ctx, sess.ID)
}

// RevokeNativeAgents implements [NativeRuntime].
func (r *LocalRuntime) RevokeNativeAgents(ctx context.Context, orgID string) (int, error) {
	return revoked(r.manager.RemoveNativeAgents(ctx, orgID))
}
