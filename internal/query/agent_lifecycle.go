package query

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/execution"
)

// HasOwnedAgentSession reports whether this delegated account, grant and client
// still own an open database session. It only reads in-memory ownership for tool
// discovery; every session call must still authorize and check its deadlines.
func (s *Service) HasOwnedAgentSession(ctx context.Context, p access.Principal) bool {
	if ctx.Err() != nil || !p.Credential.Kind.Delegated() {
		return false
	}
	owned := false
	s.agents.Range(func(k, state any) bool {
		key := k.(readKey)
		owned = key == readKeyOf(p, key.requestID) && !state.(*interactive).closed.Load()
		return !owned
	})
	return owned
}

func (s *Service) listInteractive(ctx context.Context, p access.Principal, includeDeadlines bool) (AgentResult, error) {
	if _, _, err := s.deps.Requirer.DelegateConnectionList(ctx, p); err != nil {
		return AgentResult{}, err
	}
	items := []AgentStatus{}
	s.agents.Range(func(k, state any) bool {
		key := k.(readKey)
		if key != readKeyOf(p, key.requestID) {
			return true
		}
		a := state.(*interactive)
		auth, _, err := s.authorizeInteractive(ctx, p, a.auth.Ref, a, AgentRequest{Operation: "list_sessions"})
		if err != nil {
			return true
		}
		if v, ok := a.listedStatus(auth, includeDeadlines); ok && !a.closed.Load() {
			items = append(items, v)
		}
		return true
	})
	return AgentResult{Sessions: &items}, nil
}

func (a *interactive) listedStatus(auth agentAuthorization, includeDeadlines bool) (AgentStatus, bool) {
	if !a.TryLock() {
		v := a.publishedStatus()
		v.Busy = true
		return v, time.Now().Before(auth.Deadline)
	}
	defer a.Unlock()
	now := time.Now()
	current := a.listingDeadlines(auth, now)
	if current.closeDue(now) {
		return AgentStatus{}, false
	}
	v := a.view(now)
	if includeDeadlines {
		v.SessionIdleDeadlineAt = current.closeAt.UTC()
		if now.Before(current.rollbackAt) {
			v.TransactionIdleDeadlineAt = current.rollbackAt.UTC()
		}
	}
	return *v, true
}

// Cleanup expires the prior limits before it refreshes policy. A longer
// limit can take effect only if a scheduled check precedes that expiry.
// Apply the caps to a copy so listing neither refreshes nor rearms cleanup.
func (a *interactive) listingDeadlines(auth agentAuthorization, now time.Time) idleDeadlines {
	check := a.nextCheck
	if check.Before(now) {
		check = now
	}
	prior := a.idleDeadlines(a.idleAuth)
	if !check.Before(prior.closeAt) {
		auth.sessionIdle = min(auth.sessionIdle, a.idleAuth.sessionIdle)
	}
	if prior.rollbackDue(check) {
		auth.transactionIdle = min(auth.transactionIdle, a.idleAuth.transactionIdle)
	}
	if prior.grantExpiry.Before(auth.Deadline) {
		auth.Deadline = prior.grantExpiry
	}
	current := a.idleDeadlines(auth)
	if prior.closeDue(check) {
		// The scheduled check will close before it can adopt a new rollback deadline.
		current.rollbackAt = time.Time{}
	}
	return current
}

func (a *interactive) publishedStatus() AgentStatus {
	v := *a.snapshot.Load()
	v.Idle = int64(time.Since(a.created).Seconds()) - v.Age
	v.Age += v.Idle
	return v
}

func (a *interactive) publish() {
	a.snapshot.Store(a.view(a.last))
}

// A refreshed token can have different limits. Only the underlying grant and
// account decide retention; this check never authorizes client work.
func (a *interactive) checkAccess(ctx context.Context, s *Service) error {
	if a.closed.Load() {
		return ErrNotFound
	}
	p := a.owner
	p.Credential.ExpiresAt = a.auth.Deadline
	p.Credential.Operations = nil
	ctx, cancel := context.WithTimeout(ctx, a.idleAuth.MaxDuration)
	defer cancel()
	auth, _, err := s.authorizeInteractive(ctx, p, a.auth.Ref, a, AgentRequest{Operation: "commit"})
	if err != nil {
		if errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) || a.native() && errors.Is(err, ErrNativeUnavailable) {
			a.close(s, "access_lost")
			a.clear()
		}
		return err
	}
	a.idleAuth = auth
	return nil
}

func (a *interactive) native() bool { return a.status.Mode == "native" }

