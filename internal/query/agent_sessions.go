package query

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/engine/classifier"
	"github.com/sqlwarden/internal/engine/parser"
	"github.com/sqlwarden/internal/engine/transaction"
	"github.com/sqlwarden/internal/execution"
)

// AgentRequest selects one session action. Only open accepts a connection and a
// mode: either SessionMode, or Access with an optional commit Mode.
type AgentRequest struct {
	Operation, ID, Access, Mode, SQL string
	SessionMode                      string
	ConnectionID                     int64
	ConfirmUnsafe                    bool
}

type sessionMode struct{ access, commit string }

var sessionModes = map[string]sessionMode{
	"read_only":    {"read_only", "auto"},
	"write_auto":   {"read_write", "auto"},
	"write_manual": {"read_write", "manual"},
	"native":       {"native", "native"},
}

// AgentStatus omits pending SQL and identifies only a session of the caller.
type AgentStatus struct {
	ID                        string    `json:"session_id"`
	ConnectionID              int64     `json:"connection_id"`
	Access                    string    `json:"access"`
	Mode                      string    `json:"mode"`
	Open                      bool      `json:"open"`
	Pending                   int       `json:"pending_statements"`
	Age                       int64     `json:"age_seconds"`
	Idle                      int64     `json:"idle_seconds"`
	Busy                      bool      `json:"busy,omitempty"`
	Reason                    string    `json:"reason,omitempty"`
	SessionIdleDeadlineAt     time.Time `json:"session_idle_deadline_at,omitzero"`
	TransactionIdleDeadlineAt time.Time `json:"transaction_idle_deadline_at,omitzero"`
}

// AgentResult carries a safe snapshot even when a statement fails.
type AgentResult struct {
	*AgentStatus
	Result   *ResultSet     `json:"result,omitempty"`
	Batch    *NativeBatch   `json:"batch,omitempty"`
	Rows     *int64         `json:"rows_affected,omitempty"`
	Outcome  string         `json:"outcome,omitempty"`
	Sessions *[]AgentStatus `json:"sessions,omitempty"`
}

type statusFields AgentStatus

type statusJSON struct {
	*statusFields
	Open    *bool `json:"open,omitempty"`
	Pending *int  `json:"pending_statements,omitempty"`
}

func (a *AgentStatus) wireStatus() *statusJSON {
	if a == nil {
		return nil
	}
	wire := &statusJSON{statusFields: (*statusFields)(a)}
	if a.Mode != "native" {
		wire.Open, wire.Pending = &a.Open, &a.Pending
	}
	return wire
}

// MarshalJSON omits managed transaction state from native session status.
func (a AgentStatus) MarshalJSON() ([]byte, error) { return json.Marshal(a.wireStatus()) }

// MarshalJSON flattens session status while preserving optional native results.
func (r AgentResult) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		*statusJSON
		Result   *ResultSet     `json:"result,omitempty"`
		Batch    *NativeBatch   `json:"batch,omitempty"`
		Rows     *int64         `json:"rows_affected,omitempty"`
		Outcome  string         `json:"outcome,omitempty"`
		Sessions *[]AgentStatus `json:"sessions,omitempty"`
	}{r.AgentStatus.wireStatus(), r.Result, r.Batch, r.Rows, r.Outcome, r.Sessions})
}

// ErrAgentIdle reports a transaction the target rolled back after inactivity.
var ErrAgentIdle = errors.New("idle transaction rolled back")

// ErrAgentBusy refuses overlapping actions without waiting.
var ErrAgentBusy = errors.New("agent session busy")

// ErrAgentSelect identifies an owner's missing writable-read authority.
var ErrAgentSelect = errors.New("writable read requires conn:dql and conn:dml")

// ErrAgentUnknown means the target did not confirm the outcome.
var ErrAgentUnknown = execution.ErrOutcomeUnknown

// The runtime owns the connection. Only the action holding the lock changes pending permissions.
type interactive struct {
	sync.Mutex
	agentSession
	named          bool // Opened with SessionMode, which has stricter rules.
	autoCommit     bool // Named write_auto, not the legacy access form.
	owner          access.Principal
	auth           agentAuthorization
	idleAuth       agentAuthorization
	status         AgentStatus
	snapshot       atomic.Pointer[AgentStatus]
	pending        []string
	created, last  time.Time
	nextCheck      time.Time
	active, closed atomic.Bool
	timer          atomic.Pointer[time.Timer]
	reason         atomic.Pointer[string]
	done           chan struct{}
	outcome        string
}

