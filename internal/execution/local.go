package execution

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/transaction"
)

const connectTimeout = 10 * time.Second

// LocalConfig wires a LocalRuntime to its collaborators.
type LocalConfig struct {
	Credentials credentials.Resolver
	Policy      TargetPolicy
	IdleTimeout time.Duration
	Logger      *slog.Logger
	// Manager and Cursors are an embedding seam: when set, the runtime operates
	// on sessions and cursors owned by the caller (for example a host that
	// registers sessions over its own drivers, or tests seeding fake drivers).
	// The caller keeps responsibility for closing them; production wiring
	// leaves them nil so the runtime owns its session state.
	Manager *connection.Manager
	Cursors *connection.QueryCursorManager
}

// LocalRuntime is the in-process execution runtime over connection.Manager.
type LocalRuntime struct {
	creds   credentials.Resolver
	policy  TargetPolicy
	manager *connection.Manager
	cursors *connection.QueryCursorManager
	logger  *slog.Logger
}

var (
	_ Queries      = (*LocalRuntime)(nil)
	_ Transactions = (*LocalRuntime)(nil)
	_ Sessions     = (*LocalRuntime)(nil)
	_ Revoker      = (*LocalRuntime)(nil)
	_ Prober       = (*LocalRuntime)(nil)
	_ Metadata     = (*LocalRuntime)(nil)
	_ Capabilities = (*LocalRuntime)(nil)
	_ Runtime      = (*LocalRuntime)(nil)
)

// NewLocal returns a runtime with no open database sessions. A nil Logger,
// Manager or Cursors in cfg gets a default.
func NewLocal(cfg LocalConfig) *LocalRuntime {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	manager := cfg.Manager
	if manager == nil {
		manager = connection.New(cfg.IdleTimeout)
		manager.SetOnCloseFailure(func(sessionID, connectionID string, err error) {
			logger.Error("database session did not close cleanly",
				slog.String("connection_id", connectionID), slog.String("session_id", sessionID), slog.Any("error", err))
		})
	}
	cursors := cfg.Cursors
	if cursors == nil {
		cursors = connection.NewQueryCursorManager(cursorIdleTimeout)
	}
	return &LocalRuntime{
		creds:   cfg.Credentials,
		policy:  cfg.Policy,
		manager: manager,
		cursors: cursors,
		logger:  logger,
	}
}

// OnConnectionEmpty registers a hook invoked, without internal locks held,
// after the last database session of a connection is removed.
func (r *LocalRuntime) OnConnectionEmpty(hook func(connectionID string)) {
	r.manager.SetOnConnectionEmpty(hook)
}

// Shutdown closes every session and stops background reaping. It is named
// Shutdown because Sessions.Close already takes a session.
func (r *LocalRuntime) Shutdown() {
	// Closing a session interrupts all of its cursors; closing a cursor on its
	// own can have to read the rest of its result first.
	r.manager.Close()
	r.cursors.Close()
}

var (
	errInvalidScope      = errors.New("execution: scope requires org, workspace, account, and connection")
	errInvalidProbeScope = errors.New("execution: probe scope requires org, workspace, and account")
)

// TunnelError reports that the SSH tunnel to the target could not be opened,
// as distinct from the target itself refusing the connection.
type TunnelError struct {
	Err    error
	Driver string
}

func (e *TunnelError) Error() string { return "ssh tunnel: " + e.Err.Error() }

func (e *TunnelError) Unwrap() error { return e.Err }

func sessionNotFound() error {
	return &Failure{Code: FailureSessionNotFound, Err: ErrSessionNotFound}
}

func isSessionNotFound(err error) bool { return errors.Is(err, ErrSessionNotFound) }

// session resolves id and verifies it belongs to scope. Unknown ids and any
// scope mismatch yield the identical error so callers cannot probe for the
// existence of other principals' sessions.
func (r *LocalRuntime) session(scope Scope, id SessionID) (*connection.Session, error) {
	return r.sessionFor(scope, id, false)
}

func (r *LocalRuntime) sessionFor(scope Scope, id SessionID, native bool) (*connection.Session, error) {
	sess, err := r.ownedSession(scope, id)
	if err != nil || sess.Native() != native {
		return nil, sessionNotFound()
	}
	return sess, nil
}

func (r *LocalRuntime) ownedSession(scope Scope, id SessionID) (*connection.Session, error) {
	sess, ok := r.manager.Get(string(id))
	if !ok || !ownedBy(sess, scope) {
		return nil, sessionNotFound()
	}
	return sess, nil
}

// ownedBy is the single scope-ownership predicate for sessions and for the
// cursors that hang off them.
func ownedBy(sess *connection.Session, scope Scope) bool {
	return sess != nil &&
		sess.AccountID == scope.AccountID &&
		sess.ConnectionID == scope.ConnectionID &&
		sess.OrgID == scope.OrgID &&
		sess.WorkspaceID == scope.WorkspaceID &&
		sess.GrantID == scope.GrantID
}

