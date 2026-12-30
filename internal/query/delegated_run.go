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
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution"
)

// ErrStopUnconfirmed means the database has not confirmed that a statement stopped.
var ErrStopUnconfirmed = execution.ErrStopUnconfirmed

// ErrAgentSessionLimit indicates that an agent session slot is not available.
var ErrAgentSessionLimit = execution.ErrAgentSessionLimit

// ErrReadOnlyUnsupported means the connection cannot run a delegated read.
var ErrReadOnlyUnsupported = execution.ErrReadOnlyUnsupported

// ErrManualCommitUnsupported means the target did not pass manual commit preflight.
var ErrManualCommitUnsupported = execution.ErrManualCommitUnsupported

// ErrDelegatedReadActive reports a delegated read whose request id its owner
// already uses for a read that is still running.
var ErrDelegatedReadActive = errors.New("query: a delegated read with this request id is still running")

// RunDelegatedReadInput is a read on a connection that the grant selects.
// RequestID is an opaque value that the server issues to name the read among the
// running ones of the same grant and client; it is not a request id of the client's
// protocol. A positive MaxRows narrows the effective row limit.
type RunDelegatedReadInput struct {
	RequestID    string
	ConnectionID int64
	SQL          string
	MaxRows      int
	PlainPlan    bool
	// Estimate returns the estimated plan of a bare read. It never runs the read.
	Estimate bool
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
	run := in
	var plan estimatedPlan
	action := agentAction{
		operation: "queries:read", ref: access.ConnRef{ConnectionID: in.ConnectionID},
		readOnly: true, countRate: true, requestID: &in.RequestID,
		authorize: func(ctx context.Context, p access.Principal, ref access.ConnRef) (agentAuthorization, error) {
			auth, err := s.AuthorizeDelegatedRead(ctx, p, AuthorizeDelegatedReadInput{Ref: ref, SQL: in.SQL, PlainPlan: in.PlainPlan, Estimate: in.Estimate})
			plan = auth.plan
			return auth, err
		},
	}
	var rs *result.ResultSet
	err := s.runAgentAction(ctx, p, action, start, func(ctx context.Context, session agentSession) (int, bool, error) {
		var err error
		if in.Estimate {
			if session.info.Driver != plan.driver {
				return 0, false, ErrEstimateUnavailable
			}
			run.SQL, run.PlainPlan = plan.sql, plan.native
		}
		if in.MaxRows > 0 {
			session.limits.MaxRows = min(session.limits.MaxRows, in.MaxRows)
		}
		rs, err = s.runAgentRead(ctx, session, run, start)
		if err != nil {
			return 0, false, err
		}
		return rs.RowsReturned, rs.Truncated, nil
	})
	return rs, err
}

type agentAction struct {
	existing                          *agentSession
	ended                             func(bool, bool, string)
	reason                            string
	change                            *agentChange
	analyze                           bool
	autoCommit                        bool
	manualCommit                      bool
	native                            bool
	operation                         string
	ref                               access.ConnRef
	readOnly, metadataOnly, countRate bool
	requestID                         *string // Only reads can be cancelled by id, including the empty id.
	authorize                         func(context.Context, access.Principal, access.ConnRef) (agentAuthorization, error)
}

type agentSession struct {
	scope    execution.Scope
	info     execution.SessionInfo
	limits   execution.Limits
	logAttrs []any
}

