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
	// ExecuteNative executes one validated statement or batch. settled runs
	// once if the attempt reached the executor, even if the caller left.
	ExecuteNative(ctx context.Context, scope Scope, req ExecuteRequest, settled func()) (result.NativeExecution, error)
	// CloseNative interrupts and discards a native session, waiting at most
	// until ctx ends. It never reports that any transaction rolled back.
	CloseNative(ctx context.Context, scope Scope, id SessionID) error
	// RevokeNativeAgents stops native actions, sessions and openings in one org.
	RevokeNativeAgents(ctx context.Context, orgID string) (int, error)
}

func canOpenNative(driver string, tunnelled, persistent bool) bool {
	d, err := engine.New(driver)
	if err != nil {
		return false
	}
	native := transaction.NativeCapability(d, persistent)
	if !tunnelled {
		return native != nil
	}
	ssh, ok := native.(transaction.NativeSSH)
	return ok && ssh.SupportsNativeSSH(persistent)
}

func nativeActionEnded(ctx context.Context) bool {
	if end, ok := ctx.Deadline(); ok && !time.Now().Before(end) {
		return true
	}
	return ctx.Err() != nil
}

// ExecuteNative implements [NativeRuntime].
func (r *LocalRuntime) ExecuteNative(ctx context.Context, scope Scope, req ExecuteRequest, settled func()) (result.NativeExecution, error) {
	var none result.NativeExecution
	sess, err := r.sessionFor(scope, req.SessionID, true)
	if err != nil {
		return none, err
	}
	started := time.Now()
	out, err := connection.Detached(ctx, sess, func(ctx context.Context) (result.NativeExecution, error) {
		return runNative(ctx, sess, req, settled)
	})
	switch {
	case errors.Is(err, connection.ErrNotStarted), errors.Is(err, connection.ErrSessionClosed):
		return none, mapError(err, opExecute)
	case sess.Ended(), nativeActionEnded(ctx), errors.Is(err, connection.ErrStopUnconfirmed), errors.Is(err, transaction.ErrNativeOutcome):
		r.manager.RemoveInBackground(sess.ID)
		return result.NativeExecution{Batch: out.Batch}, ErrOutcomeUnknown
	case errors.Is(err, transaction.ErrNativeStatement), errors.Is(err, transaction.ErrNativeBatchBudget), errors.Is(err, transaction.ErrNativeTarget):
		return out, err
	case err != nil:
		return none, mapError(err, opExecute)
	}
	if out.Statement != nil {
		out.Statement.DurationMs = time.Since(started).Milliseconds()
	}
	return out, nil
}

func runNative(ctx context.Context, sess *connection.Session, req ExecuteRequest, settled func()) (out result.NativeExecution, err error) {
	defer func() {
		if recover() != nil {
			out, err = result.NativeExecution{}, transaction.ErrNativeOutcome
		}
	}()
	defer func() {
		if settled != nil && !errors.Is(err, connection.ErrNotStarted) && !errors.Is(err, transaction.ErrNativeStatement) && !errors.Is(err, transaction.ErrNativeBatchBudget) {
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
