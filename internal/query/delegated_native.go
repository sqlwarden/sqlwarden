package query

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution"
)

// ErrNativeConfirmation requires the caller to explicitly confirm native execution.
var ErrNativeConfirmation = errors.New("native execution needs confirmation")

// ErrNativeUnavailable means the registered engine or SQL boundary does not
// support the native request. No statement was submitted.
var ErrNativeUnavailable = transaction.ErrNativeStatement

// ErrNativeStatementFailed reports a native failure without implying rollback.
// Only AgentStatementDiagnostic can extract a confirmed target message.
var ErrNativeStatementFailed = errors.New("native statement failed")

// NativeInput selects a fresh connection or an owned native session, never both.
type NativeInput struct {
	ConnectionID   int64
	SessionID, SQL string
	ConfirmExecute bool
}

// NativeBatch is the ordered output of a registered native batch executor.
type NativeBatch = result.NativeBatch

// ExecuteNative authorizes exact conn:execute and runs one confirmed statement
// or, for engines with the batch capability, one intact batch.
// It never falls back to a managed session or reports implicit rollback.
func (s *Service) ExecuteNative(ctx context.Context, p access.Principal, in NativeInput) (AgentResult, error) {
	if !p.Credential.Kind.Delegated() {
		return AgentResult{}, ErrForbidden
	}
	if (in.ConnectionID > 0) == (in.SessionID != "") || in.ConnectionID < 0 || strings.TrimSpace(in.SQL) == "" {
		return AgentResult{}, ErrValidation
	}
	if !in.ConfirmExecute {
		return AgentResult{}, ErrNativeConfirmation
	}
	if in.SessionID != "" {
		return s.agentSession(ctx, p, AgentRequest{Operation: "execute_native", ID: in.SessionID, SQL: in.SQL})
	}
	action := agentAction{operation: "queries:execute_native", native: true, countRate: true, ref: access.ConnRef{ConnectionID: in.ConnectionID}}
	action.authorize = func(ctx context.Context, p access.Principal, ref access.ConnRef) (agentAuthorization, error) {
		return s.authorizeNative(ctx, p, ref, in.SQL, false, true)
	}
	var out AgentResult
	err := s.runAgentAction(ctx, p, action, time.Now(), func(ctx context.Context, session agentSession) (int, bool, error) {
		err := s.nativeStatement(ctx, session, in.SQL, nil, &out)
		return nativeResultCount(out, err)
	})
	if errors.Is(err, ErrAgentUnknown) {
		out = AgentResult{Outcome: "unknown", Batch: out.Batch}
	}
	return out, err
}

func nativeDriver(driver string, persistent bool) transaction.Native {
	d, err := engine.New(driver)
	if err != nil {
		return nil
	}
	return transaction.NativeCapability(d, persistent)
}

func (s *Service) authorizeNative(ctx context.Context, p access.Principal, ref access.ConnRef, sql string, persistent, statement bool) (agentAuthorization, error) {
	var none agentAuthorization
	ctx = access.BeginOperation(ctx)
	actor, err := s.deps.Requirer.DelegateNative(ctx, p)
	if err != nil {
		return none, err
	}
	grant, _ := actor.Grant()
	if ref.WorkspaceID == 0 {
		ref, err = s.deps.Requirer.GrantedConnection(ctx, actor, ref.ConnectionID)
		if err != nil {
			return none, err
		}
	}
	conn, ws, err := s.deps.Requirer.ResolveConnection(ctx, actor, ref)
	if err != nil {
		return none, err
	}
	if err := s.deps.Requirer.Authorize(ctx, actor, ref.OrgID, ws.OwnerType, "connection", conn.ID, access.PermConnExecute); err != nil {
		return none, err
	}
	d := nativeDriver(conn.Driver, persistent)
	_, hasRuntime := s.deps.Runtime.(execution.NativeRuntime)
	if d == nil || !hasRuntime {
		return none, ErrNativeUnavailable
	}
	if statement {
		if err := d.CheckNative(ctx, sql); err != nil {
			return none, err
		}
	}
	auth, err := s.agentBounds(ctx, actor, ref, conn, ws, grant, false)
	auth.tokenDeadline = p.Credential.ExpiresAt
	return auth, err
}

