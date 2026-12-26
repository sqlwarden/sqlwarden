package query

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/execution"
)

// ErrDelegatedReadActive reports a delegated read whose request id its owner
// already uses for a read that is still running.
var ErrDelegatedReadActive = errors.New("query: a delegated read with this request id is still running")

// RunDelegatedReadInput is a read on a connection that the grant selects.
// RequestID is an opaque value that the server issues to name the read among the
// running ones of the same grant and client; it is not a request id of the client's
// protocol.
type RunDelegatedReadInput struct {
	RequestID    string
	ConnectionID int64
	SQL          string
}

// readKey names a running read. The request id alone never identifies one.
type readKey struct {
	accountID                    int64
	grantID, clientID, requestID string
}

func readKeyOf(p access.Principal, requestID string) readKey {
	c := p.Credential
	return readKey{p.Subject.ID, c.GrantID, c.ClientID, requestID}
}

// RunDelegatedRead authorizes one read statement as AuthorizeDelegatedRead does,
// runs it on a database session of its own, and returns the rows within the
// limits. The result's Exhausted is false when rows can be left on the target,
// and nothing can fetch them.
//
// The credential must be valid when the read starts, and its later expiry does not
// end the read. The grant and the account's access are checked again after the
// connect. The read ends at the first of the action time limit, the end of ctx, the expiry
// of the grant, and the grant's duration, which includes the connect. The session
// has ended or is closing when RunDelegatedRead returns, so it returns later than
// that end by the time the driver needs to stop and close. The error of a stopped
// read matches execution.ErrStopUnconfirmed when the target may still be running
// the statement, including when stopping a partial result.
func (s *Service) RunDelegatedRead(ctx context.Context, p access.Principal, in RunDelegatedReadInput) (*result.ResultSet, error) {
	start := time.Now()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	key := readKeyOf(p, in.RequestID)
	if _, active := s.reads.LoadOrStore(key, cancel); active {
		return nil, ErrDelegatedReadActive
	}
	defer s.reads.Delete(key)
	read, err := s.AuthorizeDelegatedRead(ctx, p, AuthorizeDelegatedReadInput{Ref: access.ConnRef{ConnectionID: in.ConnectionID}, SQL: in.SQL})
	if err != nil {
		return nil, err
	}
	ctx, cancel = context.WithDeadline(ctx, read.end(start))
	defer cancel()

	caps, ok := s.deps.Engines.Describe(read.driver)
	if !ok || !caps.Capabilities[engine.CapabilityReadOnly] {
		return nil, execution.ErrReadOnlyUnsupported
	}
	sc := scope(p, read.Ref)
	sc.GrantID = read.GrantID
	logAttrs := []any{
		slog.Int64("connection_id", in.ConnectionID), slog.String("grant_id", read.GrantID), slog.String("credential_id", read.CredentialID),
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.actions.take(read.GrantID, read.rateLimit); err != nil {
		s.deps.Logger.InfoContext(ctx, "agent action rate limit reached", logAttrs...)
		return nil, err
	}
	session, err := s.deps.Runtime.Open(ctx, execution.OpenRequest{Scope: sc, Ephemeral: true, ReadOnly: true, Limits: read.Limits, AgentLimits: read.agentLimits})
	if err != nil {
		if !errors.Is(err, execution.ErrAgentSessionLimit) {
			s.deps.Logger.WarnContext(ctx, "agent action connect failed", append(logAttrs, "code", "connect_failed")...)
		}
		return nil, err
	}
	logAttrs = append(logAttrs, slog.String("session_id", string(session.ID)))
	var rs *result.ResultSet
	var ran bool
	defer func() {
		cleanup := context.WithoutCancel(ctx)
		if closeErr := s.deps.Runtime.Close(cleanup, sc, session.ID); closeErr != nil {
			s.deps.Logger.WarnContext(cleanup, "delegated session close failed", logAttrs...)
		}
		if ran {
			s.emitAgentAction(cleanup, p, read, access.OperationQueriesRead, rs, err, time.Since(start))
		}
	}()
	// A revocation between the check above and Open found no session to end. From
	// here on it finds this one. The token was valid at admission; only this
	// in-flight recheck uses the read's deadline instead of token expiry.
	admitted := p
	admitted.Credential.ExpiresAt, _ = ctx.Deadline()
	read, err = s.AuthorizeDelegatedRead(ctx, admitted, AuthorizeDelegatedReadInput{Ref: read.Ref, SQL: in.SQL})
	if err != nil {
		return nil, err
	}
	ctx, cancel = context.WithDeadline(ctx, read.end(start))
	defer cancel()
	rs, err = s.runAgentAction(ctx, sc, session, in.SQL, read.Limits, start, logAttrs)
	ran = true
	return rs, err
}

func (s *Service) runAgentAction(ctx context.Context, sc execution.Scope, session execution.SessionInfo, sql string, limits execution.Limits, start time.Time, logAttrs []any) (*result.ResultSet, error) {
	// Closing a cursor stops the statement, but a buffered read that reached its
	// limit can first read the rest of the result.
	scan := limits
	if scan.MaxRows < math.MaxInt {
		scan.MaxRows++
	}
	out, err := s.deps.Runtime.Query(ctx, sc, execution.QueryRequest{
		SessionID: session.ID, SQL: sql, Limits: scan, UseCursor: true, RequireCursor: true, PageSize: scan.MaxRows,
	})
	if err == nil {
		err = s.deps.Runtime.CloseCursor(context.WithoutCancel(ctx), sc, session.ID, out.CursorID)
	}
	if err == nil {
		// A driver can return rows although its context is done.
		err = ctx.Err()
	}
	if err != nil {
		s.logExecuteFailure(ctx, session.Driver, err, start, logAttrs)
		return nil, err
	}
	if err := limitAgentResult(out.Result, limits); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The deadline can pass before the context's timer runs.
	if end, ok := ctx.Deadline(); ok && !time.Now().Before(end) {
		return nil, context.DeadlineExceeded
	}
	s.deps.Logger.InfoContext(ctx, "delegated read finished", append(logAttrs, "duration_ms", time.Since(start).Milliseconds(), "rows", out.Result.RowsReturned)...)
	return out.Result, nil
}

func (s *Service) emitAgentAction(ctx context.Context, p access.Principal, read DelegatedRead, operation string, rs *result.ResultSet, actionErr error, duration time.Duration) {
	outcome, reason := audit.OutcomeSuccess, ""
	rows, truncated := 0, false
	if actionErr != nil {
		outcome = audit.OutcomeFailure
		reason = agentActionReason(actionErr)
	} else {
		rows = rs.RowsReturned
		truncated = rs.Truncated
	}
	err := audit.Emit(ctx, s.deps.Audit, audit.Event{
		OrgID:          &read.Ref.OrgID,
		Actor:          audit.ActorFromPrincipal(p),
		Action:         "agent.action",
		Resource:       "connection",
		ResourceID:     strconv.FormatInt(read.Ref.ConnectionID, 10),
		Outcome:        outcome,
		DecisionReason: reason,
		Metadata: audit.WithRequestMetadata(p, map[string]string{
			"operation":    operation,
			"grant_id":     read.GrantID,
			"workspace_id": strconv.FormatInt(read.Ref.WorkspaceID, 10),
			"driver":       read.driver,
			"duration_ms":  strconv.FormatInt(duration.Milliseconds(), 10),
			"rows":         strconv.Itoa(rows),
			"truncated":    strconv.FormatBool(truncated),
		}),
	})
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "agent action audit event failed", slog.Int64("connection_id", read.Ref.ConnectionID), slog.String("grant_id", read.GrantID))
	}
}