func (a *interactive) view(now time.Time) *AgentStatus {
	v := a.status
	v.Age = int64(now.Sub(a.created).Seconds())
	v.Idle = int64(now.Sub(a.last).Seconds())
	return &v
}

// AgentSession authorizes and performs one action under the caller's grant and client.
func (s *Service) AgentSession(ctx context.Context, p access.Principal, in AgentRequest) (AgentResult, error) {
	if !p.Credential.Kind.Delegated() || in.Operation == "execute_native" {
		return AgentResult{}, ErrForbidden
	}
	return s.agentSession(ctx, p, in)
}

func (s *Service) agentSession(ctx context.Context, p access.Principal, in AgentRequest) (AgentResult, error) {
	if in.Operation == "open_session" {
		return s.openInteractive(ctx, p, in)
	}
	if in.Operation == "list_sessions" {
		return s.listInteractive(ctx, p, true)
	}
	start := time.Now()
	if err := s.takeAgentAction(ctx, p, 0); err != nil {
		return AgentResult{}, err
	}
	if _, err := s.deps.Requirer.DelegateMetadata(ctx, p); err != nil {
		if errors.Is(err, ErrForbidden) {
			return AgentResult{}, ErrNotFound
		}
		return AgentResult{}, err
	}
	key := readKeyOf(p, in.ID)
	value, ok := s.agents.Load(key)
	if !ok {
		return s.idleResult(ctx, p, key)
	}
	a := value.(*interactive)
	if !a.TryLock() {
		if _, _, err := s.authorizeInteractive(ctx, p, a.auth.Ref, a, AgentRequest{Operation: "list_sessions"}); err != nil {
			return AgentResult{}, ErrNotFound
		}
		return AgentResult{}, ErrAgentBusy
	}
	defer a.Unlock()
	if a.closed.Load() || a.expire(s, time.Now()) {
		return s.idleResult(ctx, p, key)
	}
	return s.sessionAction(ctx, p, a, in, start)
}

func (s *Service) sessionAction(ctx context.Context, p access.Principal, a *interactive, in AgentRequest, start time.Time) (AgentResult, error) {
	out := AgentResult{}
	action := agentAction{operation: "queries:" + in.Operation, existing: &a.agentSession, ref: a.auth.Ref, native: a.native()}
	var permissions []string
	action.authorize = func(ctx context.Context, p access.Principal, ref access.ConnRef) (agentAuthorization, error) {
		if in.Operation == "execute_native" && !a.native() || a.native() && in.Operation == "execute_in_session" {
			return agentAuthorization{}, ErrUnsupportedChange
		}
		if in.Operation == "execute_in_session" && len(a.pending) > 0 {
			if err := a.checkAccess(ctx, s); err != nil {
				return agentAuthorization{}, err
			}
		}
		auth, used, err := s.authorizeInteractive(ctx, p, ref, a, in)
		permissions = used
		if err == nil {
			if a.native() {
				auth.tokenDeadline = a.nativeDeadline(auth.tokenDeadline)
			}
			a.idleAuth = auth
			if a.closed.Load() || a.expire(s, time.Now()) {
				return agentAuthorization{}, ErrNotFound
			}
			if a.named && a.status.Mode != "manual" && (in.Operation == "commit" || in.Operation == "rollback") {
				return agentAuthorization{}, ErrUnsupportedChange
			}
		}
		return auth, err
	}
	err := s.runAgentAction(ctx, p, action, start, func(ctx context.Context, session agentSession) (int, bool, error) {
		defer func() {
			a.last = time.Now()
			a.publish()
			if !a.closed.Load() {
				a.schedule(s)
			}
		}()
		err := a.perform(ctx, s, session, in, permissions, &out)
		if a.native() {
			return nativeResultCount(out, err)
		}
		if out.Result != nil {
			return out.Result.RowsReturned, out.Result.Truncated, err
		}
		if out.Rows != nil {
			return int(*out.Rows), false, err
		}
		return 0, false, err
	})
	if errors.Is(err, ErrForbidden) || errors.Is(err, ErrAgentSelect) || errors.Is(err, ErrNotFound) {
		_ = a.checkAccess(ctx, s)
		if a.closed.Load() {
			return s.idleResult(ctx, p, readKeyOf(p, in.ID))
		}
	}
	out.AgentStatus = a.view(time.Now())
	if out.Reason == "transaction_idle_timeout" {
		if err != nil && !errors.Is(err, ErrAgentIdle) {
			out.Reason = ""
		} else if out.Open {
			a.status.Reason = ""
			a.publish()
		}
	}
	var target *execution.TargetError
	if errors.As(err, &target) {
		return out, ErrChangeFailed
	}
	return out, err
}

