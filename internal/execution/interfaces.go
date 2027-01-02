package execution

import (
	"context"
	"io"

	"github.com/sqlwarden/internal/credentials"
	"github.com/sqlwarden/internal/engine/ddl"
	"github.com/sqlwarden/internal/engine/metadata"
	"github.com/sqlwarden/internal/execution/resultstream"
)

// TargetPolicy vets a target before any connection to it is attempted.
type TargetPolicy interface {
	// Check returns an error when connecting to dsn is not allowed. The dsn may
	// contain secrets and must not be logged.
	Check(ctx context.Context, driver, dsn string) error
}

// Prober connects to and pings a target, then runs fn against the short-lived
// inspector, which is closed afterwards.
type Prober interface {
	// Probe returns the error of the connection attempt or of fn. The inspector
	// must not be used after fn returns.
	Probe(ctx context.Context, scope Scope, creds credentials.Credentials, limits Limits, fn func(metadata.SchemaInspector) error) error
}

// Sessions manages the lifetime of target database sessions.
type Sessions interface {
	// Open reuses the account's database session unless the request is
	// ephemeral, read-only, or scoped to a grant. It resolves credentials and
	// checks the target policy every time. A revocation that covers the
	// scope ends the session, and Open then returns ErrOpenRevoked.
	Open(ctx context.Context, req OpenRequest) (SessionInfo, error)
	// RevocationCount returns a number that changes with every revocation. A
	// revocation after the caller authorized but before it called Open finds
	// nothing to end. A caller that compares the number from before it authorized
	// with the one after Open knows whether it must authorize again.
	RevocationCount() uint64
	// Get describes a session, or returns ErrSessionNotFound.
	Get(ctx context.Context, scope Scope, id SessionID) (SessionInfo, error)
	// List describes the sessions that match filter.
	List(ctx context.Context, filter SessionFilter) ([]SessionInfo, error)
	// Close ends a session and rolls back its open transaction. Closing an
	// unknown session is not an error.
	Close(ctx context.Context, scope Scope, id SessionID) error
}

// Queries runs statements on a database session. A session runs one statement
// at a time, so concurrent calls wait for each other. Callers authorize and
// classify the SQL.
type Queries interface {
	// Query runs a read statement and returns its first page.
	Query(ctx context.Context, scope Scope, req QueryRequest) (QueryResult, error)
	// Fetch returns the next page of a cursor. The cursor closes itself when it
	// is exhausted.
	Fetch(ctx context.Context, scope Scope, req FetchRequest) (QueryResult, error)
	// CloseCursor releases a cursor early and stops its statement on the target
	// when the engine can do that without losing data or the session. What a
	// stopped read changed through a function is undone. An empty cursor id is a
	// no-op. An unknown cursor is a no-op except for an agent action, which
	// returns ErrStopUnconfirmed. Agent actions also return cleanup errors,
	// including ErrStopUnconfirmed when the statement may still be running.
	CloseCursor(ctx context.Context, scope Scope, id SessionID, cursor CursorID) error
	// Execute runs a statement that may change data. When ctx ends before the
	// statement does, the error matches ErrOutcomeUnknown because the target may
	// have applied it.
	Execute(ctx context.Context, scope Scope, req ExecuteRequest) (ExecuteResult, error)
	// Cancel stops the running statement. The session survives when the driver
	// can cancel a single statement, and is discarded otherwise.
	Cancel(ctx context.Context, scope Scope, id SessionID) error
	// Stream writes the whole result of a read statement to w and holds the
	// session until it is done.
	Stream(ctx context.Context, scope Scope, id SessionID, req StreamRequest, w io.Writer) (resultstream.StreamResult, error)
}