func (a *interactive) perform(ctx context.Context, s *Service, session agentSession, in AgentRequest, perms []string, out *AgentResult) error {
	if a.native() {
		return a.performNative(ctx, s, session, in, out)
	}
	r, scope, id := s.deps.Runtime, session.scope, session.info.ID
	if in.Operation == "close_session" {
		a.closed.Store(true)
		a.status.Reason = "closed"
		a.reason.Store(new("closed"))
		go func() { _ = r.Close(context.Background(), scope, id) }()
		select {
		case <-a.done:
			out.Outcome = a.outcome
		case <-ctx.Done():
			out.Outcome = "unknown"
		}
		a.clear()
		if out.Outcome == "unknown" {
			return ErrAgentUnknown
		}
		return nil
	}
	if in.Operation != "execute_in_session" {
		if !a.status.Open {
			if a.status.Reason == "transaction_idle_timeout" {
				out.Outcome = "rolled_back"
				return ErrAgentIdle
			}
			return execution.ErrTransactionLost
		}
		finish := r.Commit
		out.Outcome = "committed"
		if in.Operation == "rollback" {
			finish = r.Rollback
			out.Outcome = "rolled_back"
		}
		ddl := slices.Contains(a.pending, access.PermConnDDL)
		done := make(chan bool, 1)
		go func() {
			_, err := finish(ctx, scope, id)
			if ddl {
				a.purge(s)
			}
			done <- err == nil
		}()
		var confirmed bool
		select {
		case confirmed = <-done:
		case <-ctx.Done():
			a.closed.Store(true)
			a.reason.Store(new("unknown"))
			go func() { <-done; _ = r.Close(context.Background(), scope, id) }()
			a.clear()
			out.Outcome = "unknown"
			return ErrAgentUnknown
		}
		a.clear()
		if !confirmed {
			out.Outcome = "unknown"
			a.close(s, "unknown")
			return ErrAgentUnknown
		}
		return nil
	}
	return a.statement(ctx, s, session, in, perms, out)
}

func (a *interactive) statement(ctx context.Context, s *Service, session agentSession, in AgentRequest, perms []string, out *AgentResult) error {
	r, scope, id := s.deps.Runtime, session.scope, session.info.ID
	var err error
	if perms[0] == access.PermConnDQL {
		var res execution.QueryResult
		res, err = r.Query(ctx, scope, execution.QueryRequest{SessionID: id, SQL: in.SQL, Limits: session.limits})
		if err == nil {
			out.Result = res.Result
			out.Result.Exhausted = new(!out.Result.Truncated)
		}
	} else {
		var res execution.ExecuteResult
		res, err = r.Execute(ctx, scope, execution.ExecuteRequest{SessionID: id, SQL: in.SQL, Limits: session.limits})
		if err == nil {
			out.Rows = res.Result.RowsAffected
		}
		if perms[0] == access.PermConnDDL && a.status.Mode == "auto" {
			a.purge(s)
		}
	}
	if errors.Is(err, ErrAgentUnknown) || errors.Is(err, ErrStopUnconfirmed) || errors.Is(err, execution.ErrAgentRolledBack) {
		a.clear()
		a.close(s, "statement_failed")
		if errors.Is(err, execution.ErrAgentRolledBack) {
			out.Outcome = "rolled_back"
			return execution.ErrAgentRolledBack
		}
		out.Outcome = "unknown"
		return ErrAgentUnknown
	}
	st, statusErr := r.Status(context.WithoutCancel(ctx), scope, id)
	if statusErr != nil {
		out.Result = nil
		out.Rows = nil
		a.close(s, "unavailable")
		return ErrAgentUnknown
	}
	staged := st.PendingStatements > a.status.Pending
	a.status.Open, a.status.Pending = st.Open, st.PendingStatements

	if st.Open && (err == nil || staged) {
		for _, perm := range perms {
			if !slices.Contains(a.pending, perm) {
				a.pending = append(a.pending, perm)
			}
		}
	}
	if err != nil && a.status.Mode == "auto" && a.status.Access == "read_write" && !errors.Is(err, execution.ErrNotStarted) {
		a.close(s, "unknown")
		out.Outcome = "unknown"
		return ErrAgentUnknown
	}
	if err == nil && ctx.Err() != nil {
		out.Result = nil
		return ctx.Err()
	}
	if err == nil && out.Result != nil {
		envelope, _ := json.Marshal(a.view(time.Now()))
		session.limits.MaxBytes -= int64(len(envelope) + len(`,"result":`))
		err = limitAgentResult(out.Result, session.limits)
		if err != nil {
			out.Result = nil
		}
	}
	return s.agentStatementError(session, err)
}

func (a *interactive) purge(s *Service) {
	if s.deps.Navigator.PurgeSnapshots(context.Background(), a.auth.Ref.ConnectionID) != nil {
		s.deps.Logger.Warn("schema cache purge failed", a.logAttrs...)
	}
}

