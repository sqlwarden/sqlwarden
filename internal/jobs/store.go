package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/sqlwarden/internal/database"
	"github.com/sqlwarden/internal/pagination"
	"github.com/uptrace/bun"
)

const (
	maxEventMessageLength = 1000
	maxEventCodeLength    = 128
	maxEventDetailsBytes  = 16 * 1024
)

// DatabaseStore keeps the job queue in the application database. Several processes
// can share one queue.
type DatabaseStore struct {
	db *database.DB
}

// NewStore returns a store on db.
func NewStore(db *database.DB) *DatabaseStore {
	return &DatabaseStore{db: db}
}

// Enqueue queues a job. It refuses a singleton key with
// ErrSingletonKeyNotAllowed; use EnqueueSingleton for those jobs.
func (s *DatabaseStore) Enqueue(ctx context.Context, input EnqueueInput) (Record, error) {
	if strings.TrimSpace(input.SingletonKey) != "" {
		return Record{}, ErrSingletonKeyNotAllowed
	}
	job, err := newRecord(input)
	if err != nil {
		return Record{}, err
	}
	_, err = s.db.NewInsert().Model(&job).Exec(ctx)
	if err != nil {
		return Record{}, err
	}
	return job, nil
}

// EnqueueSingleton inserts a job that may have only one active queued/running
// instance for the same singleton key across all API/worker processes.
func (s *DatabaseStore) EnqueueSingleton(ctx context.Context, input EnqueueInput) (Record, bool, error) {
	if strings.TrimSpace(input.SingletonKey) == "" {
		return Record{}, false, ErrInvalidScope
	}
	job, err := newRecord(input)
	if err != nil {
		return Record{}, false, err
	}
	_, err = s.db.NewInsert().Model(&job).Exec(ctx)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return Record{}, false, ErrActiveExists
		}
		return Record{}, false, err
	}
	return job, true, nil
}

func newRecord(input EnqueueInput) (Record, error) {
	if input.Type == "" {
		return Record{}, ErrUnknownType
	}
	if input.Visibility == "" {
		input.Visibility = VisibilityUser
	}
	if input.Visibility != VisibilityUser && input.Visibility != VisibilityInternal {
		return Record{}, ErrInvalidScope
	}
	if input.Visibility == VisibilityUser && (input.OrgID == nil || input.WorkspaceID == nil || input.OwnerAccountID == nil) {
		return Record{}, ErrInvalidScope
	}
	if input.RunAt.IsZero() {
		input.RunAt = time.Now()
	}
	if input.MaxAttempts <= 0 {
		input.MaxAttempts = 1
	}
	payload, err := marshalPayload(input.Input)
	if err != nil {
		return Record{}, err
	}
	now := time.Now()
	return Record{
		ID:             database.NewID(),
		Type:           input.Type,
		SingletonKey:   strings.TrimSpace(input.SingletonKey),
		Visibility:     input.Visibility,
		Status:         StatusQueued,
		OrgID:          input.OrgID,
		WorkspaceID:    input.WorkspaceID,
		OwnerAccountID: input.OwnerAccountID,
		RunAt:          input.RunAt,
		Priority:       input.Priority,
		MaxAttempts:    input.MaxAttempts,
		InputJSON:      payload,
		CreatedAt:      now,
		UpdatedAt:      now,
	}, nil
}

// HasActiveJobType reports whether a queued or running job of the same
// visibility/type already exists. Internal schedulers use this to avoid
// accumulating redundant maintenance jobs when workers are busy.
func (s *DatabaseStore) HasActiveJobType(ctx context.Context, visibility, jobType string) (bool, error) {
	var exists bool
	err := s.db.NewSelect().Model((*Record)(nil)).
		ColumnExpr("COUNT(*) > 0").
		Where("visibility = ?", visibility).
		Where("type = ?", jobType).
		Where("status IN (?)", bun.List([]string{StatusQueued, StatusRunning})).
		Scan(ctx, &exists)
	return exists, err
}

