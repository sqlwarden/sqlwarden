package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/uptrace/bun"
)

// Job types, and the values of the job and event columns. Workers claim higher
// priorities first.
const (
	TypeFileContentReap = "file_content_reap"
	TypeExportQueryCSV  = "export_query_csv"
	TypeSessionRevoke   = "session_revoke"

	EventLevelInfo  = "info"
	EventLevelWarn  = "warn"
	EventLevelError = "error"

	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"

	VisibilityUser     = "user"
	VisibilityInternal = "internal"

	PriorityLow      = -100
	PriorityNormal   = 0
	PriorityHigh     = 100
	PriorityCritical = 1000
)

// Errors of the job queue for callers to match with errors.Is.
var (
	ErrUnknownType            = errors.New("unknown job type")
	ErrNotFound               = access.ErrNotFound
	ErrNotRunnable            = errors.New("job is not runnable")
	ErrNotOwned               = errors.New("job is not owned by account")
	ErrInvalidScope           = errors.New("job scope is invalid")
	ErrInvalidEvent           = errors.New("job event is invalid")
	ErrActiveExists           = errors.New("active singleton job already exists")
	ErrSingletonKeyNotAllowed = errors.New("singleton key not allowed for non-singleton enqueue")
)

// Record mirrors a persisted job row. Payloads are stored as strings for
// SQLite/Postgres portability and decoded by type-specific handlers.
type Record struct {
	bun.BaseModel     `bun:"table:jobs"`
	ID                string     `bun:",pk" json:"id"`
	Type              string     `bun:",notnull" json:"type"`
	SingletonKey      string     `bun:",nullzero" json:"-"`
	Visibility        string     `bun:",notnull" json:"visibility"`
	Status            string     `bun:",notnull" json:"status"`
	OrgID             *int64     `bun:",nullzero" json:"org_id,omitempty"`
	WorkspaceID       *int64     `bun:",nullzero" json:"workspace_id,omitempty"`
	OwnerAccountID    *int64     `bun:",nullzero" json:"owner_account_id,omitempty"`
	RunAt             time.Time  `bun:",notnull" json:"run_at"`
	Priority          int        `bun:",notnull" json:"priority"`
	Attempts          int        `bun:",notnull" json:"attempts"`
	MaxAttempts       int        `bun:",notnull" json:"max_attempts"`
	ClaimedBy         string     `bun:",nullzero" json:"-"`
	ClaimedUntil      *time.Time `bun:",nullzero" json:"-"`
	StartedAt         *time.Time `bun:",nullzero" json:"started_at,omitempty"`
	FinishedAt        *time.Time `bun:",nullzero" json:"finished_at,omitempty"`
	CancelRequestedAt *time.Time `bun:",nullzero" json:"cancel_requested_at,omitempty"`
	ErrorCode         string     `bun:",nullzero" json:"error_code,omitempty"`
	ErrorMessage      string     `bun:",nullzero" json:"error_message,omitempty"`
	InputJSON         string     `bun:",nullzero" json:"-"`
	OutputJSON        string     `bun:",nullzero" json:"-"`
	Output            any        `bun:"-" json:"output,omitempty"`
	CreatedAt         time.Time  `bun:",notnull" json:"created_at"`
	UpdatedAt         time.Time  `bun:",notnull" json:"updated_at"`
}

// EnqueueInput describes a new job. Callers provide type-specific input as a
// JSON-marshalable value; handlers own validation after decoding.
type EnqueueInput struct {
	Type           string
	SingletonKey   string
	Visibility     string
	OrgID          *int64
	WorkspaceID    *int64
	OwnerAccountID *int64
	RunAt          time.Time
	Priority       int
	MaxAttempts    int
	Input          any
}

// Event is a user-facing progress entry for a user-visible job. Events are
// intentionally separate from server logs and audit logs.
type Event struct {
	bun.BaseModel `bun:"table:job_events"`
	ID            string    `bun:",pk" json:"id"`
	JobID         string    `bun:",notnull" json:"job_id"`
	Level         string    `bun:",notnull" json:"level"`
	Code          string    `bun:",notnull" json:"code"`
	Message       string    `bun:",notnull" json:"message"`
	DetailsJSON   string    `bun:",nullzero" json:"-"`
	Details       any       `bun:"-" json:"details,omitempty"`
	CreatedAt     time.Time `bun:",notnull" json:"created_at"`
}