func infoOf(sess *connection.Session, reused bool) SessionInfo {
	return SessionInfo{
		ID: SessionID(sess.ID),
		Scope: Scope{
			OrgID:        sess.OrgID,
			WorkspaceID:  sess.WorkspaceID,
			AccountID:    sess.AccountID,
			ConnectionID: sess.ConnectionID,
			GrantID:      sess.GrantID,
		},
		Driver:        sess.Driver,
		TunnelHealthy: sess.TunnelHealthy(),
		Reused:        reused,
	}
}

// Open implements [Sessions]. Non-private opens of the same account and
// connection share a connect goroutine. It ends early only when no caller waits.
func (r *LocalRuntime) Open(ctx context.Context, req OpenRequest) (SessionInfo, error) {
	scope := req.Scope
	if !scope.Valid() {
		return SessionInfo{}, errInvalidScope
	}
	if req.AgentNative && (scope.GrantID == "" || !req.Ephemeral || req.ReadOnly || req.Analyze || req.AgentAutoCommit) {
		return SessionInfo{}, ErrInvalidTxMode
	}
	if req.AgentAutoCommit && (scope.GrantID == "" || req.ReadOnly || req.AgentEnded == nil) {
		return SessionInfo{}, ErrInvalidTxMode
	}
	if req.AgentManualCommit && (scope.GrantID == "" || !req.Ephemeral || req.ReadOnly || req.Analyze || req.AgentEnded == nil || req.AgentAutoCommit || req.AgentNative) {
		return SessionInfo{}, ErrInvalidTxMode
	}
	// Registered before the credentials are read, so that a revocation stops an
	// open that still uses the settings from before a connection update.
	opening := r.manager.Begin(connection.Owner{
		AccountID:       scope.AccountID,
		ConnectionID:    scope.ConnectionID,
		OrgID:           scope.OrgID,
		WorkspaceID:     scope.WorkspaceID,
		GrantID:         scope.GrantID,
		AgentLimits:     req.AgentLimits,
		AgentEnded:      req.AgentEnded,
		AgentAutoCommit: req.AgentAutoCommit,
		ManualPreflight: req.AgentManualCommit,
		AgentNative:     req.AgentNative,
		ReadOnly:        req.ReadOnly,
		Analyze:         req.Analyze,
		Private:         req.Ephemeral || scope.GrantID != "",
	})
	defer opening.End()
	// Credentials and policy are re-evaluated even when a pooled session will
	// be reused, so target-policy changes apply to every open request.
	creds, err := r.creds.Resolve(ctx, credentials.ConnectionRef{
		OrgID:        scope.OrgID,
		WorkspaceID:  scope.WorkspaceID,
		ConnectionID: scope.ConnectionID,
	})
	if err != nil {
		if errors.Is(err, credentials.ErrNotFound) {
			return SessionInfo{}, fmt.Errorf("execution: connection not found: %w", err)
		}
		return SessionInfo{}, fmt.Errorf("execution: resolve credentials: %w", err)
	}
	if req.AgentNative && !canOpenNative(creds.Driver, creds.SSH != nil, req.AgentEnded != nil) {
		return SessionInfo{}, transaction.ErrNativeStatement
	}
	if err := r.policy.Check(ctx, creds.Driver, creds.DSN); err != nil {
		r.logger.WarnContext(ctx, "execution target denied by policy",
			slog.String("connection_id", scope.ConnectionID), slog.String("driver", creds.Driver))
		return SessionInfo{}, err
	}

	sess, created, err := opening.Session(ctx, creds.Driver, func(ctx context.Context) (connection.Target, error) {
		return r.connectSession(ctx, creds, req)
	})
	if errors.Is(err, connection.ErrOpeningRevoked) {
		r.logger.InfoContext(ctx, "database session ended while it was being opened",
			slog.String("connection_id", scope.ConnectionID), slog.Bool("ephemeral", req.Ephemeral))
		return SessionInfo{}, &Failure{Code: FailureSessionNotFound, Retryable: true, Err: fmt.Errorf("%w: %w", ErrOpenRevoked, err)}
	}
	if errors.Is(err, connection.ErrAgentSessionLimit) {
		r.logger.InfoContext(ctx, "agent session limit reached", slog.String("connection_id", scope.ConnectionID),
			slog.String("account_id", scope.AccountID), slog.String("grant_id", scope.GrantID))
		return SessionInfo{}, &Failure{Code: FailureLimitExceeded, Retryable: true, Err: ErrAgentSessionLimit}
	}
	if errors.Is(err, connection.ErrTooManyClosing) {
		r.logger.InfoContext(ctx, "database session refused while earlier ones are closing",
			slog.String("connection_id", scope.ConnectionID), slog.String("driver", creds.Driver))
		return SessionInfo{}, fmt.Errorf("%w: %w", ErrTooManyClosing, err)
	}
	if err != nil {
		return SessionInfo{}, err
	}
	r.logger.InfoContext(ctx, "database session opened",
		slog.String("connection_id", scope.ConnectionID),
		slog.String("session_id", sess.ID),
		slog.Bool("reused", !created),
		slog.Bool("ephemeral", req.Ephemeral))
	return infoOf(sess, !created), nil
}

