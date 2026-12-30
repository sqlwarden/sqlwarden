package query

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/execution"
)

// ErrReadRequired distinguishes a classified change from missing connection access.
var ErrReadRequired = fmt.Errorf("read required: %w", ErrForbidden)

// ErrUnsupportedRead refuses scripts and statements without a supported read classification.
var ErrUnsupportedRead = fmt.Errorf("unsupported read: %w", ErrForbidden)

// AuthorizeDelegatedReadInput is a statement a delegated principal asks to run.
// Ref may name the connection only, and the grant then supplies the rest.
type AuthorizeDelegatedReadInput struct {
	Ref       access.ConnRef
	SQL       string
	PlainPlan bool
	// Estimate asks for the estimated plan of a bare read in the engine's own form.
	Estimate bool
}

// DelegatedRead is an authorized read with its owner and bounds. AccountID and
// GrantID, with the client of the grant, identify the owner. CredentialID only
// names the credential that asked for the read. The read must end at Deadline,
// when the grant expires, and may take MaxDuration at most.
type DelegatedRead struct {
	driver        string
	plan          estimatedPlan
	agentLimits   execution.AgentSessionLimits
	Ref           access.ConnRef
	AccountID     int64
	CredentialID  string
	GrantID       string
	Limits        execution.Limits
	MaxDuration   time.Duration
	Deadline      time.Time
	tokenDeadline time.Time

	sessionIdle     time.Duration
	transactionIdle time.Duration
}

type agentAuthorization = DelegatedRead

// AuthorizeDelegatedRead decides whether a delegated principal may run the
// statement now. It needs conn:dql, and it refuses every
// statement that is not a read with ErrForbidden, whatever the account holds. It
// does not use a database session or run the statement, and a later run needs a
// new decision.
func (s *Service) AuthorizeDelegatedRead(ctx context.Context, p access.Principal, in AuthorizeDelegatedReadInput) (DelegatedRead, error) {
	authz := access.BeginOperation(ctx)
	p, err := s.deps.Requirer.Delegate(authz, p, access.PermConnDQL)
	if err != nil {
		return DelegatedRead{}, err
	}
	grant, ok := p.Grant()
	if !ok {
		return DelegatedRead{}, ErrForbidden
	}
	if in.Ref.WorkspaceID == 0 {
		if in.Ref, err = s.deps.Requirer.GrantedConnection(authz, p, in.Ref.ConnectionID); err != nil {
			return DelegatedRead{}, err
		}
	}
	conn, ws, err := s.deps.Requirer.Connection(authz, p, in.Ref, access.PermConnDQL)
	if err != nil {
		return DelegatedRead{}, err
	}
	if err := validateExecute(ExecuteInput{SQL: in.SQL}); err != nil {
		return DelegatedRead{}, err
	}
	analyzer := s.deps.Analyzers.Classifier(conn.Driver)
	classification, err := analyzer.Classify(ctx, classifier.Request{SQL: in.SQL, PlainExplainOnly: true})
	if err != nil {
		return DelegatedRead{}, err
	}
	if classification.StatementCount != 1 {
		classification.Kind = classifier.KindUnknown
	}
	if classification.Kind != classifier.KindDQL {
		// The read ceiling denies every other class. Authorize it to record the denial.
		required, err := s.kindPermission(authz, p, in.Ref, ws, conn, classification.Kind)
		if errors.Is(err, ErrForbidden) {
			s.deps.Logger.WarnContext(ctx, "query permission denied", append(queryLogAttrs(p, in.Ref, ws, conn, classification), "required_permission", required)...)
		}
		if in.Estimate {
			return DelegatedRead{}, ErrEstimateUnavailable
		}
		if classification.Kind == classifier.KindDML || classification.Kind == classifier.KindDDL {
			return DelegatedRead{}, ErrReadRequired
		}
		return DelegatedRead{}, ErrUnsupportedRead
	}
	if in.PlainPlan {
		planner, ok := analyzer.(engine.ReadOnlyPlanner)
		if !ok || planner.CheckPlainPlan(ctx, in.SQL) != nil {
			return DelegatedRead{}, ErrUnsupportedRead
		}
	}
	var plan estimatedPlan
	if in.Estimate {
		if plan, err = s.estimate(ctx, conn.Driver, in.SQL, analyzer); err != nil {
			return DelegatedRead{}, err
		}
	}
	auth, err := s.agentBounds(ctx, p, in.Ref, conn, ws, grant, false)
	auth.plan = plan
	return auth, err
}

func (s *Service) agentBounds(ctx context.Context, p access.Principal, ref access.ConnRef, conn access.Connection, ws access.Workspace, grant access.Grant, metadataOnly bool) (agentAuthorization, error) {
	policy, err := s.deps.Settings.ForWorkspace(ctx, ws)
	if err != nil {
		return agentAuthorization{}, err
	}
	var lim execution.Limits
	if !metadataOnly {
		lim = limits(policy)
		lim.MaxRows = min(lim.MaxRows, policy.AgentMaxRows)
		lim.MaxBytes = min(lim.MaxBytes, policy.AgentMaxBytes)
		if lim.MaxRows <= 0 || lim.MaxBytes <= 0 || policy.AgentMaxActionsPerMinute <= 0 {
			return agentAuthorization{}, ErrForbidden
		}
		if grant.MaxRows > 0 {
			lim.MaxRows = min(lim.MaxRows, grant.MaxRows)
		}
		if grant.MaxBytes > 0 {
			lim.MaxBytes = min(lim.MaxBytes, grant.MaxBytes)
		}
	}
	duration := policy.AgentMaxDuration
	if duration <= 0 {
		return agentAuthorization{}, ErrForbidden
	}
	if grant.MaxDuration > 0 {
		duration = min(duration, grant.MaxDuration)
	}
	return agentAuthorization{
		Ref: ref, driver: conn.Driver, agentLimits: policy.AgentLimits,
		AccountID: p.Subject.ID, CredentialID: p.Credential.ID, GrantID: grant.ID,
		Limits: lim, MaxDuration: duration, Deadline: grant.ExpiresAt,
		sessionIdle: policy.AgentSessionIdle, transactionIdle: policy.AgentTransactionIdle,
	}, nil
}