// Transactions controls the transaction mode and open transaction of a database
// session.
type Transactions interface {
	// Status returns the transaction state.
	Status(ctx context.Context, scope Scope, id SessionID) (TxStatus, error)
	// SetMode switches between auto-commit and manual commit mode. It returns
	// ErrTransactionOpen when auto is requested while a transaction is open.
	// Read-only sessions refuse manual commit mode with ErrReadOnlyUnsupported.
	SetMode(ctx context.Context, scope Scope, id SessionID, mode TxMode) (TxStatus, error)
	// Commit commits the open transaction, or returns ErrNoOpenTransaction. It
	// returns ErrTransactionLost when the session is gone and ErrOutcomeUnknown
	// when ctx ends first.
	Commit(ctx context.Context, scope Scope, id SessionID) (TxStatus, error)
	// Rollback discards the open transaction, or returns ErrNoOpenTransaction. It
	// returns ErrTransactionLost when the session is gone.
	Rollback(ctx context.Context, scope Scope, id SessionID) (TxStatus, error)
}

// Metadata inspects the target's schema through a database session. An
// operation the engine lacks returns an error that matches one of the
// unsupported errors.
type Metadata interface {
	// LoadChildren lists one navigator folder of every requested parent.
	LoadChildren(ctx context.Context, scope Scope, id SessionID, req ChildrenRequest) (map[metadata.ScopePath][]metadata.Child, error)
	// InspectObjects returns the details of the objects named by refs.
	InspectObjects(ctx context.Context, scope Scope, id SessionID, refs []metadata.ObjectRef) ([]metadata.Object, error)
	// InspectRelationships returns the relationships of the objects in a scope.
	InspectRelationships(ctx context.Context, scope Scope, id SessionID, path metadata.ScopePath) (*metadata.RelationshipGraph, error)
	// InspectDefinition returns the definition of one object.
	InspectDefinition(ctx context.Context, scope Scope, id SessionID, ref metadata.ObjectRef) (*metadata.Descriptor, error)
	// CurrentScope returns where unqualified names resolve, or an empty path
	// when the engine cannot tell.
	CurrentScope(ctx context.Context, scope Scope, id SessionID) (metadata.ScopePath, error)
}

// Capabilities reports what a database session's engine supports and applies
// structured DDL.
type Capabilities interface {
	// Capabilities returns the capabilities of the session's engine.
	Capabilities(ctx context.Context, scope Scope, id SessionID) (SessionCapabilities, error)
	// ApplyDDL validates req against the engine's DDL support and runs it. An
	// invalid request matches ErrInvalidDDL.
	ApplyDDL(ctx context.Context, scope Scope, id SessionID, req ddl.Request) (TxStatus, error)
}

// Revoker closes database sessions when access to them is withdrawn and reports
// how many were affected. The Revoke methods also stop the sessions that are
// being opened, so none of those appears later, and return when the sessions
// have ended. When ctx is done first they return ErrStillClosing.
type Revoker interface {
	// CountForConnection returns the number of accounts that have a database
	// session on the connection or are opening one. Private sessions count,
	// although List does not return them.
	CountForConnection(ctx context.Context, connID string) (int, error)
	// RevokeConnection closes every database session on the connection.
	RevokeConnection(ctx context.Context, connID string) (int, error)
	// RevokeWorkspaceAccount closes the account's database sessions in the
	// workspace.
	RevokeWorkspaceAccount(ctx context.Context, wsID, accountID string) (int, error)
	// RevokeOrgAccount closes the account's database sessions in the organization.
	RevokeOrgAccount(ctx context.Context, orgID, accountID string) (int, error)
	// RevokeGrant closes the database sessions opened under the grant.
	RevokeGrant(ctx context.Context, grantID string) (int, error)
}

// Runtime is the full execution contract. Every operation is keyed by an
// opaque SessionID and re-checks Scope; request contexts bound only the
// individual operation, never the lifetime of a session or cursor.
type Runtime interface {
	// RevokeAgents stops sessions and openings in one organization, excluding
	// sessions that need only read access when changesOnly is true. ErrStillClosing means cleanup continues.
	RevokeAgents(ctx context.Context, orgID string, changesOnly bool) (int, error)
	Sessions
	Queries
	Transactions
	Metadata
	Capabilities
	Revoker
	Prober
}