func (r *LocalRuntime) connectSession(ctx context.Context, creds credentials.Credentials, req OpenRequest) (connection.Target, error) {
	target, err := r.connect(ctx, creds, req.Limits, req.AgentNative)
	if err != nil || (req.AgentEnded == nil && !req.AgentNative) {
		return target, err
	}
	if req.AgentNative && creds.SSH != nil {
		stop := context.AfterFunc(ctx, target.Teardown)
		defer stop()
	}
	if err := pinAgentSession(ctx, target.Driver, req); err != nil {
		if req.AgentNative {
			target.Teardown()
		} else {
			defer target.Teardown()
		}
		_ = target.Driver.Close()
		return connection.Target{}, err
	}
	return target, nil
}

func pinAgentSession(ctx context.Context, driver engine.Driver, req OpenRequest) error {
	if req.AgentNative {
		if pinned := transaction.NativeCapability(driver, req.AgentEnded != nil); pinned != nil && pinned.PinNative(ctx) == nil {
			return nil
		}
		return ErrInvalidTxMode
	}
	if req.AgentAutoCommit {
		if pinned, ok := driver.(transaction.AutoCommitSession); ok && pinned.PinAutoCommit(ctx) == nil {
			return nil
		}
		return ErrInvalidTxMode
	}
	if req.AgentManualCommit {
		if pinned, ok := driver.(transaction.ManualCommitSession); ok && pinned.PinManualCommit(ctx) == nil {
			return nil
		}
		return ErrManualCommitUnsupported
	}
	pinned, ok := driver.(transaction.ReadOnlySession)
	_, writable := driver.(transaction.Interactive)
	if !ok || !req.ReadOnly && !writable || pinned.PinAgent(ctx) != nil {
		return ErrReadOnlyUnsupported
	}
	return nil
}

// connect builds a connected driver, opening an SSH tunnel first when the
// credentials require one. The caller owns the driver and transport teardown,
// which releases the tunnel and is never nil.
func (r *LocalRuntime) connect(ctx context.Context, creds credentials.Credentials, limits Limits, native bool) (connection.Target, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	target := connection.Target{Teardown: func() {}}
	connected := false
	defer func() {
		if !connected {
			target.Teardown()
		}
	}()
	cc := engine.ConnectionConfig{
		DSN:            creds.DSN,
		Driver:         creds.Driver,
		DefaultScope:   metadata.ScopePath(creds.DefaultScope),
		TLS:            creds.TLS,
		MaxResultRows:  limits.MaxRows,
		MaxResultBytes: limits.MaxBytes,
		Native:         native,
	}
	var stopTunnelAbort func() bool
	if creds.SSH != nil {
		ssh := *creds.SSH
		if native {
			ssh.InsecureSkipHostKey = false
		}
		tunnel, err := connection.OpenTunnel(ctx, ssh)
		if err != nil {
			return connection.Target{}, &TunnelError{Err: err, Driver: creds.Driver}
		}
		cc.SSHDialer = tunnel.DialContext
		target.Teardown = func() { _ = tunnel.Close() }
		target.TunnelHealth = func() *bool { h := tunnel.Healthy(); return &h }
		if native {
			// A connection handshake can block on an SSH channel that has no
			// deadlines. Keep the tunnel on success, but not on cancellation.
			stopTunnelAbort = context.AfterFunc(ctx, target.Teardown)
			defer stopTunnelAbort()
		}
	}

	d, err := engine.New(creds.Driver)
	if err != nil {
		return connection.Target{}, &ConnectError{Err: err, Driver: creds.Driver}
	}
	if err := d.Connect(ctx, cc); err != nil {
		return connection.Target{}, &ConnectError{Err: err, Driver: creds.Driver}
	}
	if stopTunnelAbort != nil {
		stopTunnelAbort()
		if err := ctx.Err(); err != nil {
			target.Teardown()
			_ = d.Close()
			return connection.Target{}, &ConnectError{Err: err, Driver: creds.Driver}
		}
	}
	target.Driver = d
	connected = true
	return target, nil
}

// RevocationCount implements [Sessions].
func (r *LocalRuntime) RevocationCount() uint64 { return r.manager.Removals() }