// ActiveBySingletonKey returns the queued or running job with the key, or false
// when there is none.
func (s *DatabaseStore) ActiveBySingletonKey(ctx context.Context, singletonKey string) (Record, bool, error) {
	var job Record
	err := s.db.NewSelect().Model(&job).
		Where("singleton_key = ?", singletonKey).
		Where("status IN (?)", bun.List([]string{StatusQueued, StatusRunning})).
		OrderExpr("created_at DESC").
		Limit(1).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, false, nil
	}
	return job, err == nil, err
}

// RequestCancelSingleton cancels a queued singleton immediately or requests
// cooperative cancellation of a running singleton.
func (s *DatabaseStore) RequestCancelSingleton(ctx context.Context, singletonKey string) error {
	now := time.Now()
	_, err := s.db.NewUpdate().Model((*Record)(nil)).
		Set("status = CASE WHEN status = ? THEN ? ELSE status END", StatusQueued, StatusCancelled).
		Set("finished_at = CASE WHEN status = ? THEN ? ELSE finished_at END", StatusQueued, now).
		Set("cancel_requested_at = ?", now).
		Set("updated_at = ?", now).
		Where("singleton_key = ?", singletonKey).
		Where("status IN (?)", bun.List([]string{StatusQueued, StatusRunning})).
		Exec(ctx)
	return err
}

// ListUserWorkspaceJobs implements [Store]. A page holds at most 100 jobs.
func (s *DatabaseStore) ListUserWorkspaceJobs(ctx context.Context, orgID, workspaceID, accountID int64, page, pageSize int) (pagination.Page[Record], error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 25
	}
	if pageSize > 100 {
		pageSize = 100
	}

	offset := (page - 1) * pageSize

	total, err := s.db.NewSelect().
		Model((*Record)(nil)).
		Where("visibility = ?", VisibilityUser).
		Where("org_id = ? AND workspace_id = ? AND owner_account_id = ?", orgID, workspaceID, accountID).
		Count(ctx)
	if err != nil {
		return pagination.Page[Record]{}, err
	}

	var jobs []Record
	err = s.db.NewSelect().Model(&jobs).
		Where("visibility = ?", VisibilityUser).
		Where("org_id = ? AND workspace_id = ? AND owner_account_id = ?", orgID, workspaceID, accountID).
		OrderExpr("created_at DESC, id DESC").
		Limit(pageSize).
		Offset(offset).
		Scan(ctx)
	if err != nil {
		return pagination.Page[Record]{}, err
	}
	for i := range jobs {
		populateOutput(&jobs[i])
	}
	return pagination.Page[Record]{
		Items:    jobs,
		Page:     page,
		PageSize: pageSize,
		Total:    total,
	}, nil
}

// GetUserWorkspaceJob implements [Store].
func (s *DatabaseStore) GetUserWorkspaceJob(ctx context.Context, orgID, workspaceID, accountID int64, jobID string) (Record, bool, error) {
	var job Record
	err := s.db.NewSelect().Model(&job).
		Where("id = ?", jobID).
		Where("visibility = ?", VisibilityUser).
		Where("org_id = ? AND workspace_id = ? AND owner_account_id = ?", orgID, workspaceID, accountID).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, false, nil
	}
	if err == nil {
		populateOutput(&job)
	}
	return job, err == nil, err
}

// AppendEvent records one user-facing job progress event.
func (s *DatabaseStore) AppendEvent(ctx context.Context, input EventInput) (Event, error) {
	event, err := newEvent(input)
	if err != nil {
		return Event{}, err
	}
	var job Record
	if err := s.db.NewSelect().Model(&job).Column("id", "visibility").Where("id = ?", event.JobID).Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Event{}, ErrNotFound
		}
		return Event{}, err
	}
	if job.Visibility != VisibilityUser {
		return Event{}, ErrInvalidEvent
	}
	_, err = s.db.NewInsert().Model(&event).Exec(ctx)
	if err != nil {
		return Event{}, err
	}
	populateEventDetails(&event)
	return event, nil
}