func (s *Service) runAgentAction(ctx context.Context, p access.Principal, action agentAction, start time.Time, work func(context.Context, agentSession) (int, bool, error)) (err error) {
	if action.countRate && p.Credential.Kind.Delegated() {
		if err := s.takeAgentAction(ctx, p, action.ref.ConnectionID); err != nil {
			return err
		}
	}
	if action.requestID != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		key := readKeyOf(p, *action.requestID)
		if _, active := s.reads.LoadOrStore(key, cancel); active {
			return ErrDelegatedReadActive
		}
		defer s.reads.Delete(key)
	}
	auth, err := action.authorize(ctx, p, action.ref)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithDeadline(ctx, auth.end(start))
	defer cancel()
	if action.existing != nil {
		session := *action.existing
		session.limits = auth.Limits
		rows, truncated, err := work(ctx, session)
		s.emitAgentAction(context.WithoutCancel(ctx), p, auth, action, rows, truncated, err, time.Since(start))
		return err
	}
	session, err := s.openAgentSession(ctx, p, action, auth)
	if err != nil {
		return err
	}
	var rows int
	var truncated, ran bool
	defer func() {
		if action.ended != nil && err == nil {
			return
		}
		cleanup := context.WithoutCancel(ctx)
		if s.finishAgentAction(cleanup, session, action.native) && ran {
			err = ErrAgentUnknown
		}
		if ran && action.ended == nil {
			s.emitAgentAction(cleanup, p, auth, action, rows, truncated, err, time.Since(start))
		}
	}()
	// A revocation before Open found no session to end. Only this in-flight
	// recheck uses the action deadline instead of token expiry.
	initialDriver := auth.driver
	admitted := p
	if !action.native {
		admitted.Credential.ExpiresAt, _ = ctx.Deadline()
	}
	auth, err = action.authorize(ctx, admitted, auth.Ref)
	if err != nil {
		return err
	}
	ctx, cancel = context.WithDeadline(ctx, auth.end(start))
	defer cancel()
	if err := action.checkDriver(ctx, initialDriver, auth.driver, session.info.Driver); err != nil {
		return err
	}
	session.limits = auth.Limits
	ran = true
	rows, truncated, err = work(ctx, session)
	return err
}

func (s *Service) finishAgentAction(ctx context.Context, session agentSession, native bool) bool {
	if err := s.closeAgentAction(ctx, session, native); err != nil {
		s.deps.Logger.WarnContext(ctx, "agent session close failed", session.logAttrs...)
		return native
	}
	return false
}

func (s *Service) closeAgentAction(ctx context.Context, session agentSession, native bool) error {
	if native {
		return s.closeNative(ctx, session)
	}
	return s.deps.Runtime.Close(ctx, session.scope, session.info.ID)
}

func (a agentAction) checkDriver(ctx context.Context, initial, current, opened string) error {
	if (a.change != nil || a.ended != nil) && opened != current {
		return ErrUnsupportedChange
	}
	if a.native {
		if opened != current || initial != current {
			return ErrNativeUnavailable
		}
		return ctx.Err()
	}
	if a.analyze {
		if opened != current || initial != current {
			return ErrAnalyzeUnavailable
		}
		return ctx.Err()
	}
	return nil
}

func (s *Service) openAgentSession(ctx context.Context, p access.Principal, action agentAction, auth agentAuthorization) (agentSession, error) {
	// Metadata loading does not use the target's read-only mode.
	if action.readOnly && !action.metadataOnly {
		caps, ok := s.deps.Engines.Describe(auth.driver)
		if !ok || !caps.Capabilities[engine.CapabilityReadOnly] {
			return agentSession{}, execution.ErrReadOnlyUnsupported
		}
		if err := ctx.Err(); err != nil {
			return agentSession{}, err
		}
	}
	sc := scope(p, auth.Ref)
	sc.GrantID = auth.GrantID
	logAttrs := []any{
		slog.String("operation", action.operation),
		slog.Int64("connection_id", auth.Ref.ConnectionID), slog.String("grant_id", auth.GrantID), slog.String("credential_id", auth.CredentialID),
	}
	if action.metadataOnly {
		if err := s.takeSchemaSlot(ctx, p, auth.Ref.ConnectionID, true); err != nil {
			return agentSession{}, err
		}
	}
	req := execution.OpenRequest{Scope: sc, Ephemeral: true, AgentEnded: action.ended, AgentAutoCommit: action.autoCommit, AgentNative: action.native, ReadOnly: action.readOnly, Analyze: action.analyze, Limits: auth.Limits, AgentLimits: auth.agentLimits}
	if action.manualCommit {
		_, req.AgentManualCommit = s.deps.Analyzers.Classifier(auth.driver).(transaction.ManualCommitSession)
	}
	session, err := s.deps.Runtime.Open(ctx, req)
	if err != nil {
		if !errors.Is(err, execution.ErrAgentSessionLimit) {
			s.deps.Logger.WarnContext(ctx, "agent action connect failed", append(logAttrs, "code", "connect_failed")...)
		}
		return agentSession{}, err
	}
	logAttrs = append(logAttrs, slog.String("session_id", string(session.ID)))
	return agentSession{scope: sc, info: session, logAttrs: logAttrs}, nil
}