// EventInput describes a new job event. Details must be safe for users and
// must not contain SQL text, credentials, bind values, row values, or secrets.
type EventInput struct {
	JobID   string
	Level   string
	Code    string
	Message string
	Details any
}

// EventPage is a batch of events, oldest first. Passing NextAfterID as the next
// position continues after it; it is empty when the batch is.
type EventPage struct {
	Items       []Event `json:"items"`
	NextAfterID string  `json:"next_after_id,omitempty"`
}

// EventWriter records user-facing job progress. Implementations may be
// best-effort; handlers should treat events as progress UX, not job state.
type EventWriter interface {
	// Info records normal progress.
	Info(ctx context.Context, code, message string, details any)
	// Warn records a problem that does not stop the job.
	Warn(ctx context.Context, code, message string, details any)
	// Error records why the job cannot succeed.
	Error(ctx context.Context, code, message string, details any)
}

// Runtime is what a handler receives for one attempt: the claimed job and a
// writer for its events.
type Runtime struct {
	Job    Record
	Events EventWriter
}

// Handler executes one claimed job. It must honor ctx cancellation for
// cooperative shutdown and user-requested cancellation.
type Handler interface {
	// Handle runs one attempt. The output is stored as JSON. An error made by
	// Retryable is tried again while attempts are left.
	Handle(ctx context.Context, runtime Runtime) (any, error)
}

// HandlerFunc adapts a function to [Handler].
type HandlerFunc func(context.Context, Runtime) (any, error)

// Handle implements [Handler].
func (fn HandlerFunc) Handle(ctx context.Context, runtime Runtime) (any, error) {
	return fn(ctx, runtime)
}

// Definition says how jobs of one type run. MaxAttempts below 1 means one
// attempt, a nil Backoff waits a minute between attempts, and a Timeout of zero
// sets no limit.
type Definition struct {
	Type        string
	Handler     Handler
	MaxAttempts int
	Backoff     func(attempt int) time.Duration
	Timeout     time.Duration
}

// Registry maps job types to their definitions. Register everything before a
// Runner starts, because it has no locking.
type Registry struct {
	defs map[string]Definition
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{defs: map[string]Definition{}}
}

// Register adds def with its defaults filled in and replaces an earlier
// definition of the same type.
func (r *Registry) Register(def Definition) {
	if def.MaxAttempts <= 0 {
		def.MaxAttempts = 1
	}
	if def.Backoff == nil {
		def.Backoff = func(int) time.Duration { return time.Minute }
	}
	r.defs[def.Type] = def
}

// Definition returns the definition of a job type, or false when none is
// registered. It accepts a nil registry.
func (r *Registry) Definition(jobType string) (Definition, bool) {
	if r == nil {
		return Definition{}, false
	}
	def, ok := r.defs[jobType]
	return def, ok
}

// CodedError is a job failure with a stable code. Code and Message are shown to
// the job's owner and must not contain secrets or SQL text.
type CodedError struct {
	Code      string
	Message   string
	Retryable bool
}

func (e CodedError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Code != "" {
		return e.Code
	}
	return "job failed"
}

// Retryable returns a failure that is tried again while the job has attempts
// left.
func Retryable(code, message string) error {
	return CodedError{Code: code, Message: message, Retryable: true}
}

// Permanent returns a failure that ends the job at once.
func Permanent(code, message string) error {
	return CodedError{Code: code, Message: message}
}

func jobError(err error) (code, message string, retryable bool) {
	if err == nil {
		return "", "", false
	}
	var coded CodedError
	if errors.As(err, &coded) {
		code = coded.Code
		message = coded.Message
		retryable = coded.Retryable
	}
	if code == "" {
		code = "job_failed"
	}
	if message == "" {
		message = err.Error()
	}
	return code, message, retryable
}

func marshalPayload(value any) (string, error) {
	if value == nil {
		return "", nil
	}
	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