func (s *Service) openInteractive(ctx context.Context, p access.Principal, in AgentRequest) (AgentResult, error) {
	named := in.SessionMode != ""
	if named {
		mode, ok := sessionModes[in.SessionMode]
		if !ok || in.Access != "" || in.Mode != "" {
			return AgentResult{}, ErrUnsupportedChange
		}
		in.Access, in.Mode = mode.access, mode.commit
	}
	if in.Mode == "" {
		in.Mode = "auto"
	}
	read := in.Access == "read_only"
	native := in.SessionMode == "native"
	if !native && ((!read && in.Access != "read_write") || (in.Mode != "auto" && (read || in.Mode != "manual"))) || in.ConnectionID <= 0 {
		return AgentResult{}, ErrUnsupportedChange
	}
	a := &interactive{named: named, autoCommit: in.SessionMode == "write_auto", owner: p, done: make(chan struct{}), status: AgentStatus{ConnectionID: in.ConnectionID, Mode: in.Mode, Access: in.Access}}
	action := agentAction{operation: "sessions:open", readOnly: read, autoCommit: a.autoCommit, manualCommit: in.SessionMode == "write_manual", native: native, ref: access.ConnRef{ConnectionID: in.ConnectionID}, countRate: true}
	action.ended = func(rollback, unknown bool, reason string) { a.ended(s, rollback, unknown, reason) }
	action.authorize = func(ctx context.Context, p access.Principal, ref access.ConnRef) (agentAuthorization, error) {
		auth, _, err := s.authorizeInteractive(ctx, p, ref, a, in)
		if err == nil {
			a.auth = auth
		}
		return auth, err
	}
	var out AgentResult
	err := s.runAgentAction(ctx, p, action, time.Now(), func(ctx context.Context, session agentSession) (int, bool, error) {
		if in.Mode == "manual" {
			if _, err := s.deps.Runtime.SetMode(ctx, session.scope, session.info.ID, execution.TxModeManual); err != nil {
				return 0, false, err
			}
		}
		a.Lock()
		defer a.Unlock()
		a.agentSession = session
		a.idleAuth = a.auth
		a.created = time.Now()
		a.last = a.created
		a.status.ID = string(session.info.ID)
		key := readKeyOf(p, a.status.ID)
		a.active.Store(true)
		a.publish()
		s.agents.Store(key, a)
		if a.closed.Load() {
			s.agents.Delete(key)
			return 0, false, ErrNotFound
		}
		out.AgentStatus = a.view(a.created)
		a.schedule(s)
		return 0, false, nil
	})
	if errors.Is(err, ErrAgentSessionLimit) {
		out, _ = s.listInteractive(ctx, p, false)
	}
	return out, err
}