func (a *interactive) clear() { a.status.Open = false; a.status.Pending = 0; a.pending = nil }

func (a *interactive) close(s *Service, reason string) {
	a.closed.Store(true)
	a.reason.CompareAndSwap(nil, &reason)
	a.status.Reason = reason
	_ = s.closeAgentAction(context.Background(), a.agentSession, a.native())
}

func (a *interactive) ended(s *Service, rollback, unknown bool, reason string) {
	a.closed.Store(true)
	if timer := a.timer.Load(); timer != nil {
		timer.Stop()
	}
	defer close(a.done)
	if !a.active.Load() {
		return
	}
	key := readKeyOf(a.owner, string(a.info.ID))
	defer s.agents.Delete(key)
	a.outcome = "closed"
	if rollback {
		a.outcome = "rolled_back"
	}
	if unknown {
		a.outcome = "unknown"
	}
	if cause := a.reason.Load(); cause != nil && *cause == "idle_timeout" {
		s.idleNotices.record(key, a)
	}
	if rollback {
		if reason == "" {
			reason = "session_ended"
		}
		if r := a.reason.Load(); r != nil {
			reason = *r
		}
		a.auditRollback(s, reason, unknown)
	}
}

func (a *interactive) auditRollback(s *Service, reason string, unknown bool) {
	var err error
	if unknown {
		err = ErrAgentUnknown
	}
	s.emitAgentAction(context.Background(), a.owner, a.auth, agentAction{operation: "queries:rollback", reason: reason}, 0, false, err, 0)
}

type idleDeadlines struct {
	closeAt, rollbackAt, grantExpiry time.Time
}

func (a *interactive) idleDeadlines(auth agentAuthorization) idleDeadlines {
	idle, expiry := auth.sessionIdle, auth.Deadline
	if a.native() {
		// A native transaction may be open. Enforce its idle cap by ending
		// the entire session rather than issuing a transaction command.
		if auth.transactionIdle > 0 {
			idle = min(idle, auth.transactionIdle)
		}
		expiry = a.nativeDeadline(expiry)
	}
	d := idleDeadlines{closeAt: a.last.Add(idle), grantExpiry: expiry}
	if rollback := a.last.Add(auth.transactionIdle); a.status.Open && rollback.Before(d.closeAt) {
		d.rollbackAt = rollback
	}
	return d
}

func (d idleDeadlines) closeDue(now time.Time) bool {
	return !now.Before(d.grantExpiry) || !now.Before(d.closeAt)
}

func (d idleDeadlines) rollbackDue(now time.Time) bool {
	return !d.rollbackAt.IsZero() && !now.Before(d.rollbackAt)
}

func (a *interactive) expire(s *Service, now time.Time) bool {
	d := a.idleDeadlines(a.idleAuth)
	if d.closeDue(now) {
		reason := "idle_timeout"
		if !now.Before(a.idleAuth.Deadline) {
			reason = "grant_expired"
		} else if a.native() && !now.Before(d.grantExpiry) {
			reason = "credential_expired"
		}
		a.close(s, reason)
		a.clear()
		return true
	}
	if d.rollbackDue(now) {
		_, err := s.deps.Runtime.Rollback(context.Background(), a.scope, a.info.ID)
		a.clear()
		a.status.Reason = "transaction_idle_timeout"
		a.publish()
		if errors.Is(err, execution.ErrTransactionLost) {
			return true
		}
		a.auditRollback(s, a.status.Reason, err != nil)
		if err != nil {
			a.close(s, "unknown")
			return true
		}
	}
	return false
}

func (a *interactive) schedule(s *Service) {
	d := a.idleDeadlines(a.idleAuth)
	end := d.closeAt
	if !d.rollbackAt.IsZero() {
		end = d.rollbackAt
	}
	if d.grantExpiry.Before(end) {
		end = d.grantExpiry
	}
	now := time.Now()
	wait := end.Sub(now)
	if a.active.Load() {
		wait = min(wait, execution.ReapInterval)
	}
	a.nextCheck = now.Add(wait)
	timer := time.AfterFunc(wait, func() {
		a.Lock()
		defer a.Unlock()
		if a.closed.Load() || a.expire(s, time.Now()) {
			return
		}
		if a.active.Load() {
			_ = a.checkAccess(context.Background(), s)
		}
		if !a.closed.Load() && !a.expire(s, time.Now()) {
			a.schedule(s)
		}
	})
	if old := a.timer.Swap(timer); old != nil {
		old.Stop()
	}
	if a.closed.Load() {
		timer.Stop()
	}
}
