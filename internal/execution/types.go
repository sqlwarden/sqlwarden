package execution

import (
	"github.com/sqlwarden/internal/connection"
	"github.com/sqlwarden/internal/engine"
	"github.com/sqlwarden/internal/engine/ddl"
	"github.com/sqlwarden/internal/engine/explain"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/engine/result"
	"github.com/sqlwarden/internal/engine/statement"
)

// SessionID is an opaque capability naming one database session. It is
// unrelated to an HTTP sign-in session.
type SessionID string

// CursorID is an opaque capability naming one result cursor owned by a database
// session.
type CursorID string

// Scope identifies the principal and catalog resources a database session
// belongs to. IDs are strings so the runtime stays independent of the application
// database's key representation.
type Scope struct {
	OrgID        string
	WorkspaceID  string
	AccountID    string
	ConnectionID string
	// GrantID is set for work under a grant. Its sessions are always ephemeral,
	// and neither the account nor another grant can reach them.
	GrantID string
}

// Valid reports whether every identifier is present.
func (s Scope) Valid() bool {
	return s.OrgID != "" && s.WorkspaceID != "" && s.AccountID != "" && s.ConnectionID != ""
}

// Limits are the resource ceilings fixed when an operation begins.
type Limits struct {
	MaxRows  int
	MaxBytes int64
}

// ReapInterval is the runtime's interval for checking idle sessions.
const ReapInterval = connection.ReapInterval

// AgentSessionLimits bounds concurrent agent sessions on one connection.
type AgentSessionLimits = connection.AgentSessionLimits

// OpenRequest asks for a database session on the connection in Scope. An
// Ephemeral session is private to the caller, who must close it.
type OpenRequest struct {
	Scope     Scope
	Ephemeral bool
	// ReadOnly requires the engine's read-only protections for every statement. It always
	// opens a private database session that the caller must close.
	ReadOnly bool
	// Analyze subjects a protected session to change-policy revocation.
	Analyze bool
	// Limits cap result size for statements run on the session; zero values
	// leave the driver defaults.
	Limits Limits
	// AgentLimits must be positive when Scope names a grant.
	AgentLimits AgentSessionLimits
	// AgentAutoCommit requests a pinned writable session with no manual mode.
	// It requires AgentEnded, cannot be read-only and never falls back.
	AgentAutoCommit bool
	// AgentManualCommit requests direct manual-commit support for a named agent session.
	// It requires AgentEnded and is exclusive with ReadOnly, Analyze and other agent modes.
	AgentManualCommit bool
	// AgentNative requests an isolated native connection with no managed transactions.
	// An AgentEnded callback makes this a persistent session; otherwise only one action can use it.
	AgentNative bool
	// AgentEnded requests a pinned session and receives its automatic rollback and cleanup uncertainty at close.
	AgentEnded func(rollback, unknown bool, reason string)
}

// SessionInfo describes a database session. A nil TunnelHealthy means that the
// health of an SSH tunnel is not known or that there is none. Reused reports
// that Open returned an existing session.
type SessionInfo struct {
	ID            SessionID
	Scope         Scope
	Driver        string
	TunnelHealthy *bool
	Reused        bool
}

// SessionFilter selects database sessions. AccountID and WorkspaceID together
// match one account's sessions in that workspace; AccountID alone matches that
// account's sessions in every workspace; WorkspaceID alone matches every
// account's sessions in the workspace (callers must authorize that view). A
// filter with neither is invalid.
type SessionFilter struct {
	AccountID   string
	WorkspaceID string
}

// TxMode is "auto" (auto-commit) or "manual" (manual commit mode).
type TxMode string

// The transaction modes of a database session.
const (
	TxModeAuto   TxMode = "auto"
	TxModeManual TxMode = "manual"
)

// StopReason says what stopped a cursor before its result was read to the end.
type StopReason string

// The reasons for which a runtime stops a cursor that its user did not close.
const (
	StoppedByStatement StopReason = "statement"
	StoppedByCommit    StopReason = "commit"
)

// StoppedCursor is a cursor that ended because of other work in its
// transaction.
type StoppedCursor struct {
	ID     CursorID
	Reason StopReason
}

// TxStatus is a snapshot of a database session's transaction. Statements holds
// a short label for each pending statement. StoppedCursors holds the cursors of
// the session that were stopped most recently, newest first; it is limited in
// length, and a cursor leaves it when it is fetched, closed or idle for long.
type TxStatus struct {
	StoppedCursors    []StoppedCursor
	Mode              TxMode
	Open              bool
	PendingStatements int
	Statements        []string
	// CancelDiscardsChanges reports whether cancelling a statement can roll
	// back uncommitted changes.
	CancelDiscardsChanges bool
}

// QueryRequest is a read statement to run on a database session. UseCursor
// returns one page and keeps the rest available to Fetch. Explain, when set,
// runs instead of SQL.
type QueryRequest struct {
	SessionID SessionID
	SQL       string
	Args      []any
	Limits    Limits
	UseCursor bool
	// RequireCursor makes a UseCursor query fail with ErrCursorsUnsupported
	// instead of falling back to a buffered read.
	RequireCursor bool
	PageSize      int
	Explain       *explain.Plan
	// PlainPlan requires a protected estimated plan on a read-only session.
	PlainPlan bool
	// Analyze requires a protected actual plan and cannot return a row set.
	Analyze bool
}

// FetchRequest asks for the next page of a cursor.
type FetchRequest struct {
	// SessionID may be empty: the cursor ID alone then addresses the cursor,
	// which must still belong to a session within the caller's scope.
	SessionID SessionID
	CursorID  CursorID
	PageSize  int
	Limits    Limits
}

// QueryResult is one page of a result. CursorID is empty when nothing is left
// to fetch.
type QueryResult struct {
	ActualPlan  engine.ActualPlan
	Result      *result.ResultSet
	CursorID    CursorID
	Exhausted   bool
	Transaction TxStatus
}

// ExecuteRequest is a statement to run for its effect. Explain, when set, runs
// instead of SQL. DDL must be nil because structured DDL goes through ApplyDDL.
// With ReturnsRows the result holds the rows of the statement, within Limits,
// instead of the number of affected rows.
type ExecuteRequest struct {
	SessionID SessionID
	SQL       string
	Args      []any
	Limits    Limits
	Explain   *explain.Plan
	DDL       *ddl.Request

	ReturnsRows bool
}

// ExecuteResult is the outcome of an executed statement and the transaction
// state after it.
type ExecuteResult struct {
	Result      *result.ResultSet
	Transaction TxStatus
}

// StreamRequest is a read statement whose whole result is written out in
// Format.
type StreamRequest struct {
	SQL        string
	Format     string
	Limits     Limits
	OnProgress func(rows, bytes int64)
}

// ChildrenRequest names one navigator folder of a batch of parents. All parents
// are of NodeKind and in Database.
type ChildrenRequest struct {
	NodeKind   string
	FolderKind string
	Database   string
	Parents    []metadata.ScopePath
}

// SessionCapabilities describes what the session's engine supports. Schema is
// the engine's static navigator grammar. Objects reports object inspection,
// which an engine can support without a navigator grammar.
type SessionCapabilities struct {
	Schema        *metadata.Tree
	DDL           *ddl.Spec
	Statements    *statement.Spec
	Objects       bool
	Relationships bool
	Definitions   bool
}