func (s *Service) nativeStatement(ctx context.Context, session agentSession, sql string, status *AgentStatus, out *AgentResult) error {
	r := s.deps.Runtime.(execution.NativeRuntime)
	limits := session.limits
	// Count the surrounding response separately from the result object.
	envelope, _ := json.Marshal(AgentResult{AgentStatus: status, Outcome: "completed"})
	limits.MaxBytes -= int64(len(envelope) + len(`,"result":`))
	if status != nil {
		limits.MaxBytes -= 38 // age and idle can each grow to 19 decimal digits
	}
	if _, batch := nativeDriver(session.info.Driver, false).(transaction.NativeBatch); batch {
		// A partial result must leave room for the fallback MCP error fields.
		limits.MaxBytes -= nativeErrorOverhead
	}
	if limits.MaxBytes <= 0 {
		return ErrRowTooLarge
	}
	native, err := r.ExecuteNative(ctx, session.scope, execution.ExecuteRequest{SessionID: session.info.ID, SQL: sql, Limits: limits}, func() {
		// Native statements may change schema indirectly, including COMMIT.
		cleanup, cancel := context.WithTimeout(context.Background(), nativeCleanupTimeout)
		defer cancel()
		id, _ := strconv.ParseInt(session.scope.ConnectionID, 10, 64)
		if err := s.deps.Navigator.PurgeSnapshots(cleanup, id); err != nil {
			s.deps.Logger.Warn("native schema cache purge failed", session.logAttrs...)
		}
	})
	out.Batch = native.Batch
	if err != nil {
		var target *execution.TargetError
		if errors.Is(err, transaction.ErrNativeBatchBudget) {
			return ErrRowTooLarge
		}
		if errors.Is(err, transaction.ErrNativeTarget) {
			out.Outcome = "failed"
			return nativeStatementError(err, out.Batch, limits.MaxBytes)
		}
		if errors.As(err, &target) {
			return ErrNativeStatementFailed
		}
		return err
	}
	out.Outcome = "completed"
	if out.Batch != nil {
		return nil
	}
	if err := limitAgentResult(native.Statement, limits); err != nil {
		return err
	}
	out.Result = native.Statement
	return nil
}

const nativeErrorOverhead = 128

func nativeStatementError(err error, batch *NativeBatch, remaining int64) error {
	message, ok := transaction.NativeTargetDiagnostic(err)
	if !ok {
		return ErrNativeStatementFailed
	}
	if batch != nil {
		// Keep partial batch output even if there is no room for the diagnostic.
		wire, marshalErr := json.Marshal(batch)
		if marshalErr != nil {
			return ErrNativeStatementFailed
		}
		remaining -= int64(len(wire))
	} else {
		remaining -= nativeErrorOverhead
	}
	wire, _ := json.Marshal(message)
	if int64(len(wire)) > remaining {
		return ErrNativeStatementFailed
	}
	return &agentStatementError{cause: ErrNativeStatementFailed, message: message}
}

func nativeResultCount(out AgentResult, err error) (int, bool, error) {
	if out.Batch != nil {
		return out.Batch.RowsReturned, out.Batch.Truncated, err
	}
	if out.Result == nil {
		return 0, false, err
	}
	return out.Result.RowsReturned, out.Result.Truncated, err
}
func (a *interactive) nativeDeadline(deadline time.Time) time.Time {
	if original := a.owner.Credential.ExpiresAt; !original.IsZero() && (deadline.IsZero() || original.Before(deadline)) {
		return original
	}
	return deadline
}

func (a *interactive) performNative(ctx context.Context, s *Service, session agentSession, in AgentRequest, out *AgentResult) error {
	switch in.Operation {
	case "execute_native":
		err := s.nativeStatement(ctx, session, in.SQL, a.view(time.Now()), out)
		if errors.Is(err, ErrAgentUnknown) {
			out.Outcome = "unknown"
			a.closed.Store(true)
		}
		return err
	case "close_session":
		a.closed.Store(true)
		a.status.Reason = "closed"
		if err := s.closeNative(ctx, session); err != nil {
			return ErrAgentUnknown
		}
		out.Outcome = "closed"
		return nil
	default:
		return ErrUnsupportedChange
	}
}

const nativeCleanupTimeout = 6 * time.Second

func (s *Service) closeNative(ctx context.Context, session agentSession) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), nativeCleanupTimeout)
	defer cancel()
	return s.deps.Runtime.(execution.NativeRuntime).CloseNative(cleanup, session.scope, session.info.ID)
}
