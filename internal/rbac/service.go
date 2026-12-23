package rbac

import (
	"context"
	"io"
	"log/slog"
	"strconv"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/revocation"
)

// Audit actions of role and policy management.
const (
	ActionRoleCreated   = "role.created"
	ActionRoleUpdated   = "role.updated"
	ActionRoleDeleted   = "role.deleted"
	ActionPolicyGranted = "policy.granted"
	ActionPolicyRevoked = "policy.revoked"
)

// Deps are the ports of a Service.
type Deps struct {
	Store    Store
	Requirer *access.Requirer
	// Revoker closes the database sessions a revoked binding may have allowed. It
	// may be nil.
	Revoker revocation.Revoker
	// Audit defaults to audit.Discard and Logger to a discarding logger.
	Audit  audit.Writer
	Logger *slog.Logger
}

// Service administers roles and role bindings. Every method authorizes the
// principal itself, so callers need no prior permission check.
type Service struct {
	store    Store
	requirer *access.Requirer
	revoker  revocation.Revoker
	audit    audit.Writer
	logger   *slog.Logger
}

// New returns a Service and fills in the optional dependencies that are nil.
func New(deps Deps) *Service {
	if deps.Audit == nil {
		deps.Audit = audit.Discard
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{
		store:    deps.Store,
		requirer: deps.Requirer,
		revoker:  deps.Revoker,
		audit:    deps.Audit,
		logger:   deps.Logger,
	}
}

// requireWorkspace admits org members when the workspace belongs to the
// organization and they hold permission on it. An empty permission requires
// membership only.
func (s *Service) requireWorkspace(ctx context.Context, p access.Principal, orgID, workspaceID int64, permission string) error {
	_, err := s.requirer.Workspace(ctx, p, orgID, workspaceID, permission)
	return err
}

// emit records a success event on a best-effort basis; a failed audit write
// must not undo or fail a change that already committed.
func (s *Service) emit(ctx context.Context, p access.Principal, orgID int64, action, resource string, resourceID int64, metadata map[string]string) {
	err := audit.Emit(ctx, s.audit, audit.Event{
		OrgID:      &orgID,
		Actor:      audit.ActorFromPrincipal(p),
		Action:     action,
		Resource:   resource,
		ResourceID: strconv.FormatInt(resourceID, 10),
		Outcome:    audit.OutcomeSuccess,
		Metadata:   audit.WithRequestMetadata(p, metadata),
	})
	if err != nil {
		s.logger.WarnContext(ctx, "rbac audit failed", slog.String("action", action), slog.Int64("org_id", orgID), slog.Any("error", err))
	}
}

// addField keeps the first message reported for a field.
func addField(fields map[string]string, field, message string) {
	if _, exists := fields[field]; !exists {
		fields[field] = message
	}
}
