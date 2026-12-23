package query

import (
	"context"
	"errors"
	"strconv"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/execution"
)

// runtimePermissions are the connection permissions that each grant the use
// of a database session. Which statements a session may run is decided per
// statement class on top of this gate.
var runtimePermissions = access.RuntimeConnectionPermissions

// scope is the execution scope of the principal on the routed connection. The
// runtime re-checks it against every database session it is asked to use, so a
// session owned by another account or connection is indistinguishable from an
// unknown one.
func scope(p access.Principal, ref access.ConnRef) execution.Scope {
	return execution.Scope{
		OrgID:        strconv.FormatInt(ref.OrgID, 10),
		WorkspaceID:  strconv.FormatInt(ref.WorkspaceID, 10),
		AccountID:    strconv.FormatInt(p.Subject.ID, 10),
		ConnectionID: strconv.FormatInt(ref.ConnectionID, 10),
	}
}

func limits(policy Policy) execution.Limits {
	return execution.Limits{MaxRows: policy.MaxRows, MaxBytes: policy.MaxBytes}
}

// runtimeConnection authorizes use of a database session on the connection.
func (s *Service) runtimeConnection(ctx context.Context, p access.Principal, ref access.ConnRef) (access.Connection, access.Workspace, error) {
	return s.deps.Requirer.Connection(ctx, p, ref, runtimePermissions...)
}

// connectAttempts bounds how often Connect starts again after a revocation ended
// the session it was opening.
const connectAttempts = 3

// Connect opens, or reuses, the principal's database session on the connection.
// Open failures are returned unchanged for the caller to classify. When an access
// change or a connection update ends the session while it is being opened, Connect
// authorizes again and starts over.
func (s *Service) Connect(ctx context.Context, p access.Principal, ref access.ConnRef) (execution.SessionInfo, error) {
	for attempt := 1; ; attempt++ {
		info, err := s.connect(ctx, p, ref)
		if attempt == connectAttempts || !errors.Is(err, execution.ErrOpenRevoked) {
			return info, err
		}
	}
}

func (s *Service) connect(ctx context.Context, p access.Principal, ref access.ConnRef) (execution.SessionInfo, error) {
	revocations := s.deps.Runtime.RevocationCount()
	_, ws, err := s.runtimeConnection(ctx, p, ref)
	if err != nil {
		return execution.SessionInfo{}, err
	}
	policy, err := s.deps.Settings.ForWorkspace(ctx, ws)
	if err != nil {
		return execution.SessionInfo{}, err
	}
	info, err := s.deps.Runtime.Open(ctx, execution.OpenRequest{Scope: scope(p, ref), Limits: limits(policy)})
	if err != nil || s.deps.Runtime.RevocationCount() == revocations {
		return info, err
	}
	// A revocation between the check above and Open found no session to end. From
	// here on it finds this one.
	ctx = context.WithoutCancel(ctx)
	_, _, err = s.runtimeConnection(ctx, p, ref)
	if err == nil {
		return info, nil
	}
	// A reused session can hold an open transaction, so it ends only when access is
	// known to be gone, not when the check itself failed.
	if !info.Reused || errors.Is(err, access.ErrForbidden) || errors.Is(err, access.ErrNotFound) {
		err = errors.Join(err, s.deps.Runtime.Close(ctx, info.Scope, info.ID))
	}
	return execution.SessionInfo{}, err
}

// DisconnectInput names a database session of the caller to close.
type DisconnectInput struct {
	Ref access.ConnRef
	ID  execution.SessionID
}

// Disconnect closes the principal's database session. It is idempotent: a
// session that is already gone or belongs to another scope succeeds without
// being touched. It requires no connection permission so a principal whose
// access was narrowed can still release a session they hold.
func (s *Service) Disconnect(ctx context.Context, p access.Principal, in DisconnectInput) error {
	ref := in.Ref
	id := in.ID

	if _, _, err := s.deps.Requirer.ResolveConnection(ctx, p, ref); err != nil {
		return err
	}
	if id == "" {
		return ErrSessionRequired
	}
	return s.deps.Runtime.Close(ctx, scope(p, ref), id)
}