// ListUserWorkspaceJobEvents lists user-visible progress events for a job the
// current account owns in the workspace. afterID is a ULID marker returned by a
// previous response; only newer events are returned.
func (s *DatabaseStore) ListUserWorkspaceJobEvents(ctx context.Context, orgID, workspaceID, accountID int64, jobID, afterID string, pageSize int) (EventPage, error) {
	if _, found, err := s.GetUserWorkspaceJob(ctx, orgID, workspaceID, accountID, jobID); err != nil {
		return EventPage{}, err
	} else if !found {
		return EventPage{}, ErrNotFound
	}
	if pageSize < 1 {
		pageSize = 100
	}
	if pageSize > 500 {
		pageSize = 500
	}
	var events []Event
	q := s.db.NewSelect().Model(&events).
		Where("job_id = ?", jobID).
		OrderExpr("id ASC").
		Limit(pageSize)
	if strings.TrimSpace(afterID) != "" {
		q = q.Where("id > ?", afterID)
	}
	if err := q.Scan(ctx); err != nil {
		return EventPage{}, err
	}
	for i := range events {
		populateEventDetails(&events[i])
	}
	page := EventPage{Items: events}
	if len(events) > 0 {
		page.NextAfterID = events[len(events)-1].ID
	}
	return page, nil
}

// RequestCancelUserWorkspaceJob implements [Store].
func (s *DatabaseStore) RequestCancelUserWorkspaceJob(ctx context.Context, orgID, workspaceID, accountID int64, jobID string) (Record, bool, error) {
	now := time.Now()
	var job Record
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		err := tx.NewSelect().Model(&job).
			Where("id = ?", jobID).
			Where("visibility = ?", VisibilityUser).
			Where("org_id = ? AND workspace_id = ? AND owner_account_id = ?", orgID, workspaceID, accountID).
			Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		switch job.Status {
		case StatusSucceeded, StatusFailed, StatusCancelled:
			return nil
		case StatusQueued:
			_, err = tx.NewUpdate().Model((*Record)(nil)).
				Set("status = ?", StatusCancelled).
				Set("cancel_requested_at = ?", now).
				Set("finished_at = ?", now).
				Set("updated_at = ?", now).
				Where("id = ?", job.ID).
				Exec(ctx)
		case StatusRunning:
			_, err = tx.NewUpdate().Model((*Record)(nil)).
				Set("cancel_requested_at = ?", now).
				Set("updated_at = ?", now).
				Where("id = ?", job.ID).
				Where("cancel_requested_at IS NULL").
				Exec(ctx)
		}
		if err != nil {
			return err
		}
		return tx.NewSelect().Model(&job).Where("id = ?", jobID).Scan(ctx)
	})
	if errors.Is(err, ErrNotFound) {
		return Record{}, false, nil
	}
	if err == nil {
		populateOutput(&job)
	}
	return job, err == nil, err
}

// ClaimDue takes the most urgent due job for workerID and marks it running
// until the lease ends. Of several workers only one gets a job. It returns
// false when no job is due.
func (s *DatabaseStore) ClaimDue(ctx context.Context, workerID string, now time.Time, lease time.Duration) (Record, bool, error) {
	var claimed Record
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var candidates []Record
		if err := tx.NewSelect().Model(&candidates).
			Where("status = ?", StatusQueued).
			Where("run_at <= ?", now).
			OrderExpr("priority DESC, run_at ASC, created_at ASC, id ASC").
			Limit(5).
			Scan(ctx); err != nil {
			return err
		}
		for _, candidate := range candidates {
			startedAt := now
			claimUntil := now.Add(lease)
			res, err := tx.NewUpdate().Model((*Record)(nil)).
				Set("status = ?", StatusRunning).
				Set("attempts = attempts + 1").
				Set("claimed_by = ?", workerID).
				Set("claimed_until = ?", claimUntil).
				Set("started_at = ?", startedAt).
				Set("updated_at = ?", now).
				Where("id = ?", candidate.ID).
				Where("status = ?", StatusQueued).
				Exec(ctx)
			if err != nil {
				return err
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if affected == 0 {
				continue
			}
			return tx.NewSelect().Model(&claimed).Where("id = ?", candidate.ID).Scan(ctx)
		}
		return nil
	})
	if err != nil {
		return Record{}, false, err
	}
	return claimed, claimed.ID != "", nil
}

