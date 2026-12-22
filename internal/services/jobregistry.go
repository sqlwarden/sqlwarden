package services

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sqlwarden/internal/jobs"
)

const (
	fileReapInterval  = 15 * time.Minute
	fileReapRetry     = time.Minute
	fileReapBatchSize = 100
	fileReapAttempts  = 3
)

// contentReaper deletes stored content of deleted workspace files in batches.
type contentReaper interface {
	ReapContentDeletionsOnce(ctx context.Context, batchSize int, retryAfter time.Duration) (int, error)
}

// exportRunner runs a background export job.
type exportRunner interface {
	RunJob(ctx context.Context, runtime jobs.Runtime) (any, error)
}

// JobRegistry builds the registry of every job type this build runs, with the
// edition's definitions added after the built-in ones. An edition definition
// may not reuse a built-in type.
func (i *Infra) JobRegistry(edition ...jobs.Definition) (*jobs.Registry, error) {
	registry := jobs.NewRegistry()
	registry.Register(jobs.Definition{
		Type:        jobs.TypeFileContentReap,
		MaxAttempts: fileReapAttempts,
		Backoff: func(attempt int) time.Duration {
			return time.Duration(attempt) * time.Minute
		},
		Handler: jobs.HandlerFunc(func(ctx context.Context, _ jobs.Runtime) (any, error) {
			processed, err := i.contents.ReapContentDeletionsOnce(ctx, fileReapBatchSize, fileReapRetry)
			if err != nil {
				return nil, jobs.Retryable("file_content_reap_failed", err.Error())
			}
			if processed > 0 {
				i.logger.InfoContext(ctx, "file content deletion job processed batch", "processed", processed)
			} else {
				i.logger.DebugContext(ctx, "file content deletion job found no work")
			}
			return map[string]any{"processed": processed}, nil
		}),
	})
	registry.Register(jobs.Definition{
		Type:        jobs.TypeExportQueryCSV,
		MaxAttempts: 1,
		Handler:     jobs.HandlerFunc(i.exports.RunJob),
	})
	registry.Register(jobs.Definition{
		Type:        jobs.TypeSessionRevoke,
		MaxAttempts: jobs.SessionRevokeMaxAttempts,
		Backoff: func(attempt int) time.Duration {
			return time.Duration(attempt) * 15 * time.Second
		},
		Handler: jobs.SessionRevokeHandler(i.revoker),
	})
	for _, definition := range edition {
		if _, exists := registry.Definition(definition.Type); exists {
			return nil, fmt.Errorf("services: duplicate job definition %q", definition.Type)
		}
		registry.Register(definition)
	}
	return registry, nil
}

// FileReapSchedule enqueues the file content deletion job every 15 minutes
// unless one is already queued or running.
func (i *Infra) FileReapSchedule() jobs.Schedule {
	return jobs.Schedule{
		Name:    jobs.TypeFileContentReap,
		Every:   fileReapInterval,
		Enqueue: i.enqueueFileContentReap,
	}
}

func (i *Infra) enqueueFileContentReap(ctx context.Context) error {
	active, err := i.JobStore.HasActiveJobType(ctx, jobs.VisibilityInternal, jobs.TypeFileContentReap)
	if err != nil {
		return err
	}
	if active {
		i.logger.DebugContext(ctx, "file content deletion reaper job already active", "job.type", jobs.TypeFileContentReap)
		return nil
	}
	job, created, err := i.JobStore.EnqueueSingleton(ctx, jobs.EnqueueInput{
		Type:         jobs.TypeFileContentReap,
		SingletonKey: jobs.TypeFileContentReap,
		Visibility:   jobs.VisibilityInternal,
		Priority:     jobs.PriorityLow,
		MaxAttempts:  fileReapAttempts,
	})
	if errors.Is(err, jobs.ErrActiveExists) {
		i.logger.DebugContext(ctx, "file content deletion reaper job already active", "job.type", jobs.TypeFileContentReap)
		return nil
	}
	if err != nil {
		return err
	}
	if created {
		i.logger.InfoContext(ctx, "file content deletion reaper job queued", "job.id", job.ID, "job.type", job.Type, "job.priority", job.Priority)
	}
	return nil
}
