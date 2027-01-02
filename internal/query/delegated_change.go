package query

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution"
)

// RunDelegatedChangeInput requests one change per entry. ConfirmUnsafe permits
// an unfiltered update or delete. Atomic runs any number of entries in one
// transaction. It accepts only row changes and needs conn:dql and conn:dml.
type RunDelegatedChangeInput struct {
	ConnectionID  int64
	Statements    []string
	ConfirmUnsafe bool
	Atomic        bool
}

// ChangeResult reports applied, rolled_back, not_started or unknown, even on
// error. FailedStatement is one-based, or zero for a call-wide failure.
// RowsAffected holds the target counts on success.
type ChangeResult struct {
	Outcome         string
	FailedStatement int
	RowsAffected    []int64
}

// ErrChangeFailed reports a failed change. Its text does not expose target details.
var ErrChangeFailed = errors.New("query: change failed")

// ErrUnsupportedChange refuses statements that cannot run in the requested mode.
var ErrUnsupportedChange = fmt.Errorf("unsupported change: %w", ErrForbidden)

type agentChange struct {
	RunDelegatedChangeInput
	ChangeResult
	permissions []string
}

func (c *agentChange) batch() bool { return c.Atomic || len(c.Statements) > 1 }

// RunDelegatedChange checks all changes before opening a private agent session
// and again before execution. It applies one statement in auto-commit mode or
// uses one transaction for the list. Never retry an unknown result automatically.
func (s *Service) RunDelegatedChange(ctx context.Context, p access.Principal, in RunDelegatedChangeInput) (ChangeResult, error) {
	start := time.Now()
	c := &agentChange{RunDelegatedChangeInput: in, ChangeResult: ChangeResult{Outcome: "not_started"}}
	action := agentAction{operation: "queries:change", ref: access.ConnRef{ConnectionID: in.ConnectionID}, countRate: true, change: c,
		authorize: func(ctx context.Context, p access.Principal, ref access.ConnRef) (agentAuthorization, error) {
			return s.authorizeChange(ctx, p, ref, c)
		}}
	err := s.runAgentAction(ctx, p, action, start, func(ctx context.Context, session agentSession) (int, bool, error) {
		err := c.run(ctx, s.deps.Runtime, session, func(err error) error { return s.agentStatementError(session, err) })
		if (c.Outcome == "applied" || c.Outcome == "unknown") && slices.Contains(c.permissions, access.PermConnDDL) {
			cleanup := context.WithoutCancel(ctx)
			if purgeErr := s.deps.Navigator.PurgeSnapshots(cleanup, in.ConnectionID); purgeErr != nil {
				s.deps.Logger.WarnContext(cleanup, "schema cache purge failed", session.logAttrs...)
			}
		}
		var total int64
		for _, n := range c.RowsAffected {
			total += n
		}
		return int(total), false, err
	})
	if err != nil {
		err = changeError(err)
		if c.FailedStatement != 0 {
			err = fmt.Errorf("statement %d: %w", c.FailedStatement, err)
		}
	}
	return c.ChangeResult, err
}

func (s *Service) authorizeChange(ctx context.Context, p access.Principal, ref access.ConnRef, c *agentChange) (agentAuthorization, error) {
	if len(c.Statements) == 0 {
		return agentAuthorization{}, ErrValidation
	}
	authz := access.BeginOperation(ctx)
	metadata, err := s.deps.Requirer.DelegateMetadata(authz, p)
	if err != nil {
		return agentAuthorization{}, err
	}
	grant, ok := metadata.Grant()
	if !ok {
		return agentAuthorization{}, ErrForbidden
	}
	if ref.WorkspaceID == 0 {
		ref, err = s.deps.Requirer.GrantedConnection(authz, metadata, ref.ConnectionID)
		if err != nil {
			return agentAuthorization{}, err
		}
	}
	conn, ws, err := s.deps.Requirer.ResolveConnection(authz, metadata, ref)
	if err != nil {
		return agentAuthorization{}, err
	}
	caps, ok := s.deps.Engines.Describe(conn.Driver)
	if !ok || !caps.Capabilities[engine.CapabilityReadOnly] {
		return agentAuthorization{}, ErrUnsupportedChange
	}
	c.permissions = nil
	analyzer := s.deps.Analyzers.Classifier(conn.Driver)
	classify := func(ctx context.Context, sql string) (classifier.Result, error) {
		return analyzer.Classify(ctx, classifier.Request{SQL: sql, AgentChange: true})
	}
	if c.batch() {
		batch, ok := analyzer.(transaction.AtomicBatch)
		if !ok {
			return agentAuthorization{}, ErrUnsupportedChange
		}
		classify = batch.ClassifyBatchEntry
	}
	allow := func(kind classifier.Kind) error { return s.allowChange(authz, p, ref, ws, conn, c, kind) }
	if c.Atomic {
		for _, kind := range []classifier.Kind{classifier.KindDQL, classifier.KindDML} {
			if err := allow(kind); err != nil {
				return agentAuthorization{}, err
			}
		}
	}
	for i, sql := range c.Statements {
		c.FailedStatement = i + 1
		if err := ctx.Err(); err != nil {
			return agentAuthorization{}, err
		}
		cl, err := classify(ctx, sql)
		if err != nil {
			return agentAuthorization{}, err
		}
		if cl.StatementCount != 1 || cl.Kind != classifier.KindDML && (c.Atomic || cl.Kind != classifier.KindDDL) {
			return agentAuthorization{}, ErrUnsupportedChange
		}
		if err := allow(cl.Kind); err != nil {
			return agentAuthorization{}, err
		}
		if cl.Kind == classifier.KindDML && !c.ConfirmUnsafe {
			if err := s.refuseUnsafe(ctx, conn.Driver, sql, queryLogAttrs(p, ref, ws, conn, cl)); err != nil {
				return agentAuthorization{}, err
			}
		}
	}
	c.FailedStatement = 0
	return s.agentBounds(ctx, metadata, ref, conn, ws, grant, false)
}

