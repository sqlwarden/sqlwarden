package query

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/execution"
)

// ErrDelegatedReadActive reports a delegated read whose request id its owner
// already uses for a read that is still running.
var ErrDelegatedReadActive = errors.New("query: a delegated read with this request id is still running")

// ErrServerDeadlineRequired reports a delegated read without a deadline from the
// server.
var ErrServerDeadlineRequired = errors.New("query: a delegated read needs a server deadline")

// RunDelegatedReadInput is a read on a connection that the grant selects.
// RequestID is an opaque value that the server issues to name the read among the
// running ones of the same grant and client; it is not a request id of the client's
// protocol. ServerDeadline is the latest end that the server allows. A limit that
// the client asks for can only shorten the read, through the context.
type RunDelegatedReadInput struct {
	RequestID      string
	ConnectionID   int64
	SQL            string
	ServerDeadline time.Time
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
// connect. The read ends at the first of ServerDeadline, the end of ctx, the expiry
// of the grant, and the grant's duration, which includes the connect. The session
// has ended or is closing when RunDelegatedRead returns, so it returns later than
// that end by the time the driver needs to stop and close. The error of a stopped
// read matches execution.ErrStopUnconfirmed when the target may still be running
// the statement, including when stopping a partial result.
func (s *Service) RunDelegatedRead(ctx context.Context, p access.Principal, in RunDelegatedReadInput) (*result.ResultSet, error) {
	if in.ServerDeadline.IsZero() {
		return nil, ErrServerDeadlineRequired
	}
	start := time.Now()
	ctx, cancel := context.WithDeadline(ctx, in.ServerDeadline)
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
	session, err := s.deps.Runtime.Open(ctx, execution.OpenRequest{Scope: sc, Ephemeral: true, ReadOnly: true, Limits: read.Limits, AgentLimits: read.agentLimits})
	if err != nil {
		return nil, err
	}
	logAttrs := []any{
		slog.Int64("connection_id", in.ConnectionID), slog.String("session_id", string(session.ID)),
		slog.String("grant_id", read.GrantID), slog.String("credential_id", read.CredentialID),
	}
	defer func() {
		if err := s.deps.Runtime.Close(context.WithoutCancel(ctx), sc, session.ID); err != nil {
			s.deps.Logger.WarnContext(ctx, "delegated session close failed", append(logAttrs, slog.Any("error", err))...)
		}
	}()
	// A revocation between the check above and Open found no session to end. From
	// here on it finds this one. The token was valid at admission; only this
	// in-flight recheck uses the read's server deadline instead of token expiry.
	admitted := p
	admitted.Credential.ExpiresAt = in.ServerDeadline
	read, err = s.AuthorizeDelegatedRead(ctx, admitted, AuthorizeDelegatedReadInput{Ref: read.Ref, SQL: in.SQL})
	if err != nil {
		return nil, err
	}
	ctx, cancel = context.WithDeadline(ctx, read.end(start))
	defer cancel()
	// Closing a cursor stops the statement, but a buffered read that reached its
	// limit can first read the rest of the result.
	out, err := s.deps.Runtime.Query(ctx, sc, execution.QueryRequest{
		SessionID: session.ID, SQL: in.SQL, Limits: read.Limits, UseCursor: true, RequireCursor: true, PageSize: read.Limits.MaxRows,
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
	out.Result.QueryCursorID = ""
	s.deps.Logger.InfoContext(ctx, "delegated read finished", append(logAttrs, "duration_ms", time.Since(start).Milliseconds(), "rows", out.Result.RowsReturned)...)
	return out.Result, nil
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