func newEvent(input EventInput) (Event, error) {
	input.JobID = strings.TrimSpace(input.JobID)
	input.Level = strings.TrimSpace(input.Level)
	input.Code = strings.TrimSpace(input.Code)
	input.Message = strings.TrimSpace(input.Message)
	if input.JobID == "" || input.Code == "" || input.Message == "" {
		return Event{}, ErrInvalidEvent
	}
	if input.Level == "" {
		input.Level = EventLevelInfo
	}
	switch input.Level {
	case EventLevelInfo, EventLevelWarn, EventLevelError:
	default:
		return Event{}, ErrInvalidEvent
	}
	if len(input.Code) > maxEventCodeLength || len(input.Message) > maxEventMessageLength {
		return Event{}, ErrInvalidEvent
	}
	details, err := marshalPayload(input.Details)
	if err != nil {
		return Event{}, err
	}
	if len(details) > maxEventDetailsBytes {
		return Event{}, ErrInvalidEvent
	}
	now := time.Now()
	return Event{
		ID:          database.NewID(),
		JobID:       input.JobID,
		Level:       input.Level,
		Code:        input.Code,
		Message:     input.Message,
		DetailsJSON: details,
		CreatedAt:   now,
	}, nil
}

func populateOutput(job *Record) {
	if job == nil || job.OutputJSON == "" {
		return
	}
	var output any
	if err := json.Unmarshal([]byte(job.OutputJSON), &output); err == nil {
		job.Output = output
	}
}

func populateEventDetails(event *Event) {
	if event == nil || event.DetailsJSON == "" {
		return
	}
	var details any
	if err := json.Unmarshal([]byte(event.DetailsJSON), &details); err == nil {
		event.Details = details
	}
}

// Complete marks the job succeeded and stores output as JSON.
func (s *DatabaseStore) Complete(ctx context.Context, jobID string, output any) error {
	payload, err := marshalPayload(output)
	if err != nil {
		return err
	}
	now := time.Now()
	_, err = s.db.NewUpdate().Model((*Record)(nil)).
		Set("status = ?", StatusSucceeded).
		Set("output_json = ?", payload).
		Set("claimed_by = NULL").
		Set("claimed_until = NULL").
		Set("finished_at = ?", now).
		Set("updated_at = ?", now).
		Where("id = ?", jobID).
		Exec(ctx)
	return err
}

// FailOrRetry queues the job again after delay when it is retryable and has
// attempts left, and marks it failed otherwise. It returns the new status.
func (s *DatabaseStore) FailOrRetry(ctx context.Context, job Record, code, message string, retryable bool, delay time.Duration) (string, error) {
	now := time.Now()
	nextStatus := StatusFailed
	runAt := job.RunAt
	finishedAt := &now
	if retryable && job.Attempts < job.MaxAttempts {
		nextStatus = StatusQueued
		runAt = now.Add(delay)
		finishedAt = nil
	}
	q := s.db.NewUpdate().Model((*Record)(nil)).
		Set("status = ?", nextStatus).
		Set("run_at = ?", runAt).
		Set("claimed_by = NULL").
		Set("claimed_until = NULL").
		Set("error_code = ?", code).
		Set("error_message = ?", message).
		Set("updated_at = ?", now).
		Where("id = ?", job.ID)
	if finishedAt == nil {
		q = q.Set("finished_at = NULL")
	} else {
		q = q.Set("finished_at = ?", *finishedAt)
	}
	_, err := q.Exec(ctx)
	return nextStatus, err
}

