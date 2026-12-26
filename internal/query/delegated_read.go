package query

import (
	"context"
	"errors"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/execution"
)

// AuthorizeDelegatedReadInput is a statement a delegated principal asks to run.
// Ref may name the connection only, and the grant then supplies the rest.
type AuthorizeDelegatedReadInput struct {
	Ref access.ConnRef
	SQL string
}

// DelegatedRead is an authorized read with its owner and bounds. AccountID and
// GrantID, with the client of the grant, identify the owner. CredentialID only
// names the credential that asked for the read. The read must end at Deadline,
// when the grant expires, and may take MaxDuration at most.
type DelegatedRead struct {
	rateLimit    int
	driver       string
	agentLimits  execution.AgentSessionLimits
	Ref          access.ConnRef
	AccountID    int64
	CredentialID string
	GrantID      string
	Limits       execution.Limits
	MaxDuration  time.Duration
	Deadline     time.Time
}

// AuthorizeDelegatedRead decides whether a delegated principal may run the
// statement now. It needs access.OperationQueriesRead, and it refuses every
// statement that is not a read with ErrForbidden, whatever the account holds. It
// does not use a database session or run the statement, and a later run needs a
// new decision.
func (s *Service) AuthorizeDelegatedRead(ctx context.Context, p access.Principal, in AuthorizeDelegatedReadInput) (DelegatedRead, error) {
	authz := access.BeginOperation(ctx)
	p, err := s.deps.Requirer.Delegate(authz, p, access.OperationQueriesRead)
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
	conn, ws, err := s.runtimeConnection(authz, p, in.Ref)
	if err != nil {
		return DelegatedRead{}, err
	}
	if err := validateExecute(ExecuteInput{SQL: in.SQL}); err != nil {
		return DelegatedRead{}, err
	}
	classification, err := s.deps.Analyzers.Classifier(conn.Driver).Classify(ctx, classifier.Request{SQL: in.SQL})
	if err != nil {
		return DelegatedRead{}, err
	}
	if classification.Kind != classifier.KindDQL {
		p.Ceiling = &access.ScopeSet{}
	}
	hasBroadExecute := s.can(authz, p, in.Ref, ws, conn, access.PermConnExecute)
	if required, err := s.kindPermission(authz, p, in.Ref, ws, conn, classification.Kind, hasBroadExecute); err != nil {
		if errors.Is(err, ErrForbidden) {
			s.deps.Logger.WarnContext(ctx, "query permission denied", append(queryLogAttrs(p, in.Ref, ws, conn, classification), "required_permission", required)...)
		}
		return DelegatedRead{}, err
	}
	policy, err := s.deps.Settings.ForWorkspace(ctx, ws)
	if err != nil {
		return DelegatedRead{}, err
	}
	lim := limits(policy)
	lim.MaxRows = min(lim.MaxRows, policy.AgentMaxRows)
	lim.MaxBytes = min(lim.MaxBytes, policy.AgentMaxBytes)
	if lim.MaxRows <= 0 || lim.MaxBytes <= 0 || policy.AgentMaxDuration <= 0 || policy.AgentMaxActionsPerMinute <= 0 {
		return DelegatedRead{}, ErrForbidden
	}
	duration := policy.AgentMaxDuration
	if grant.MaxDuration > 0 {
		duration = min(duration, grant.MaxDuration)
	}
	return DelegatedRead{
		rateLimit:    policy.AgentMaxActionsPerMinute,
		driver:       conn.Driver,
		agentLimits:  policy.AgentLimits,
		Ref:          in.Ref,
		AccountID:    p.Subject.ID,
		CredentialID: p.Credential.ID,
		GrantID:      grant.ID,
		Limits:       grantLimits(lim, grant),
		MaxDuration:  duration,
		Deadline:     grant.ExpiresAt,
	}, nil
}

// grantLimits lowers lim to the limits the grant sets.
func grantLimits(lim execution.Limits, grant access.Grant) execution.Limits {
	if grant.MaxRows > 0 {
		lim.MaxRows = min(lim.MaxRows, grant.MaxRows)
	}
	if grant.MaxBytes > 0 {
		lim.MaxBytes = min(lim.MaxBytes, grant.MaxBytes)
	}
	return lim
}