// allowChange authorizes the permission for kind once and records it for the event.
func (s *Service) allowChange(ctx context.Context, p access.Principal, ref access.ConnRef, ws access.Workspace, conn access.Connection, c *agentChange, kind classifier.Kind) error {
	perm := permissionForKind(kind)
	if slices.Contains(c.permissions, perm) {
		return nil
	}
	actor, err := s.deps.Requirer.Delegate(ctx, p, perm)
	if err != nil {
		return err
	}
	if _, err = s.kindPermission(ctx, actor, ref, ws, conn, kind); err != nil {
		return err
	}
	c.permissions = append(c.permissions, perm)
	return nil
}

func (c *agentChange) run(ctx context.Context, r Runtime, session agentSession, diagnose func(error) error) error {
	sc, id := session.scope, session.info.ID
	if c.batch() {
		if _, err := r.SetMode(ctx, sc, id, execution.TxModeManual); err != nil {
			return changeError(err)
		}
	}
	rows := make([]int64, len(c.Statements))
	var err error
	for i, sql := range c.Statements {
		if err = ctx.Err(); err != nil {
			if i == 0 {
				return err
			}
			break
		}
		var res execution.ExecuteResult
		res, err = r.Execute(ctx, sc, execution.ExecuteRequest{SessionID: id, SQL: sql, Limits: session.limits})
		if err != nil {
			c.FailedStatement = i + 1
			break
		}
		if res.Result.RowsAffected != nil {
			rows[i] = *res.Result.RowsAffected
		}
	}
	if c.batch() {
		if err == nil {
			err = ctx.Err()
		}
		if errors.Is(err, execution.ErrAgentRolledBack) {
			c.Outcome = "rolled_back"
			return changeError(err)
		}
		if err != nil {
			if _, rollbackErr := r.Rollback(context.WithoutCancel(ctx), sc, id); rollbackErr != nil {
				c.Outcome = "unknown"
				return execution.ErrOutcomeUnknown
			}
			c.Outcome = "rolled_back"
			return changeError(diagnose(err))
		}
		_, err = r.Commit(ctx, sc, id)
	}
	if err != nil {
		if !c.batch() && errors.Is(err, execution.ErrNotStarted) {
			return execution.ErrNotStarted
		}
		// Even a target error can follow durable changes in native auto-commit.
		c.Outcome = "unknown"
		return execution.ErrOutcomeUnknown
	}
	c.Outcome = "applied"
	c.RowsAffected = rows
	return nil
}

func changeError(err error) error {
	if _, ok := AgentStatementDiagnostic(err); ok {
		return err
	}
	var rate *AgentActionRateError
	if errors.As(err, &rate) {
		return rate
	}
	for _, safe := range []error{ErrUnsupportedChange, ErrUnsafeConfirmation, ErrForbidden, ErrNotFound, ErrValidation, ErrAgentSessionLimit, context.DeadlineExceeded, context.Canceled, execution.ErrNotStarted, execution.ErrOutcomeUnknown} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	return ErrChangeFailed
}

func (c *agentChange) auditMetadata(fields map[string]string) {
	fields["permission"] = strings.Join(c.permissions, ",")
	fields["mode"] = "apply"
	fields["statement_count"] = strconv.Itoa(len(c.Statements))
	fields["result"] = c.Outcome
}