// CancelStatementInput names a database session of the caller whose running
// statement must stop.
type CancelStatementInput struct {
	Ref access.ConnRef
	ID  execution.SessionID
}

// CancelStatement interrupts the statement running on the principal's own
// database session. Like Disconnect it needs no connection permission, so a
// principal whose access was narrowed can still stop a statement they started,
// and a session that is gone or belongs to another scope is left untouched.
func (s *Service) CancelStatement(ctx context.Context, p access.Principal, in CancelStatementInput) error {
	ref := in.Ref
	id := in.ID

	if _, _, err := s.deps.Requirer.ResolveConnection(ctx, p, ref); err != nil {
		return err
	}
	if id == "" {
		return ErrSessionRequired
	}
	return s.deps.Runtime.Cancel(ctx, scope(p, ref), id)
}

// ListWorkspaceSessionsInput names the workspace whose database sessions are
// listed.
type ListWorkspaceSessionsInput struct {
	OrgID       int64
	WorkspaceID int64
}

// ListWorkspaceSessions lists database sessions in a workspace the principal
// belongs to. Only the principal's own sessions are listed unless they hold
// policy:read on the workspace.
func (s *Service) ListWorkspaceSessions(ctx context.Context, p access.Principal, in ListWorkspaceSessionsInput) ([]execution.SessionInfo, error) {
	orgID := in.OrgID
	wsID := in.WorkspaceID

	ws, err := s.deps.Requirer.WorkspaceMember(ctx, p, orgID, wsID)
	if err != nil {
		return nil, err
	}
	workspaceID := strconv.FormatInt(ws.ID, 10)
	filter := execution.SessionFilter{AccountID: strconv.FormatInt(p.Subject.ID, 10), WorkspaceID: workspaceID}
	if s.deps.Requirer.Can(ctx, p, orgID, ws.OwnerType, "workspace", ws.ID, access.PermPolicyRead) {
		filter.AccountID = ""
	}
	sessions, err := s.deps.Runtime.List(ctx, filter)
	if err != nil {
		return nil, err
	}
	out := make([]execution.SessionInfo, 0, len(sessions))
	for _, session := range sessions {
		if session.Scope.WorkspaceID == workspaceID {
			out = append(out, session)
		}
	}
	return out, nil
}

// RevokeSessionInput names a database session in a workspace to close, whoever
// owns it.
type RevokeSessionInput struct {
	OrgID       int64
	WorkspaceID int64
	SessionID   string
}

// RevokeSession closes a database session in the workspace. The caller must
// belong to the workspace; the session owner may then always revoke it, and
// anyone else needs policy:modify on the workspace. A session outside the
// workspace is indistinguishable from one that has already ended, so it reports
// nil with no error. The revoked session is returned so the caller can record
// who owned it.
func (s *Service) RevokeSession(ctx context.Context, p access.Principal, in RevokeSessionInput) (*execution.SessionInfo, error) {
	orgID := in.OrgID
	wsID := in.WorkspaceID
	sessionID := in.SessionID

	ws, err := s.deps.Requirer.WorkspaceMember(ctx, p, orgID, wsID)
	if err != nil {
		return nil, err
	}
	sessions, err := s.deps.Runtime.List(ctx, execution.SessionFilter{WorkspaceID: strconv.FormatInt(ws.ID, 10)})
	if err != nil {
		return nil, err
	}
	var session *execution.SessionInfo
	for i := range sessions {
		if string(sessions[i].ID) == sessionID {
			session = &sessions[i]
			break
		}
	}
	if session == nil {
		return nil, nil
	}
	if session.Scope.AccountID != strconv.FormatInt(p.Subject.ID, 10) {
		if _, err := s.deps.Requirer.Workspace(ctx, p, orgID, wsID, access.PermPolicyModify); err != nil {
			return nil, err
		}
	}
	if err := s.deps.Runtime.Close(ctx, session.Scope, session.ID); err != nil {
		return nil, err
	}
	return session, nil
}