func agentActionReason(err error) string {
	switch {
	case errors.Is(err, execution.ErrStopUnconfirmed):
		return "stop_unconfirmed"
	case errors.Is(err, context.DeadlineExceeded):
		return "timed_out"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, ErrRowTooLarge):
		return "result_too_large"
	case errors.Is(err, execution.ErrReadOnlyViolation):
		return "read_only_violation"
	default:
		return "failed"
	}
}

// end returns when a read that started at start must have ended.
func (r DelegatedRead) end(start time.Time) time.Time {
	if limit := start.Add(r.MaxDuration); r.MaxDuration > 0 && limit.Before(r.Deadline) {
		return limit
	}
	return r.Deadline
}

// CancelDelegatedRead stops the principal's running read with the request id and
// does not wait for it. Any credential of the account, grant and client that
// started a read can cancel it while that credential is valid. A read that is
// unknown or belongs to another owner is left untouched. It needs no permission,
// so a principal whose access was narrowed can still stop its read.
func (s *Service) CancelDelegatedRead(_ context.Context, p access.Principal, requestID string) {
	if !p.Credential.Kind.Delegated() || !time.Now().Before(p.Credential.ExpiresAt) {
		return
	}
	if cancel, ok := s.reads.Load(readKeyOf(p, requestID)); ok {
		cancel.(context.CancelFunc)()
	}
}