// MarkCancelled marks the job cancelled and releases its claim.
func (s *DatabaseStore) MarkCancelled(ctx context.Context, jobID string) error {
	now := time.Now()
	_, err := s.db.NewUpdate().Model((*Record)(nil)).
		Set("status = ?", StatusCancelled).
		Set("claimed_by = NULL").
		Set("claimed_until = NULL").
		Set("finished_at = ?", now).
		Set("updated_at = ?", now).
		Where("id = ?", jobID).
		Exec(ctx)
	return err
}

// Heartbeat extends the worker's lease on a job. The first result is false when
// the worker no longer holds the claim. The second reports that cancellation
// was requested, in which case the lease is left as it is.
func (s *DatabaseStore) Heartbeat(ctx context.Context, jobID, workerID string, lease time.Duration) (bool, bool, error) {
	var job Record
	err := s.db.NewSelect().Model(&job).Where("id = ? AND claimed_by = ?", jobID, workerID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if job.CancelRequestedAt != nil {
		return true, true, nil
	}
	now := time.Now()
	_, err = s.db.NewUpdate().Model((*Record)(nil)).
		Set("claimed_until = ?", now.Add(lease)).
		Set("updated_at = ?", now).
		Where("id = ? AND claimed_by = ? AND status = ?", jobID, workerID, StatusRunning).
		Exec(ctx)
	return true, false, err
}

// RecoverExpiredRunning releases running jobs whose lease ended, such as those
// of a crashed process. It returns how many were queued again and how many
// failed because they had no attempts left.
func (s *DatabaseStore) RecoverExpiredRunning(ctx context.Context, now time.Time) (int, int, error) {
	var expired []Record
	if err := s.db.NewSelect().Model(&expired).
		Where("status = ?", StatusRunning).
		Where("claimed_until IS NOT NULL AND claimed_until < ?", now).
		Scan(ctx); err != nil {
		return 0, 0, err
	}
	requeued := 0
	failed := 0
	for _, job := range expired {
		status := StatusFailed
		runAt := job.RunAt
		finishedAt := &now
		if job.Attempts < job.MaxAttempts {
			status = StatusQueued
			runAt = now
			finishedAt = nil
		}
		q := s.db.NewUpdate().Model((*Record)(nil)).
			Set("status = ?", status).
			Set("run_at = ?", runAt).
			Set("claimed_by = NULL").
			Set("claimed_until = NULL").
			Set("error_code = ?", "worker_lost").
			Set("error_message = ?", "Job worker claim expired.").
			Set("updated_at = ?", now).
			Where("id = ?", job.ID).
			Where("status = ?", StatusRunning)
		if finishedAt == nil {
			q = q.Set("finished_at = NULL")
		} else {
			q = q.Set("finished_at = ?", *finishedAt)
		}
		res, err := q.Exec(ctx)
		if err != nil {
			return requeued, failed, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return requeued, failed, err
		}
		if affected == 0 {
			continue
		}
		if status == StatusQueued {
			requeued++
		} else {
			failed++
		}
	}
	return requeued, failed, nil
}

// PruneCompleted deletes up to limit finished jobs that ended before olderThan,
// oldest first, and returns how many it deleted. A limit below 1 uses 100.
func (s *DatabaseStore) PruneCompleted(ctx context.Context, olderThan time.Time, limit int) (int, error) {
	if limit <= 0 {
		limit = 100
	}
	var jobs []Record
	if err := s.db.NewSelect().Model(&jobs).
		Where("status IN (?)", bun.List([]string{StatusSucceeded, StatusFailed, StatusCancelled})).
		Where("finished_at IS NOT NULL AND finished_at < ?", olderThan).
		OrderExpr("finished_at ASC").
		Limit(limit).
		Scan(ctx); err != nil {
		return 0, err
	}
	if len(jobs) == 0 {
		return 0, nil
	}
	ids := make([]string, 0, len(jobs))
	for _, job := range jobs {
		ids = append(ids, job.ID)
	}
	res, err := s.db.NewDelete().Model((*Record)(nil)).Where("id IN (?)", bun.List(ids)).Exec(ctx)
	if err != nil {
		return 0, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return int(affected), nil
}
