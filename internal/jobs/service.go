package jobs

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/pagination"
)

type Store interface {
	ListUserWorkspaceJobs(ctx context.Context, orgID, workspaceID, accountID int64, page, pageSize int) (pagination.Page[Record], error)
	GetUserWorkspaceJob(ctx context.Context, orgID, workspaceID, accountID int64, jobID string) (Record, bool, error)
	ListUserWorkspaceJobEvents(ctx context.Context, orgID, workspaceID, accountID int64, jobID, afterID string, limit int) (EventPage, error)
	RequestCancelUserWorkspaceJob(ctx context.Context, orgID, workspaceID, accountID int64, jobID string) (Record, bool, error)
}

var _ Store = (*DatabaseStore)(nil)

type Service struct {
	store    Store
	requirer *access.Requirer
	logger   *slog.Logger
}

type Deps struct {
	Store    Store
	Requirer *access.Requirer
	Logger   *slog.Logger
}

func New(deps Deps) *Service {
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	return &Service{store: deps.Store, requirer: deps.Requirer, logger: deps.Logger}
}

var ErrValidation = errors.New("jobs: validation failed")

const (
	defaultPage     = 1
	defaultPageSize = 25
	maxPageSize     = 100
)

// ValidationError carries field-safe paging validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "jobs: validation failed" }
func (e *ValidationError) Unwrap() error { return ErrValidation }

// parsePaging parses raw paging parameters after authorization, so a caller
// without workspace access learns nothing about the shape of valid input.
// An empty value selects the default.
func parsePaging(rawPage, rawPageSize string) (int, int, error) {
	page, pageSize := defaultPage, defaultPageSize
	fields := map[string]string{}
	if raw := strings.TrimSpace(rawPage); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			fields["page"] = "Page must be a positive integer."
		} else {
			page = value
		}
	}
	if raw := strings.TrimSpace(rawPageSize); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > maxPageSize {
			fields["page_size"] = "Page size must be between 1 and 100."
		} else {
			pageSize = value
		}
	}
	if len(fields) != 0 {
		return 0, 0, &ValidationError{Fields: fields}
	}
	return page, pageSize, nil
}

type ListInput struct {
	OrgID       int64
	WorkspaceID int64
	RawPage     string
	RawPageSize string
}

func (s *Service) List(ctx context.Context, p access.Principal, in ListInput) (pagination.Page[Record], error) {
	orgID := in.OrgID
	wsID := in.WorkspaceID
	rawPage := in.RawPage
	rawPageSize := in.RawPageSize

	if _, err := s.requirer.WorkspaceMember(ctx, p, orgID, wsID); err != nil {
		return pagination.Page[Record]{}, err
	}
	page, pageSize, err := parsePaging(rawPage, rawPageSize)
	if err != nil {
		return pagination.Page[Record]{}, err
	}
	return s.store.ListUserWorkspaceJobs(ctx, orgID, wsID, p.Subject.ID, page, pageSize)
}

type GetInput struct {
	OrgID       int64
	WorkspaceID int64
	JobID       string
}

func (s *Service) Get(ctx context.Context, p access.Principal, in GetInput) (Record, error) {
	orgID := in.OrgID
	wsID := in.WorkspaceID
	jobID := in.JobID

	if _, err := s.requirer.WorkspaceMember(ctx, p, orgID, wsID); err != nil {
		return Record{}, err
	}
	job, found, err := s.store.GetUserWorkspaceJob(ctx, orgID, wsID, p.Subject.ID, jobID)
	if err != nil {
		return Record{}, err
	}
	if !found {
		return Record{}, ErrNotFound
	}
	return job, nil
}

type EventsInput struct {
	OrgID       int64
	WorkspaceID int64
	JobID       string
	AfterID     string
	RawPageSize string
}

func (s *Service) Events(ctx context.Context, p access.Principal, in EventsInput) (EventPage, error) {
	orgID := in.OrgID
	wsID := in.WorkspaceID
	jobID := in.JobID
	afterID := in.AfterID
	rawPageSize := in.RawPageSize

	if _, err := s.requirer.WorkspaceMember(ctx, p, orgID, wsID); err != nil {
		return EventPage{}, err
	}
	_, pageSize, err := parsePaging("", rawPageSize)
	if err != nil {
		return EventPage{}, err
	}
	return s.store.ListUserWorkspaceJobEvents(ctx, orgID, wsID, p.Subject.ID, jobID, afterID, pageSize)
}

type RequestCancelInput struct {
	OrgID       int64
	WorkspaceID int64
	JobID       string
}

func (s *Service) RequestCancel(ctx context.Context, p access.Principal, in RequestCancelInput) (Record, error) {
	orgID := in.OrgID
	wsID := in.WorkspaceID
	jobID := in.JobID

	if _, err := s.requirer.WorkspaceMember(ctx, p, orgID, wsID); err != nil {
		return Record{}, err
	}
	job, found, err := s.store.RequestCancelUserWorkspaceJob(ctx, orgID, wsID, p.Subject.ID, jobID)
	if err != nil {
		return Record{}, err
	}
	if !found {
		return Record{}, ErrNotFound
	}
	return job, nil
}