// Get implements [Sessions].
func (r *LocalRuntime) Get(ctx context.Context, scope Scope, id SessionID) (SessionInfo, error) {
	sess, err := r.session(scope, id)
	if err != nil {
		return SessionInfo{}, err
	}
	return infoOf(sess, true), nil
}

// List applies the SessionFilter rule: both fields narrow to one account's
// sessions in one workspace; AccountID alone spans workspaces; WorkspaceID
// alone lists every account's sessions in the workspace, which callers must
// authorize themselves.
func (r *LocalRuntime) List(ctx context.Context, filter SessionFilter) ([]SessionInfo, error) {
	var refs []connection.SessionRef
	switch {
	case filter.AccountID == "" && filter.WorkspaceID == "":
		return nil, errors.New("execution: session filter requires an account or workspace")
	case filter.WorkspaceID == "":
		refs = r.manager.AllForAccount(filter.AccountID)
	default:
		refs = r.manager.AllForWorkspace(filter.WorkspaceID)
	}
	out := make([]SessionInfo, 0, len(refs))
	for _, ref := range refs {
		if filter.AccountID != "" && ref.AccountID != filter.AccountID {
			continue
		}
		out = append(out, SessionInfo{
			ID: SessionID(ref.SessionID),
			Scope: Scope{
				OrgID:        ref.OrgID,
				WorkspaceID:  ref.WorkspaceID,
				AccountID:    ref.AccountID,
				ConnectionID: ref.ConnectionID,
				GrantID:      ref.GrantID,
			},
			Driver:        ref.Driver,
			TunnelHealthy: ref.TunnelHealthy,
			Reused:        true,
		})
	}
	return out, nil
}

// Close ends a session. Closing an unknown or foreign session is a no-op so
// repeated disconnects stay idempotent without revealing which case applied.
func (r *LocalRuntime) Close(ctx context.Context, scope Scope, id SessionID) error {
	sess, err := r.ownedSession(scope, id)
	if err != nil {
		if isSessionNotFound(err) {
			return nil
		}
		return err
	}
	if sess.Native() {
		ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		return r.manager.RemoveWithin(ctx, sess.ID)
	}
	r.manager.Remove(sess.ID)
	return nil
}

// CountForConnection implements [Revoker].
func (r *LocalRuntime) CountForConnection(ctx context.Context, connID string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return r.manager.CountForConnection(connID), nil
}

// revoked maps the result of a removal to the runtime vocabulary.
func revoked(n int, err error) (int, error) {
	if errors.Is(err, connection.ErrStillClosing) {
		err = fmt.Errorf("%w: %w", ErrStillClosing, err)
	}
	return n, err
}

// RevokeConnection implements [Revoker].
func (r *LocalRuntime) RevokeConnection(ctx context.Context, connID string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return revoked(r.manager.RemoveForConnection(ctx, connID))
}

// RevokeWorkspaceAccount implements [Revoker].
func (r *LocalRuntime) RevokeWorkspaceAccount(ctx context.Context, wsID, accountID string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return revoked(r.manager.RemoveForWorkspaceAccount(ctx, wsID, accountID))
}

// RevokeOrgAccount implements [Revoker].
func (r *LocalRuntime) RevokeOrgAccount(ctx context.Context, orgID, accountID string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return revoked(r.manager.RemoveForOrgAccount(ctx, orgID, accountID))
}

// RevokeAgents implements [Runtime].
func (r *LocalRuntime) RevokeAgents(ctx context.Context, orgID string, changesOnly bool) (int, error) {
	return revoked(r.manager.RemoveAgents(ctx, orgID, changesOnly))
}

// RevokeGrant implements [Revoker].
func (r *LocalRuntime) RevokeGrant(ctx context.Context, grantID string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return revoked(r.manager.RemoveForGrant(ctx, grantID))
}

// Probe connects and pings before handing fn the inspector. It accepts a scope
// without ConnectionID because it also vets targets that have not been saved
// yet.
func (r *LocalRuntime) Probe(ctx context.Context, scope Scope, creds credentials.Credentials, limits Limits, fn func(metadata.SchemaInspector) error) error {
	if scope.OrgID == "" || scope.WorkspaceID == "" || scope.AccountID == "" {
		return errInvalidProbeScope
	}
	if err := r.policy.Check(ctx, creds.Driver, creds.DSN); err != nil {
		return err
	}
	target, err := r.connect(ctx, creds, limits, false)
	if err != nil {
		return err
	}
	d := target.Driver
	defer target.Teardown()
	defer func() { _ = d.Close() }()
	if err := d.Ping(ctx); err != nil {
		return &ConnectError{Err: err, Driver: creds.Driver}
	}

	inspector, ok := d.(metadata.SchemaInspector)
	if !ok {
		return ErrSchemaUnsupported
	}
	return fn(inspector)
}