func (s *Service) authorizeInteractive(ctx context.Context, p access.Principal, ref access.ConnRef, a *interactive, in AgentRequest) (agentAuthorization, []string, error) {
	if a.native() {
		auth, err := s.authorizeNative(ctx, p, ref, in.SQL, true, in.Operation == "execute_native")
		if err == nil && a.info.Driver != "" && a.info.Driver != auth.driver {
			err = ErrNotFound
		}
		return auth, nil, err
	}
	ctx = access.BeginOperation(ctx)
	var none agentAuthorization
	actor, err := s.deps.Requirer.DelegateMetadata(ctx, p)
	if err != nil {
		return none, nil, err
	}
	grant, ok := actor.Grant()
	if !ok {
		return none, nil, ErrForbidden
	}
	if ref.WorkspaceID == 0 {
		ref, err = s.deps.Requirer.GrantedConnection(ctx, actor, ref.ConnectionID)
		if err != nil {
			return none, nil, err
		}
	}
	conn, ws, err := s.deps.Requirer.ResolveConnection(ctx, actor, ref)
	if err != nil {
		return none, nil, err
	}
	classify := a.sessionClassifier(s.deps.Analyzers.Classifier(conn.Driver))
	if classify == nil || a.info.Driver != "" && a.info.Driver != conn.Driver {
		return none, nil, ErrUnsupportedChange
	}
	required, err := a.required(ctx, classify, in)
	if err != nil {
		return none, nil, err
	}
	if len(required) == 0 {
		required = []string{access.PermConnDQL}
		if a.status.Access == "read_write" {
			required[0] = access.PermConnDML
			if slices.Contains(grant.PermissionsFor(p, time.Now()), access.PermConnDDL) && s.deps.Requirer.Can(ctx, actor, ref.OrgID, ws.OwnerType, "connection", conn.ID, access.PermConnDDL) {
				required[0] = access.PermConnDDL
			}
		}
	}
	auth, err := s.agentBounds(ctx, actor, ref, conn, ws, grant, false)
	if err != nil {
		return none, nil, err
	}
	ctx = access.BeginOperation(ctx)
	for _, perm := range a.checked(in.Operation, required) {
		scoped, err := s.deps.Requirer.Delegate(ctx, p, perm)
		if err == nil {
			err = s.deps.Requirer.Authorize(ctx, scoped, ref.OrgID, ws.OwnerType, "connection", conn.ID, perm)
		}
		if err != nil {
			if in.Operation == "execute_in_session" && len(required) == 2 && errors.Is(err, ErrForbidden) {
				return none, nil, ErrAgentSelect
			}
			return none, nil, err
		}
	}
	if in.Operation == "execute_in_session" && required[0] == access.PermConnDML && !in.ConfirmUnsafe {
		if err := s.refuseUnsafe(ctx, conn.Driver, in.SQL, a.logAttrs); err != nil {
			return none, nil, err
		}
	}
	return auth, required, nil
}

type classifySession func(context.Context, string) (classifier.Result, error)

func (a *interactive) sessionClassifier(c classifier.Classifier) classifySession {
	if a.autoCommit {
		if d, ok := c.(transaction.AutoCommitSession); ok {
			return d.ClassifyAutoCommit
		}
		return nil
	}
	if a.named && a.status.Mode == "manual" {
		if d, ok := c.(transaction.ManualCommitSession); ok {
			return d.ClassifyManualCommit
		}
	}
	if a.status.Access == "read_write" {
		if _, ok := c.(transaction.Interactive); !ok {
			return nil
		}
	}
	if d, ok := c.(transaction.ReadOnlySession); ok {
		return func(ctx context.Context, sql string) (classifier.Result, error) {
			return d.ClassifySession(ctx, sql, a.status.Mode == "manual")
		}
	}
	return nil
}

func (a *interactive) required(ctx context.Context, classify classifySession, in AgentRequest) ([]string, error) {
	switch in.Operation {
	case "commit":
		return a.pending, nil
	case "open_session", "rollback", "close_session", "list_sessions":
		return nil, nil
	case "execute_in_session":
		if parser.HasExtraAgentDelimiter(in.SQL) {
			return nil, ErrUnsupportedChange
		}
		cl, err := classify(ctx, in.SQL)
		if err != nil || cl.StatementCount != 1 || cl.ReturnsRows {
			return nil, ErrUnsupportedChange
		}
		if a.status.Access == "read_only" && cl.Kind != classifier.KindDQL {
			return nil, ErrReadRequired
		}
		switch cl.Kind {
		case classifier.KindDQL:
			if a.status.Access == "read_write" {
				return []string{access.PermConnDQL, access.PermConnDML}, nil
			}
		case classifier.KindDML, classifier.KindDDL:
		default:
			return nil, ErrUnsupportedChange
		}
		return []string{permissionForKind(cl.Kind)}, nil
	}
	return nil, ErrValidation
}