func (s *Service) runAgentRead(ctx context.Context, agent agentSession, in RunDelegatedReadInput, start time.Time) (*result.ResultSet, error) {
	sc, session, limits, logAttrs := agent.scope, agent.info, agent.limits, agent.logAttrs
	// Closing a cursor stops the statement, but a buffered read that reached its
	// limit can first read the rest of the result.
	scan := limits
	if scan.MaxRows < math.MaxInt {
		scan.MaxRows++
	}
	out, err := s.deps.Runtime.Query(ctx, sc, execution.QueryRequest{
		SessionID: session.ID, SQL: in.SQL, Limits: scan, PlainPlan: in.PlainPlan, UseCursor: !in.PlainPlan, RequireCursor: !in.PlainPlan, PageSize: scan.MaxRows,
	})
	if err != nil {
		s.logExecuteFailure(ctx, session.Driver, err, start, logAttrs)
		if !in.PlainPlan {
			err = s.agentStatementError(agent, err)
		}
		return nil, err
	}
	if !in.PlainPlan {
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

func (s *Service) emitAgentAction(ctx context.Context, p access.Principal, auth agentAuthorization, action agentAction, rows int, truncated bool, actionErr error, duration time.Duration) {
	outcome, reason := audit.OutcomeSuccess, ""
	if actionErr != nil {
		outcome = audit.OutcomeFailure
		reason = agentActionReason(actionErr)
		rows, truncated = 0, false
	}
	event := audit.Event{
		OrgID:          &auth.Ref.OrgID,
		Actor:          audit.ActorFromPrincipal(p),
		Action:         "agent.action",
		Resource:       "connection",
		ResourceID:     strconv.FormatInt(auth.Ref.ConnectionID, 10),
		Outcome:        outcome,
		DecisionReason: reason,
		Metadata: audit.WithRequestMetadata(p, map[string]string{
			"operation":    action.operation,
			"grant_id":     auth.GrantID,
			"workspace_id": strconv.FormatInt(auth.Ref.WorkspaceID, 10),
			"driver":       auth.driver,
			"duration_ms":  strconv.FormatInt(duration.Milliseconds(), 10),
			"rows":         strconv.Itoa(rows),
			"truncated":    strconv.FormatBool(truncated),
		}),
	}
	if action.native {
		event.Metadata["mode"] = "native"
	}
	if action.analyze {
		event.Metadata["mode"] = "analyze"
	}
	if action.reason != "" {
		event.Metadata["reason"] = action.reason
	}
	if errors.Is(actionErr, execution.ErrOutcomeUnknown) {
		event.DecisionReason = "unknown"
	}
	if action.change != nil {
		action.change.auditMetadata(event.Metadata)
		if action.change.Outcome == "unknown" {
			event.DecisionReason = "unknown"
		}
	}
	if err := audit.Emit(ctx, s.deps.Audit, event); err != nil {
		s.deps.Logger.WarnContext(ctx, "agent action audit event failed", slog.Int64("connection_id", auth.Ref.ConnectionID), slog.String("grant_id", auth.GrantID))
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
	case errors.Is(err, ErrAnalyzeUnavailable):
		return "analyze_unavailable"
	case errors.Is(err, ErrRowTooLarge):
		return "result_too_large"
	case errors.Is(err, execution.ErrReadOnlyViolation):
		return "read_only_violation"
	default:
		return "failed"
	}
}

func (r agentAuthorization) end(start time.Time) time.Time {
	deadline := r.Deadline
	if !r.tokenDeadline.IsZero() && r.tokenDeadline.Before(deadline) {
		deadline = r.tokenDeadline
	}
	if limit := start.Add(r.MaxDuration); r.MaxDuration > 0 && limit.Before(deadline) {
		return limit
	}
	return deadline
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
