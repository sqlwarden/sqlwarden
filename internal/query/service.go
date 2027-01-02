package query

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/audit"
	"github.com/sqlwarden/internal/config"
	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/execution"
	"github.com/sqlwarden/internal/pagination"
	querycompletion "github.com/sqlwarden/internal/query/completion"
	"github.com/sqlwarden/internal/schema"
)

const (
	modeBackend = "backend"

	messageHistoryDisabled   = "Query history is not enabled for this connection."
	messageFavoritesDisabled = "Query favorites are not enabled for this workspace."
)

// Store is the persistence the query use cases need.
type Store interface {
	// InsertQueryHistoryEntry records entry and deletes the account's oldest
	// entries on the connection beyond retentionCount.
	InsertQueryHistoryEntry(ctx context.Context, entry database.QueryHistoryEntry, retentionCount int) (database.QueryHistoryEntry, error)
	// ListQueryHistory returns a page of the account's history on a connection,
	// newest first.
	ListQueryHistory(ctx context.Context, connectionID, accountID int64, search string, page, pageSize int) (pagination.Page[database.QueryHistoryEntry], error)
	// ListQueryHistoryForWorkspace returns a page of the account's history
	// across a workspace, or on one connection when connectionID is set.
	ListQueryHistoryForWorkspace(ctx context.Context, workspaceID, accountID int64, connectionID *int64, search string, page, pageSize int) (pagination.Page[database.QueryHistoryEntry], error)
	// DeleteQueryHistoryEntry returns false unless the entry belongs to the
	// account and connection.
	DeleteQueryHistoryEntry(ctx context.Context, id, connectionID, accountID int64) (bool, error)
	// ClearQueryHistoryForConnection deletes the account's history on the
	// connection.
	ClearQueryHistoryForConnection(ctx context.Context, connectionID, accountID int64) error

	// ListQueryFavorites returns the account's favorites in the workspace by
	// name.
	ListQueryFavorites(ctx context.Context, workspaceID, accountID int64, search string) ([]database.QueryFavorite, error)
	// CreateQueryFavorite stores fav and returns it with its id.
	CreateQueryFavorite(ctx context.Context, fav database.QueryFavorite) (database.QueryFavorite, error)
	// UpdateQueryFavorite returns false unless the favorite belongs to the
	// account and workspace.
	UpdateQueryFavorite(ctx context.Context, id, workspaceID, accountID int64, name, sqlText string) (database.QueryFavorite, bool, error)
	// DeleteQueryFavorite returns false unless the favorite belongs to the
	// account and workspace.
	DeleteQueryFavorite(ctx context.Context, id, workspaceID, accountID int64) (bool, error)
}

// Policy is the effective runtime configuration for a workspace.
type Policy struct {
	AgentMaxDuration         time.Duration
	AgentSessionIdle         time.Duration
	AgentTransactionIdle     time.Duration
	AgentMaxRows             int
	AgentMaxBytes            int64
	AgentMaxActionsPerMinute int

	AgentLimits      execution.AgentSessionLimits
	HistoryMode      string
	HistoryRetention int
	FavoritesMode    string
	MaxRows          int
	MaxBytes         int64
	CursorPageSize   int
}

// Settings resolves the effective Policy for a workspace.
type Settings interface {
	// ForWorkspace returns the policy in effect now for ws.
	ForWorkspace(ctx context.Context, ws access.Workspace) (Policy, error)
}

// Runtime is the subset of the execution runtime the query use cases drive.
type Runtime interface {
	execution.Sessions
	execution.Queries
	execution.Transactions
	execution.Metadata
	execution.Capabilities
}

// Deps are the ports of a Service.
type Deps struct {
	Store     Store
	Settings  Settings
	Requirer  *access.Requirer
	Runtime   Runtime
	Analyzers Analyzers
	// SchemaStore reads navigator settings and Navigator caches schema
	// metadata. Navigator defaults to a memory-only navigator.
	SchemaStore              SchemaStore
	Navigator                *schema.Navigator
	SchemaRequestsPerMinute  int
	SchemaLiveLoadsPerMinute int
	SearchLiveLoads          int
	// Engines defaults to EngineRegistry.
	Engines SchemaEngines
	// Completion defaults to a completion coordinator over the registered
	// engines.
	Completion Completer
	Audit      audit.Writer
	Logger     *slog.Logger
}

// Service implements the query use cases on database sessions. Every method
// authorizes the principal itself.
type Service struct {
	deps Deps
	// reads maps the readKey of each running delegated read to its cancel function.
	reads           sync.Map
	agents          sync.Map
	idleNotices     idleNotices
	actions         grantRate
	schemaRequests  grantRate
	schemaLiveLoads grantRate
}

// New returns a Service and fills in the optional dependencies that are nil.
func New(deps Deps) *Service {
	if deps.SearchLiveLoads == 0 {
		deps.SearchLiveLoads = config.DefaultSearchLiveLoads
	}
	if deps.SchemaRequestsPerMinute == 0 {
		deps.SchemaRequestsPerMinute = config.DefaultSchemaRequestsPerMinute
	}
	if deps.SchemaLiveLoadsPerMinute == 0 {
		deps.SchemaLiveLoadsPerMinute = config.DefaultSchemaLiveLoadsPerMinute
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if deps.Analyzers == nil {
		deps.Analyzers = EngineAnalyzers{}
	}
	if deps.Engines == nil {
		deps.Engines = EngineRegistry{}
	}
	if deps.Completion == nil {
		deps.Completion = querycompletion.NewCoordinator()
	}
	if deps.Navigator == nil {
		deps.Navigator = schema.NewNavigator(nil, deps.Logger)
	}
	return &Service{deps: deps}
}

// ListQuery is the search and pagination input for list operations.
type ListQuery struct {
	Search   string
	Page     int
	PageSize int
}

func (s *Service) accountID(p access.Principal) int64 { return p.Subject.ID }
